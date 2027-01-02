package content

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/klauspost/reedsolomon"
	"golang.org/x/sync/errgroup"

	"obsignet/internal/storage"
)

// ReadWhole reads all of a Chunk's sealed bytes for the repair pass (#362),
// checking each object it reads whole against its SHA-256. bad says, by
// index into Places, why the objects that couldn't be used failed; a coded
// Chunk is rebuilt from any Data good pieces.
//
// Pieces go straight into sealed, and a parity piece is kept only to rebuild
// a data piece that is gone, so it holds at most MoveMemory (#613). It skips
// the read cache (#661).
func (stores Stores) ReadWhole(ctx context.Context, chunk Chunk) (sealed []byte, bad map[int]error, err error) {
	ctx = storage.Uncached(ctx)
	bad = map[int]error{}
	read := func(i int, place Place, size int64) []byte {
		store, err := stores.account(place.Account)
		var data []byte
		if err == nil {
			data, err = store.Get(ctx, place.Ref, 0, size)
		}
		if err == nil && !place.Matches(data) {
			err = fmt.Errorf("content: %s/%s: %w", place.Account, place.Ref, ErrHashMismatch)
		}
		if err != nil {
			bad[i] = err
			return nil
		}
		return data
	}
	switch {
	case !chunk.Placed():
		if data := read(0, Place{Ref: chunk.Ref, SHA256: chunk.SHA256}, chunk.Size); data != nil {
			return data, bad, nil
		}
		return nil, bad, bad[0]
	case chunk.Scheme.Copies > 0:
		for i, place := range chunk.Places {
			if data := read(i, place, chunk.Size); data != nil {
				return data, bad, nil
			}
		}
		return nil, bad, ErrTooFewPieces
	}
	sealed, err = readPieces(chunk, func(i int) []byte { return read(i, chunk.Places[i], chunk.PieceSize()) })
	return sealed, bad, err
}

func readPieces(chunk Chunk, read func(i int) []byte) ([]byte, error) {
	k, m := chunk.Scheme.Data, chunk.Scheme.Parity
	if len(chunk.Places) != k+m {
		return nil, ErrTooFewPieces
	}
	size := chunk.PieceSize()
	sealed := make([]byte, int64(k)*size)
	shards := make([][]byte, k+m)
	gone, rebuild := 0, false
	for i := range shards {
		piece, start := read(i), int64(i)*size
		switch {
		case i < k && piece != nil:
			shards[i] = sealed[start : start+size]
			copy(shards[i], piece)
		case i < k:
			shards[i] = sealed[start : start : start+size]
			gone, rebuild = gone+1, true
		case piece != nil && gone > 0:
			shards[i] = piece
			gone--
		}
	}
	if gone > 0 {
		return nil, ErrTooFewPieces
	}
	if rebuild {
		decoder, err := reedsolomon.New(k, m)
		if err == nil {
			err = decoder.ReconstructData(shards)
		}
		if err != nil {
			return nil, err
		}
	}
	return sealed[:chunk.Size], nil
}

func pieceName(chunk Chunk, scheme Scheme, i int) string {
	if chunk.Placed() && chunk.Scheme.Data > 0 && *chunk.Scheme != scheme {
		return fmt.Sprintf("%s.%d+%d.%d", chunk.ID, scheme.Data, scheme.Parity, i)
	}
	return fmt.Sprintf("%s.%d", chunk.ID, i)
}

// RePlace keeps chunk as scheme says, object i at account targets[i], for
// the repair pass (#362). Where from[i] is 0 or more, object i is
// chunk.Places[from[i]] as it is; the rest are put from sealed, all of the
// Chunk's bytes, all at once (#650). It returns the Chunk with its new Scheme
// and Places. If a put fails, the others that chunk didn't refer to are
// deleted again.
// Pieces coded by another scheme than chunk's are named with theirs, so they
// never overwrite the ones it still refers to (#626).
func RePlace(ctx context.Context, stores Stores, chunk Chunk, sealed []byte, scheme Scheme, targets []string, from []int) (Chunk, error) {
	count := max(scheme.Copies, scheme.Data+scheme.Parity)
	if len(targets) != count || len(from) != count {
		return chunk, fmt.Errorf("content: %d accounts don't fit scheme %+v", len(targets), scheme)
	}
	objects, err := objectsOf(chunk, sealed, scheme, from)
	if err != nil {
		return chunk, err
	}
	referenced := map[Place]bool{}
	for _, place := range chunk.Locations() {
		referenced[place] = true
	}
	places, errs := make([]Place, count), make([]error, count)
	var putting sync.WaitGroup
	for i, account := range targets {
		if from[i] >= 0 {
			places[i] = chunk.Places[from[i]]
			continue
		}
		name := chunk.ID
		if scheme.Data > 0 {
			name = pieceName(chunk, scheme, i)
		}
		putting.Go(func() {
			places[i], errs[i] = stores.putObject(ctx, account, name, objects[i])
		})
	}
	putting.Wait()
	if err := errors.Join(errs...); err != nil {
		var unused []Place
		for i, place := range places {
			if from[i] < 0 && errs[i] == nil && !referenced[Place{Account: place.Account, Ref: place.Ref}] {
				unused = append(unused, place)
			}
		}
		_ = stores.DeleteAt(context.WithoutCancel(ctx), unused...)
		return chunk, err
	}
	chunk.Ref, chunk.SHA256, chunk.Scheme, chunk.Places = "", "", &scheme, places
	return chunk, nil
}

func (stores Stores) putObject(ctx context.Context, account, name string, object *io.SectionReader) (Place, error) {
	hash := sha256.New()
	_, err := io.Copy(hash, io.NewSectionReader(object, 0, object.Size()))
	var store storage.Store
	if err == nil {
		store, err = stores.account(account)
	}
	var ref string
	if err == nil {
		ref, err = store.Put(ctx, name, object, object.Size())
	}
	if err != nil {
		return Place{}, fmt.Errorf("content: putting %s on %q: %w", name, account, err)
	}
	return Place{Account: account, Ref: ref, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

// Check reads back every piece or copy of chunk and says whether each is
// there and as its hash says (#445): copies all at once, and pieces, which
// can be large, one at a time to save memory (#650). It reads from the
// accounts themselves, never from the read cache (#661).
func (stores Stores) Check(ctx context.Context, chunk Chunk) error {
	size, atOnce := chunk.Size, max(len(chunk.Places), 1)
	if chunk.Scheme != nil && chunk.Scheme.Data > 0 {
		size, atOnce = chunk.PieceSize(), 1
	}
	checking, ctx := errgroup.WithContext(storage.Uncached(ctx))
	checking.SetLimit(atOnce)
	for _, place := range chunk.Places {
		checking.Go(func() error { return stores.checkObject(ctx, place, size) })
	}
	return checking.Wait()
}

func (stores Stores) checkObject(ctx context.Context, place Place, size int64) error {
	store, err := stores.account(place.Account)
	var data []byte
	if err == nil {
		data, err = store.Get(ctx, place.Ref, 0, size)
	}
	if err == nil && !place.Matches(data) {
		err = ErrHashMismatch
	}
	if err != nil {
		return fmt.Errorf("content: checking %s/%s: %w", place.Account, place.Ref, err)
	}
	return nil
}

// MoveMemory is the most memory ReadWhole, RePlace and Check hold to move
// chunk to scheme: its bytes, and the parity of the scheme that has most
// (#613), or every copy, read back at once (#650).
func MoveMemory(chunk Chunk, scheme Scheme) int64 {
	most := chunk.Size * int64(max(scheme.Copies, 1))
	for _, each := range []*Scheme{chunk.Scheme, &scheme} {
		if each != nil && each.Data > 0 {
			coded := Chunk{Size: chunk.Size, Scheme: each}
			most = max(most, coded.PieceSize()*int64(each.Data+each.Parity))
		}
	}
	return most
}

func objectsOf(chunk Chunk, sealed []byte, scheme Scheme, from []int) ([]*io.SectionReader, error) {
	if int64(len(sealed)) != chunk.Size {
		return nil, errors.New("content: not all of the Chunk")
	}
	objects := make([]*io.SectionReader, len(from))
	if scheme.Copies > 0 {
		for i := range objects {
			objects[i] = io.NewSectionReader(bytes.NewReader(sealed), 0, chunk.Size)
		}
		return objects, nil
	}
	chunk.Scheme = &scheme
	size := chunk.PieceSize()
	parity, writers := make([]bytes.Buffer, scheme.Parity), make([]io.Writer, scheme.Parity)
	encode := false
	for i := range writers {
		writers[i] = io.Discard
		if from[scheme.Data+i] < 0 {
			parity[i].Grow(int(size))
			writers[i], encode = &parity[i], true
		}
	}
	if encode {
		if err := EncodeParity(bytes.NewReader(sealed), chunk, writers); err != nil {
			return nil, err
		}
	}
	for i := range objects {
		if i < scheme.Data {
			objects[i] = io.NewSectionReader(padded(sealed), int64(i)*size, size)
		} else if from[i] < 0 {
			objects[i] = io.NewSectionReader(bytes.NewReader(parity[i-scheme.Data].Bytes()), 0, size)
		}
	}
	return objects, nil
}

type padded []byte

func (data padded) ReadAt(p []byte, offset int64) (int, error) {
	n := copy(p, data[min(offset, int64(len(data))):])
	clear(p[n:])
	return len(p), nil
}
