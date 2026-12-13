// Package content stores a Version's content as Chunks in the Content Channel
// and reads ranges of it back (ADR-0004, ADR-0007).
//
// Each Chunk is one sealed object under the Version's own Data Key. Every
// Chunk but the last holds the same amount of plaintext, so the Chunk and
// segment covering any offset can be worked out without downloading anything.
package content

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/seal"
	"github.com/mnp-gh/keepsafe/internal/storage"
)

// MaxChunkSize is the most sealed bytes one Chunk holds.
const MaxChunkSize = 128 << 20

// chunkPlaintext is how much plaintext fills a Chunk: as many whole segments
// as fit in MaxChunkSize once sealed. Tests shrink it.
var chunkPlaintext int64 = (MaxChunkSize - seal.HeaderSize) / (seal.SegmentSize + seal.SegmentOverhead) * seal.SegmentSize

// ErrContentMissing means a Chunk of the Version is no longer in the Content
// Channel, so its content cannot be read.
var ErrContentMissing = errors.New("content: a Chunk of this Version is missing")

// Version is where one saved state of a file is stored. Journal Records carry
// it, so its JSON form is part of the stored format.
type Version struct {
	ID         string  `json:"id"`
	SealedAs   string  `json:"sealed_as,omitempty"` // set on a restored Version: the ID its Data Key and Chunks are bound to
	WrappedKey []byte  `json:"wrapped_key"`         // the Data Key, sealed under the Master Key
	Size       int64   `json:"size"`                // plaintext bytes
	Chunks     []Chunk `json:"chunks"`
}

// Chunk is one stored piece of a Version.
type Chunk struct {
	ID        string `json:"id"` // random; also its upload name, and its key in the Mirror
	MessageID int    `json:"message_id"`
	Size      int64  `json:"size"` // sealed bytes
}

// Restored returns a new Version with the same content, sharing this one's
// Chunks and wrapped Data Key, so nothing is uploaded again.
func (version Version) Restored() Version {
	version.SealedAs = version.sealedID()
	version.ID = rand.Text()
	return version
}

// sealedID is the Version ID the Data Key and Chunks were sealed with.
func (version Version) sealedID() string {
	if version.SealedAs != "" {
		return version.SealedAs
	}
	return version.ID
}

// Store seals size bytes of plaintext under a fresh Data Key and uploads
// them as Chunks, one at a time, streaming. If it fails, the Chunks already
// uploaded are left for Cleanup.
func Store(ctx context.Context, channel storage.Channel, masterKey keys.MasterKey, plaintext io.Reader, size int64) (Version, error) {
	version := Version{ID: rand.Text(), Size: size}
	dataKey := keys.NewDataKey()
	defer clear(dataKey[:])
	wrapped, err := keys.WrapDataKey(masterKey, []byte(version.ID), dataKey)
	if err != nil {
		return Version{}, err
	}
	version.WrappedKey = wrapped

	for number := 0; int64(number)*chunkPlaintext < size; number++ {
		chunkSize := min(chunkPlaintext, size-int64(number)*chunkPlaintext)
		chunk := Chunk{ID: rand.Text(), Size: seal.SealedSize(chunkSize)}

		sealed, sealing := io.Pipe()
		go func() {
			sealing.CloseWithError(sealChunk(sealing, dataKey, chunkContext(version.ID, number), io.LimitReader(plaintext, chunkSize), chunkSize))
		}()
		chunk.MessageID, err = channel.Send(ctx, chunk.ID, sealed, chunk.Size)
		sealed.CloseWithError(err) // stops the sealing goroutine if Send gave up early
		if err != nil {
			return Version{}, fmt.Errorf("content: storing Chunk %d: %w", number, err)
		}
		version.Chunks = append(version.Chunks, chunk)
	}
	return version, nil
}

func sealChunk(destination io.Writer, dataKey keys.DataKey, context []byte, plaintext io.Reader, size int64) error {
	writer, err := seal.NewWriter(destination, dataKey[:], keys.Epoch, context)
	if err != nil {
		return err
	}
	if copied, err := io.Copy(writer, plaintext); err != nil {
		return err
	} else if copied != size {
		return io.ErrUnexpectedEOF
	}
	return writer.Close()
}

// chunkContext binds a Chunk to its Version and position, so Chunks can't be
// swapped between Versions or reordered.
func chunkContext(versionID string, number int) []byte {
	return seal.Context("chunk", []byte(versionID), binary.BigEndian.AppendUint32(nil, uint32(number)))
}

// Read returns length bytes of the Version's plaintext from offset. It
// downloads and decrypts only the segments that cover the range, and returns
// either all of it or an error, never partial data.
//
// shortcut: the whole range is held in memory; stream it once M4 serves
// large HTTP ranges.
func Read(ctx context.Context, channel storage.Channel, masterKey keys.MasterKey, version Version, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 || offset+length > version.Size {
		return nil, fmt.Errorf("content: range %d+%d outside a %d-byte Version", offset, length, version.Size)
	}
	dataKey, err := keys.UnwrapDataKey(masterKey, []byte(version.sealedID()), version.WrappedKey)
	if err != nil {
		return nil, err
	}
	defer clear(dataKey[:])

	out := make([]byte, length)
	for filled := int64(0); filled < length; {
		position := offset + filled
		number, offsetInChunk := int(position/chunkPlaintext), position%chunkPlaintext
		if number >= len(version.Chunks) {
			return nil, seal.ErrMalformed
		}
		chunk := version.Chunks[number]

		object, err := seal.Open(chunkReader{ctx, channel, chunk.MessageID}, chunk.Size, dataKey[:], chunkContext(version.sealedID(), number))
		if err != nil {
			return nil, err
		}
		readEnd := min(length, filled+object.Size()-offsetInChunk) // stop at the end of this Chunk
		read, err := object.ReadAt(out[filled:readEnd], offsetInChunk)
		if err != nil {
			return nil, err
		}
		filled += int64(read)
	}
	return out, nil
}

// chunkReader reads a stored Chunk's sealed bytes on demand.
type chunkReader struct {
	ctx       context.Context
	channel   storage.Channel
	messageID int
}

func (reader chunkReader) ReadAt(buffer []byte, offset int64) (int, error) {
	data, err := reader.channel.Read(reader.ctx, reader.messageID, offset, int64(len(buffer)))
	if errors.Is(err, storage.ErrNotFound) {
		return 0, ErrContentMissing
	}
	if err != nil {
		return 0, err
	}
	return copy(buffer, data), nil
}
