package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/klauspost/reedsolomon"
)

// DataPiece reads data piece i of a coded Chunk from its sealed bytes: a
// plain slice of them, the last one padded with zeros to PieceSize
// (ADR-0017).
func DataPiece(sealed io.ReaderAt, chunk Chunk, i int) io.Reader {
	size := chunk.PieceSize()
	start := min(int64(i)*size, chunk.Size)
	end := min(start+size, chunk.Size)
	return io.MultiReader(io.NewSectionReader(sealed, start, end-start), io.LimitReader(zeros{}, size-(end-start)))
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// EncodeParity writes a coded Chunk's parity pieces, computed from its
// sealed bytes, one to each writer, streaming.
func EncodeParity(sealed io.ReaderAt, chunk Chunk, parity []io.Writer) error {
	if chunk.Scheme == nil || chunk.Scheme.Data == 0 || len(parity) != chunk.Scheme.Parity {
		return errors.New("content: not a coded Chunk")
	}
	encoder, err := reedsolomon.NewStream(chunk.Scheme.Data, chunk.Scheme.Parity)
	if err != nil {
		return err
	}
	data := make([]io.Reader, chunk.Scheme.Data)
	for i := range data {
		data[i] = DataPiece(sealed, chunk, i)
	}
	return encoder.Encode(data, parity)
}

// rebuild reads the range by decoding whole pieces: the first Data that
// can be read and match their SHA-256, parity standing in for the rest.
// cause is why the plain read failed.
//
// shortcut: holds Data whole pieces (a 128 MB Chunk's worth) in memory;
// fine while a lost account is rare and the repair pass (#362) moves its
// pieces soon.
func (stores Stores) rebuild(ctx context.Context, chunk Chunk, offset, length int64, cause error) ([]byte, error) {
	k, m := chunk.Scheme.Data, chunk.Scheme.Parity
	if len(chunk.Places) != k+m {
		return nil, errors.Join(ErrTooFewPieces, cause)
	}
	pieceSize := chunk.PieceSize()
	shards := make([][]byte, k+m)
	failed, have := []error{cause}, 0
	for i, place := range chunk.Places {
		if have == k {
			break
		}
		store, err := stores.account(place.Account)
		var data []byte
		if err == nil {
			data, err = store.Get(ctx, place.Ref, 0, pieceSize)
		}
		if err == nil && !place.Matches(data) {
			err = fmt.Errorf("content: piece at %s/%s: %w", place.Account, place.Ref, ErrHashMismatch)
		}
		if err != nil {
			failed = append(failed, err)
			continue
		}
		shards[i], have = data, have+1
	}
	if have < k {
		return nil, errors.Join(append([]error{ErrTooFewPieces}, failed...)...)
	}
	decoder, err := reedsolomon.New(k, m)
	if err == nil {
		err = decoder.ReconstructData(shards)
	}
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, length)
	for position := offset; position < offset+length; {
		piece, within := position/pieceSize, position%pieceSize
		n := min(offset+length-position, pieceSize-within)
		out = append(out, shards[piece][within:within+n]...)
		position += n
	}
	return out, nil
}

// PutPlaced uploads a sealed Chunk as scheme says, piece or copy i to
// accounts[i] ("" being the drive's own Content Store), and records its
// Scheme and Places; with scheme nil it is put whole, as PutChunk does.
// Parity is streamed to files in tempDir, so memory stays small. If any
// object fails, those already put are deleted again.
func PutPlaced(ctx context.Context, stores Stores, chunk *Chunk, sealed io.ReaderAt, scheme *Scheme, accounts []string, tempDir string) error {
	if scheme == nil {
		return PutChunk(ctx, stores.Store, chunk, io.NewSectionReader(sealed, 0, chunk.Size))
	}
	placed := *chunk
	placed.Ref, placed.SHA256, placed.Scheme = "", "", scheme
	var objects []func() (io.Reader, int64, string) // each object's bytes, size and name
	switch {
	case scheme.Copies > 0 && len(accounts) == scheme.Copies:
		for range accounts {
			objects = append(objects, func() (io.Reader, int64, string) {
				return io.NewSectionReader(sealed, 0, chunk.Size), chunk.Size, chunk.ID
			})
		}
	case scheme.Data > 0 && len(accounts) == scheme.Data+scheme.Parity:
		parity, err := writeParity(sealed, placed, tempDir)
		if err != nil {
			return err
		}
		defer func() {
			for _, file := range parity {
				file.Close()
				os.Remove(file.Name())
			}
		}()
		pieceSize := placed.PieceSize()
		for i := range accounts {
			objects = append(objects, func() (io.Reader, int64, string) {
				name := fmt.Sprintf("%s.%d", chunk.ID, i)
				if i < scheme.Data {
					return DataPiece(sealed, placed, i), pieceSize, name
				}
				return io.NewSectionReader(parity[i-scheme.Data], 0, pieceSize), pieceSize, name
			})
		}
	default:
		return fmt.Errorf("content: %d accounts don't fit scheme %+v", len(accounts), *scheme)
	}

	places := make([]Place, len(accounts))
	errs := make([]error, len(accounts))
	var putting sync.WaitGroup
	for i, account := range accounts {
		putting.Go(func() {
			store, err := stores.account(account)
			if err != nil {
				errs[i] = err
				return
			}
			data, size, name := objects[i]()
			hash := sha256.New()
			ref, err := store.Put(ctx, name, io.TeeReader(data, hash), size)
			if err != nil {
				errs[i] = fmt.Errorf("content: putting %s on %q: %w", name, account, err)
				return
			}
			places[i] = Place{Account: account, Ref: ref, SHA256: hex.EncodeToString(hash.Sum(nil))}
		})
	}
	putting.Wait()
	if err := errors.Join(errs...); err != nil {
		var put []Place
		for _, place := range places {
			if place.Ref != "" {
				put = append(put, place)
			}
		}
		_ = stores.DeleteAt(context.WithoutCancel(ctx), put...) // what's left, Cleanup deletes once a day old
		return err
	}
	placed.Places = places
	*chunk = placed
	return nil
}

// writeParity encodes chunk's parity pieces into new files in dir.
func writeParity(sealed io.ReaderAt, chunk Chunk, dir string) ([]*os.File, error) {
	var files []*os.File
	var writers []io.Writer
	fail := func(err error) ([]*os.File, error) {
		for _, file := range files {
			file.Close()
			os.Remove(file.Name())
		}
		return nil, err
	}
	for range chunk.Scheme.Parity {
		file, err := os.CreateTemp(dir, "parity-*")
		if err != nil {
			return fail(err)
		}
		files, writers = append(files, file), append(writers, file)
	}
	if err := EncodeParity(sealed, chunk, writers); err != nil {
		return fail(err)
	}
	return files, nil
}
