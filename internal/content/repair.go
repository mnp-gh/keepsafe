package content

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/klauspost/reedsolomon"
)

// ReadWhole reads all of a Chunk's sealed bytes for the repair pass (#362),
// checking each object it reads whole against its SHA-256. bad says, by
// index into Places, why the objects that couldn't be used failed; a coded
// Chunk is rebuilt from any Data good pieces.
//
// shortcut: holds every piece of a coded Chunk in memory, as rebuild does;
// the pass handles one Chunk at a time.
func (stores Stores) ReadWhole(ctx context.Context, chunk Chunk) (sealed []byte, bad map[int]error, err error) {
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
	k, m := chunk.Scheme.Data, chunk.Scheme.Parity
	if len(chunk.Places) != k+m {
		return nil, bad, ErrTooFewPieces
	}
	shards := make([][]byte, k+m)
	for i, place := range chunk.Places {
		shards[i] = read(i, place, chunk.PieceSize())
	}
	if len(bad) > m {
		return nil, bad, ErrTooFewPieces
	}
	decoder, err := reedsolomon.New(k, m)
	if err == nil {
		err = decoder.ReconstructData(shards)
	}
	if err != nil {
		return nil, bad, err
	}
	return bytes.Join(shards[:k], nil)[:chunk.Size], bad, nil
}

// RePlace keeps chunk as scheme says, object i at account targets[i], for
// the repair pass (#362). Where from[i] is 0 or more, object i is
// chunk.Places[from[i]] as it is; the rest are put from sealed, all of the
// Chunk's bytes. It returns the Chunk with its new Scheme and Places. If a
// put fails, those already put that chunk didn't refer to are deleted again.
func RePlace(ctx context.Context, stores Stores, chunk Chunk, sealed []byte, scheme Scheme, targets []string, from []int) (Chunk, error) {
	objects, err := objectsOf(chunk, sealed, scheme)
	if err != nil {
		return chunk, err
	}
	if len(targets) != len(objects) || len(from) != len(objects) {
		return chunk, fmt.Errorf("content: %d accounts don't fit scheme %+v", len(targets), scheme)
	}
	referenced := map[Place]bool{}
	for _, place := range chunk.Locations() {
		referenced[place] = true
	}
	places := make([]Place, len(objects))
	var put []Place
	for i, account := range targets {
		if from[i] >= 0 {
			places[i] = chunk.Places[from[i]]
			continue
		}
		name := chunk.ID
		if scheme.Data > 0 {
			name = fmt.Sprintf("%s.%d", chunk.ID, i)
		}
		store, err := stores.account(account)
		var ref string
		if err == nil {
			ref, err = store.Put(ctx, name, bytes.NewReader(objects[i]), int64(len(objects[i])))
		}
		if err != nil {
			var unused []Place
			for _, place := range put {
				if !referenced[place] {
					unused = append(unused, place)
				}
			}
			_ = stores.DeleteAt(context.WithoutCancel(ctx), unused...) // what's left, Cleanup deletes once a day old
			return chunk, fmt.Errorf("content: putting %s on %q: %w", name, account, err)
		}
		sum := sha256.Sum256(objects[i])
		places[i] = Place{Account: account, Ref: ref, SHA256: hex.EncodeToString(sum[:])}
		put = append(put, Place{Account: account, Ref: ref})
	}
	chunk.Ref, chunk.SHA256, chunk.Scheme, chunk.Places = "", "", &scheme, places
	return chunk, nil
}

// Check reads back every piece or copy of chunk and says whether each is
// there and as its hash says (#445).
func (stores Stores) Check(ctx context.Context, chunk Chunk) error {
	size := chunk.Size
	if chunk.Scheme != nil && chunk.Scheme.Data > 0 {
		size = chunk.PieceSize()
	}
	for _, place := range chunk.Places {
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
	}
	return nil
}

// objectsOf is each object of a Chunk kept as scheme says: its pieces, the
// same bytes PutPlaced puts, or as many whole copies.
func objectsOf(chunk Chunk, sealed []byte, scheme Scheme) ([][]byte, error) {
	if int64(len(sealed)) != chunk.Size {
		return nil, errors.New("content: not all of the Chunk")
	}
	if scheme.Copies > 0 {
		objects := make([][]byte, scheme.Copies)
		for i := range objects {
			objects[i] = sealed
		}
		return objects, nil
	}
	encoder, err := reedsolomon.New(scheme.Data, scheme.Parity)
	if err != nil {
		return nil, err
	}
	shards, err := encoder.Split(bytes.Clone(sealed))
	if err == nil {
		err = encoder.Encode(shards)
	}
	return shards, err
}
