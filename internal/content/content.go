// Package content stores a Version's content as Chunks in the Content Store
// and reads ranges of it back (ADR-0004, ADR-0007).
//
// Each Chunk is one sealed object under the Version's own Data Key. Every
// Chunk but the last holds the same amount of plaintext, so the Chunk and
// segment covering any offset can be worked out without downloading anything.
package content

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
)

// MaxChunkSize is the most sealed bytes one Chunk holds.
const MaxChunkSize = 128 << 20

var chunkPlaintext int64 = (MaxChunkSize - seal.HeaderSize) / (seal.SegmentSize + seal.SegmentOverhead) * seal.SegmentSize

var secureChunkPlaintext int64 = (MaxChunkSize - seal.HeaderSize) / (seal.SegmentSize + seal.Overhead(seal.SuiteKeccak)) * seal.SegmentSize

func perChunk(masterKey keys.MasterKeys) int64 {
	if masterKey.Three() {
		return secureChunkPlaintext
	}
	return chunkPlaintext
}

// ErrContentMissing means a Chunk of the Version is no longer in the Content
// Store, so its content cannot be read.
var ErrContentMissing = errors.New("content: a Chunk of this Version is missing")

var (
	// ErrNoThumbnail means the Version has no thumbnail.
	ErrNoThumbnail = errors.New("content: no thumbnail")
	// ErrThumbnailTooLarge means a thumbnail is over MaxThumbnail.
	ErrThumbnailTooLarge = errors.New("content: thumbnail over 64 KB")
)

// Version is where one saved state of a file is stored. Journal Records carry
// it, so its JSON form is part of the stored format.
type Version struct {
	ID string `json:"id"`
	// SealedAs is set on a restored Version: the ID its Data Key and Chunks
	// are bound to.
	SealedAs string `json:"sealed_as,omitempty"`
	// WrappedKey is the Data Key, sealed under the Master Key.
	WrappedKey []byte `json:"wrapped_key"`
	// Size is in plaintext bytes.
	Size   int64   `json:"size"`
	Chunks []Chunk `json:"chunks"`
	// Hash is HMAC-SHA256 of the plaintext under the dedup key.
	Hash []byte `json:"hash,omitempty"`
	// Thumbnail is a small JPEG the browser made, sealed like a Chunk.
	Thumbnail *Chunk `json:"thumbnail,omitempty"`
	// Protected says the browser sealed the contents under a File Password,
	// so the Gateway can't read them.
	Protected bool `json:"protected,omitempty"`
}

// Objects is every stored object the Version refers to: its Chunks, then its
// thumbnail if it has one.
func (version Version) Objects() []Chunk {
	if version.Thumbnail == nil {
		return version.Chunks
	}
	return append(slices.Clone(version.Chunks), *version.Thumbnail)
}

// Chunk is one stored piece of a Version.
type Chunk struct {
	// ID is random; it is also the Chunk's object name, and its key in the
	// Mirror.
	ID string `json:"id"`
	// Ref is where the drive's own Content Store keeps it, if it isn't Placed.
	Ref string `json:"ref"`
	// Size is in sealed bytes.
	Size int64 `json:"size"`
	// Scheme and Places say how and where a Chunk on Storage Accounts is
	// kept (#356); a Chunk with neither is a whole Chunk at Ref.
	Scheme *Scheme `json:"scheme,omitempty"`
	Places []Place `json:"places,omitempty"`
	// SHA256 is the sealed object's SHA-256, in hex, recorded as it is
	// stored (#228); a Chunk stored before has none.
	SHA256 string `json:"sha256,omitempty"`
}

// PutChunk uploads chunk's sealed bytes and records where, and their
// SHA-256.
func PutChunk(ctx context.Context, store storage.Store, chunk *Chunk, sealed io.Reader) error {
	hash := sha256.New()
	counted := &countingReader{reader: io.TeeReader(sealed, hash)}
	ref, err := store.Put(ctx, chunk.ID, counted, chunk.Size)
	if err != nil {
		return err
	}
	chunk.Ref = ref
	if counted.n == chunk.Size {
		chunk.SHA256 = hex.EncodeToString(hash.Sum(nil))
	}
	return nil
}

type countingReader struct {
	reader io.Reader
	n      int64
}

func (counting *countingReader) Read(p []byte) (int, error) {
	n, err := counting.reader.Read(p)
	counting.n += int64(n)
	return n, err
}

// Restored returns a new Version with the same content, sharing this one's
// Chunks and wrapped Data Key, so nothing is uploaded again.
func (version Version) Restored() Version { return version.Shared(rand.Text()) }

// Shared is Restored with the new Version's ID given.
func (version Version) Shared(id string) Version {
	version.SealedAs = version.sealedID()
	version.ID = id
	return version
}

// Same says whether two Versions hold the same plaintext, by their keyed
// hashes. A Version without a hash matches nothing.
func (version Version) Same(other Version) bool {
	return version.Hash != nil && version.Size == other.Size && hmac.Equal(version.Hash, other.Hash)
}

func newHash(masterKey keys.MasterKeys) hash.Hash { return hmac.New(sha256.New, masterKey.DedupKey()) }

// Outdated says whether the Version's Chunks were sealed in format 1 under
// one Data Key, so a two-root drive re-seals them (#266).
func (version Version) Outdated() bool {
	return len(version.WrappedKey) > 0 && version.WrappedKey[0] < 2
}

// SealedID is the Version ID the Data Key and Chunks were sealed with,
// shared by every Version restored from it.
func (version Version) SealedID() string { return version.sealedID() }

func (version Version) sealedID() string {
	if version.SealedAs != "" {
		return version.SealedAs
	}
	return version.ID
}

// Reseal copies the Version's Chunks and thumbnail into store under fresh
// Data Keys, sealed as masterKey seals now, and returns the Version with
// their new wrapped keys and Chunks; the old Chunks are left for Cleanup.
// Each Chunk streams through, buffer bytes at a time.
func Reseal(ctx context.Context, store Stores, masterKey keys.MasterKeys, version Version, buffer int) (Version, error) {
	id := version.sealedID()
	oldKey, err := keys.UnwrapDataKeys(masterKey, []byte(id), version.WrappedKey)
	if err != nil {
		return Version{}, err
	}
	defer oldKey.Clear()
	newKey := keys.NewDataKeys(masterKey)
	defer newKey.Clear()
	resealed := version
	if resealed.WrappedKey, err = keys.WrapDataKeys(masterKey, []byte(id), newKey); err != nil {
		return Version{}, err
	}
	resealed.Chunks = nil
	for number, chunk := range version.Chunks {
		object, err := seal.Open(chunkReader{ctx, store, chunk}, chunk.Size, oldKey, chunkContext(id, number))
		if err != nil {
			return Version{}, err
		}
		moved := Chunk{ID: rand.Text(), Size: seal.SealedSizeIn(masterKey.Suite(), object.Size())}
		sealed, sealing := io.Pipe()
		go func() {
			plaintext := bufio.NewReaderSize(io.NewSectionReader(object, 0, object.Size()), buffer)
			sealing.CloseWithError(sealChunk(sealing, newKey, chunkContext(id, number), plaintext, object.Size()))
		}()
		err = PutChunk(ctx, store, &moved, sealed)
		sealed.CloseWithError(err)
		if err != nil {
			return Version{}, fmt.Errorf("content: re-sealing Chunk %d: %w", number, err)
		}
		resealed.Chunks = append(resealed.Chunks, moved)
	}
	if version.Thumbnail != nil {
		thumbnail, err := ReadThumbnail(masterKey, version, func(chunk Chunk) ([]byte, error) { return store.GetChunk(ctx, chunk, 0, chunk.Size) })
		if errors.Is(err, storage.ErrNotFound) {
			resealed.Thumbnail = nil
			return resealed, nil
		}
		if err != nil {
			return Version{}, err
		}
		sealed, err := seal.Seal(newKey, keys.Epoch, thumbnailContext(id), thumbnail)
		if err != nil {
			return Version{}, err
		}
		moved := Chunk{ID: rand.Text(), Size: int64(len(sealed))}
		if err = PutChunk(ctx, store, &moved, bytes.NewReader(sealed)); err != nil {
			return Version{}, err
		}
		resealed.Thumbnail = &moved
	}
	return resealed, nil
}

// AddThumbnail seals thumbnail under the Version's Data Key, puts it in
// store and returns the Version with it, for a Version Stored without one
// (#339).
func AddThumbnail(ctx context.Context, store storage.Store, masterKey keys.MasterKeys, version Version, thumbnail []byte) (Version, error) {
	if len(thumbnail) > MaxThumbnail {
		return Version{}, ErrThumbnailTooLarge
	}
	id := version.sealedID()
	dataKey, err := keys.UnwrapDataKeys(masterKey, []byte(id), version.WrappedKey)
	if err != nil {
		return Version{}, err
	}
	defer dataKey.Clear()
	sealed, err := seal.Seal(dataKey, keys.Epoch, thumbnailContext(id), thumbnail)
	if err != nil {
		return Version{}, err
	}
	added := Chunk{ID: rand.Text(), Size: int64(len(sealed))}
	if err = PutChunk(ctx, store, &added, bytes.NewReader(sealed)); err != nil {
		return Version{}, err
	}
	version.Thumbnail = &added
	return version, nil
}

// MaxThumbnail is the largest thumbnail a Version keeps.
const MaxThumbnail = 64 << 10

func thumbnailContext(versionID string) []byte {
	return seal.Context("thumbnail", []byte(versionID))
}

// ReadThumbnail returns the Version's thumbnail, read with get from
// wherever its sealed bytes are.
func ReadThumbnail(masterKey keys.MasterKeys, version Version, get func(Chunk) ([]byte, error)) ([]byte, error) {
	if version.Thumbnail == nil {
		return nil, ErrNoThumbnail
	}
	sealed, err := get(*version.Thumbnail)
	if err != nil {
		return nil, err
	}
	dataKey, err := keys.UnwrapDataKeys(masterKey, []byte(version.sealedID()), version.WrappedKey)
	if err != nil {
		return nil, err
	}
	defer dataKey.Clear()
	return seal.OpenBytes(dataKey, thumbnailContext(version.sealedID()), sealed)
}

// Writer seals a Version's plaintext into its Chunks as it arrives, each
// Chunk into its own destination, sealed exactly as Store would upload it.
// Staging keeps them on disk and uploads them later as they are.
type Writer struct {
	version  Version
	dataKey  seal.Keys
	hash     hash.Hash
	create   func(number int) (io.WriteCloser, error)
	perChunk int64

	number      int
	destination io.WriteCloser
	chunk       *seal.Writer
	left        int64
	written     int64
}

// NewWriter begins a Version of size bytes under a fresh Data Key. create
// gives the destination for each Chunk, in order, as it is reached.
func NewWriter(masterKey keys.MasterKeys, size int64, create func(number int) (io.WriteCloser, error)) (*Writer, error) {
	writer := &Writer{version: Version{ID: rand.Text(), Size: size}, dataKey: keys.NewDataKeys(masterKey), hash: newHash(masterKey), create: create, perChunk: perChunk(masterKey)}
	wrapped, err := keys.WrapDataKeys(masterKey, []byte(writer.version.ID), writer.dataKey)
	if err != nil {
		return nil, err
	}
	writer.version.WrappedKey = wrapped
	for number := int64(0); number*writer.perChunk < size; number++ {
		chunkSize := min(writer.perChunk, size-number*writer.perChunk)
		writer.version.Chunks = append(writer.version.Chunks, Chunk{ID: rand.Text(), Size: seal.SealedSizeIn(masterKey.Suite(), chunkSize)})
	}
	return writer, nil
}

// Write seals plaintext, beginning each Chunk as it is reached. Writing
// past the Version's size fails.
func (writer *Writer) Write(plaintext []byte) (int, error) {
	if int64(len(plaintext)) > writer.version.Size-writer.written {
		return 0, errors.New("content: more plaintext than the Version's size")
	}
	written := 0
	for written < len(plaintext) {
		if writer.left == 0 {
			if err := writer.nextChunk(); err != nil {
				return written, err
			}
		}
		part := plaintext[written : written+int(min(writer.left, int64(len(plaintext)-written)))]
		if _, err := writer.chunk.Write(part); err != nil {
			return written, err
		}
		writer.hash.Write(part)
		written += len(part)
		writer.left -= int64(len(part))
		writer.written += int64(len(part))
	}
	return written, nil
}

func (writer *Writer) nextChunk() error {
	if err := writer.closeChunk(); err != nil {
		return err
	}
	destination, err := writer.create(writer.number)
	if err != nil {
		return err
	}
	writer.destination = destination
	if writer.chunk, err = seal.NewWriter(destination, writer.dataKey, keys.Epoch, chunkContext(writer.version.ID, writer.number)); err != nil {
		return err
	}
	writer.left = min(writer.perChunk, writer.version.Size-int64(writer.number)*writer.perChunk)
	writer.number++
	return nil
}

func (writer *Writer) closeChunk() error {
	if writer.chunk == nil {
		return nil
	}
	err := writer.chunk.Close()
	if closeErr := writer.destination.Close(); err == nil {
		err = closeErr
	}
	writer.chunk, writer.destination = nil, nil
	return err
}

// SealThumbnail seals a thumbnail for the Version into destination, under
// its Data Key. Call it before Close.
func (writer *Writer) SealThumbnail(thumbnail []byte, destination io.WriteCloser) error {
	if len(thumbnail) > MaxThumbnail {
		destination.Close()
		return ErrThumbnailTooLarge
	}
	sealed, err := seal.Seal(writer.dataKey, keys.Epoch, thumbnailContext(writer.version.ID), thumbnail)
	if err == nil {
		_, err = destination.Write(sealed)
	}
	if closeErr := destination.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		writer.version.Thumbnail = &Chunk{ID: rand.Text(), Size: int64(len(sealed))}
	}
	return err
}

// Version is the Version being written. Its ID, wrapped Data Key and Chunks
// are fixed from the start; the Chunks have no Ref until they are uploaded.
// Its Hash is set once Close succeeds.
func (writer *Writer) Version() Version {
	version := writer.version
	version.Chunks = slices.Clone(version.Chunks)
	return version
}

// Close finishes the last Chunk. It fails if fewer bytes than the size were
// written. Either way the Data Key is wiped.
func (writer *Writer) Close() error {
	defer writer.dataKey.Clear()
	if writer.written != writer.version.Size {
		_ = writer.closeChunk()
		return io.ErrUnexpectedEOF
	}
	if err := writer.closeChunk(); err != nil {
		return err
	}
	writer.version.Hash = writer.hash.Sum(nil)
	return nil
}

func sealChunk(destination io.Writer, dataKey seal.Keys, context []byte, plaintext io.Reader, size int64) error {
	writer, err := seal.NewWriter(destination, dataKey, keys.Epoch, context)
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

func chunkContext(versionID string, number int) []byte {
	return seal.Context("chunk", []byte(versionID), binary.BigEndian.AppendUint32(nil, uint32(number)))
}

// FromStore reads each Chunk's sealed bytes from the Content Store.
func FromStore(ctx context.Context, store Stores) func(number int, chunk Chunk) io.ReaderAt {
	return func(_ int, chunk Chunk) io.ReaderAt { return chunkReader{ctx, store, chunk} }
}

// ReadFrom is Read with each Chunk's sealed bytes read from source, such as
// Staging's disk for a Version not yet Stored.
func ReadFrom(source func(number int, chunk Chunk) io.ReaderAt, masterKey keys.MasterKeys, version Version, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 || offset+length > version.Size {
		return nil, fmt.Errorf("content: range %d+%d outside a %d-byte Version", offset, length, version.Size)
	}
	dataKey, err := keys.UnwrapDataKeys(masterKey, []byte(version.sealedID()), version.WrappedKey)
	if err != nil {
		return nil, err
	}
	defer dataKey.Clear()

	out := make([]byte, length)
	for filled := int64(0); filled < length; {
		position := offset + filled
		number, offsetInChunk := int(position/perChunk(masterKey)), position%perChunk(masterKey)
		if number >= len(version.Chunks) {
			return nil, seal.ErrMalformed
		}
		chunk := version.Chunks[number]

		object, err := seal.Open(source(number, chunk), chunk.Size, dataKey, chunkContext(version.sealedID(), number))
		if err != nil {
			return nil, err
		}
		readEnd := min(length, filled+object.Size()-offsetInChunk)
		read, err := object.ReadAt(out[filled:readEnd], offsetInChunk)
		if err != nil {
			return nil, err
		}
		filled += int64(read)
	}
	return out, nil
}

type chunkReader struct {
	ctx   context.Context
	store Stores
	chunk Chunk
}

func (reader chunkReader) ReadAt(buffer []byte, offset int64) (int, error) {
	data, err := reader.store.GetChunk(reader.ctx, reader.chunk, offset, int64(len(buffer)))
	if errors.Is(err, storage.ErrNotFound) {
		return 0, ErrContentMissing
	}
	if err != nil {
		return 0, err
	}
	return copy(buffer, data), nil
}
