package content

import (
	"context"
	"errors"
	"fmt"
	"io"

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
