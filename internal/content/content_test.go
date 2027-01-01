package content

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

var ctx = context.Background()

// smallChunks makes Chunks three segments long, so multi-Chunk Versions stay small.
func smallChunks(t *testing.T) {
	saved, savedSecure := chunkPlaintext, secureChunkPlaintext
	chunkPlaintext, secureChunkPlaintext = 3*seal.SegmentSize, 2*seal.SegmentSize
	t.Cleanup(func() { chunkPlaintext, secureChunkPlaintext = saved, savedSecure })
}

func pattern(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i * 7)
	}
	return data
}

func store(t *testing.T, contentStore *storagetest.Store, key keys.MasterKeys, plaintext []byte) Version {
	t.Helper()
	version, err := storeVersion(ctx, contentStore, key, bytes.NewReader(plaintext), int64(len(plaintext)))
	if err != nil {
		t.Fatal(err)
	}
	return version
}

func TestFullSizeChunksFitTheLimit(t *testing.T) {
	if size := seal.SealedSize(chunkPlaintext); size > MaxChunkSize || size+seal.SegmentSize+seal.SegmentOverhead <= MaxChunkSize {
		t.Errorf("a full Chunk seals to %d bytes; want the most whole segments under %d", size, MaxChunkSize)
	}
}

func TestSecureChunksFitTheLimit(t *testing.T) {
	if size := seal.SealedSizeIn(seal.SuiteKeccak, secureChunkPlaintext); size > MaxChunkSize || size+seal.SegmentSize+seal.Overhead(seal.SuiteKeccak) <= MaxChunkSize {
		t.Errorf("a full secure Chunk seals to %d bytes; want the most whole segments under %d", size, MaxChunkSize)
	}
}

// A secure Compartment's Versions are sealed in suite 2, Chunked by their
// own size, and open only with C.
func TestSecureVersionRoundTrips(t *testing.T) {
	smallChunks(t)
	drive := keys.NewMasterKeys()
	key := drive.WithC(keys.NewMasterKeyC())
	contentStore := &storagetest.Store{}
	want := pattern(int(2*secureChunkPlaintext + 1000))
	version := store(t, contentStore, key, want)
	if len(version.Chunks) != 3 || version.Outdated() {
		t.Fatalf("%d Chunks, Outdated %v", len(version.Chunks), version.Outdated())
	}
	sealed, _ := contentStore.Get(ctx, version.Chunks[0].Ref, 0, version.Chunks[0].Size)
	if sealed[1] != seal.SuiteKeccak || int64(len(sealed)) != seal.SealedSizeIn(seal.SuiteKeccak, secureChunkPlaintext) {
		t.Fatalf("Chunk in suite %d, %d bytes", sealed[1], len(sealed))
	}
	got, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), key, version, secureChunkPlaintext-10, 20)
	if err != nil || !bytes.Equal(got, want[secureChunkPlaintext-10:secureChunkPlaintext+10]) {
		t.Fatalf("range across Chunks: %v", err)
	}
	if _, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), drive, version, 0, 10); err == nil {
		t.Error("read without C")
	}

	var chunks []*bytes.Buffer
	writer, err := NewWriter(key, int64(len(want)), func(int) (io.WriteCloser, error) {
		chunks = append(chunks, &bytes.Buffer{})
		return nopCloser{chunks[len(chunks)-1]}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(want); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	for number, chunk := range chunks {
		if int64(chunk.Len()) != writer.Version().Chunks[number].Size {
			t.Fatalf("Writer Chunk %d is %d bytes, want %d", number, chunk.Len(), writer.Version().Chunks[number].Size)
		}
	}
}

func TestMultiChunkVersionRoundTrips(t *testing.T) {
	smallChunks(t)
	contentStore, key := &storagetest.Store{}, keys.NewMasterKeys()
	want := pattern(int(2*chunkPlaintext + 1000))

	version := store(t, contentStore, key, want)
	if len(version.Chunks) != 3 {
		t.Fatalf("%d Chunks, want 3", len(version.Chunks))
	}
	got, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), key, version, 0, version.Size)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("round trip: %v", err)
	}

	// A range that straddles a Chunk boundary.
	got, err = ReadFrom(FromStore(ctx, Stores{Store: contentStore}), key, version, chunkPlaintext-10, 20)
	if err != nil || !bytes.Equal(got, want[chunkPlaintext-10:chunkPlaintext+10]) {
		t.Fatalf("range across Chunks: %v", err)
	}
}

func TestRangeReadDownloadsOnlyItsSegment(t *testing.T) {
	smallChunks(t)
	contentStore, key := &storagetest.Store{}, keys.NewMasterKeys()
	want := pattern(int(2 * chunkPlaintext))
	version := store(t, contentStore, key, want)

	offset := chunkPlaintext + seal.SegmentSize + 100 // the middle segment of the second Chunk
	got, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), key, version, offset, 10)
	if err != nil || !bytes.Equal(got, want[offset:offset+10]) {
		t.Fatalf("range read: %v", err)
	}
	if read, oneSegment := contentStore.BytesRead(), int64(seal.HeaderSize+seal.SegmentSize+seal.SegmentOverhead); read != oneSegment {
		t.Errorf("downloaded %d bytes, want just the header and one segment (%d)", read, oneSegment)
	}
}

func TestMissingChunkGivesNoData(t *testing.T) {
	smallChunks(t)
	contentStore, key := &storagetest.Store{}, keys.NewMasterKeys()
	version := store(t, contentStore, key, pattern(int(2*chunkPlaintext)))
	contentStore.Delete(ctx, version.Chunks[1].Ref)

	got, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), key, version, 0, version.Size)
	if !errors.Is(err, ErrContentMissing) || got != nil {
		t.Errorf("got %d bytes, err %v; want no data and ErrContentMissing", len(got), err)
	}
}

func TestSwappedChunksFailToOpen(t *testing.T) {
	smallChunks(t)
	contentStore, key := &storagetest.Store{}, keys.NewMasterKeys()
	version := store(t, contentStore, key, pattern(int(2*chunkPlaintext)))
	version.Chunks[0], version.Chunks[1] = version.Chunks[1], version.Chunks[0]

	if _, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), key, version, 0, 10); !errors.Is(err, seal.ErrAuth) {
		t.Errorf("swapped Chunks: %v, want seal.ErrAuth", err)
	}
}

func TestShortInputFailsTheStore(t *testing.T) {
	contentStore, key := &storagetest.Store{}, keys.NewMasterKeys()
	if _, err := storeVersion(ctx, contentStore, key, bytes.NewReader(pattern(10)), 20); err == nil {
		t.Error("stored 10 bytes as a 20-byte Version")
	}
}

func TestRestoredVersionReadsTheSameChunks(t *testing.T) {
	smallChunks(t)
	contentStore, key := &storagetest.Store{}, keys.NewMasterKeys()
	data := pattern(int(2*chunkPlaintext + 10))
	original := store(t, contentStore, key, data)
	restored := original.Restored().Restored() // a restore of a restore still opens

	if restored.ID == original.ID || restored.SealedAs != original.ID || restored.Chunks[0].ID != original.Chunks[0].ID {
		t.Fatalf("restored = %+v", restored)
	}
	got, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), key, restored, 0, restored.Size)
	if err != nil || !bytes.Equal(got, data) {
		t.Errorf("Read = %v, %v", len(got), err)
	}
}

// nopCloser collects one Chunk's sealed bytes.
type nopCloser struct{ *bytes.Buffer }

func (nopCloser) Close() error { return nil }

func TestWriterSealsWhatReadOpensOnceUploaded(t *testing.T) {
	smallChunks(t)
	contentStore, key := &storagetest.Store{}, keys.NewMasterKeys()
	want := pattern(int(2*chunkPlaintext + 1000))
	var sealed []*bytes.Buffer
	writer, err := NewWriter(key, int64(len(want)), func(number int) (io.WriteCloser, error) {
		if number != len(sealed) {
			t.Fatalf("Chunk %d begun after %d", number, len(sealed))
		}
		sealed = append(sealed, &bytes.Buffer{})
		return nopCloser{sealed[number]}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for part := range slices.Chunk(want, 777) { // parts that straddle Chunk boundaries
		if _, err := writer.Write(part); err != nil {
			t.Fatal(err)
		}
	}
	err = writer.Close()
	version := writer.Version()
	if err != nil || len(version.Chunks) != 3 || len(sealed) != 3 {
		t.Fatalf("Close = %d Chunks, %d sealed, %v", len(version.Chunks), len(sealed), err)
	}
	for number, chunk := range version.Chunks {
		if int64(sealed[number].Len()) != chunk.Size {
			t.Errorf("Chunk %d: sealed %d bytes, Version says %d", number, sealed[number].Len(), chunk.Size)
		}
		version.Chunks[number].Ref, _ = contentStore.Put(ctx, chunk.ID, sealed[number], chunk.Size)
	}

	got, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), key, version, chunkPlaintext-10, 20)
	if err != nil || !bytes.Equal(got, want[chunkPlaintext-10:chunkPlaintext+10]) {
		t.Errorf("range across Chunks: %v", err)
	}
}

func TestWriterRefusesTheWrongSize(t *testing.T) {
	discard := func(int) (io.WriteCloser, error) { return nopCloser{&bytes.Buffer{}}, nil }
	writer, _ := NewWriter(keys.NewMasterKeys(), 10, discard)
	if _, err := writer.Write(pattern(11)); err == nil {
		t.Error("wrote 11 bytes into a 10-byte Version")
	}
	writer.Write(pattern(5))
	if err := writer.Close(); err == nil {
		t.Error("closed a 10-byte Version after 5 bytes")
	}

	empty, _ := NewWriter(keys.NewMasterKeys(), 0, discard)
	if err := empty.Close(); err != nil || len(empty.Version().Chunks) != 0 {
		t.Errorf("empty Version: %+v, %v", empty.Version(), err)
	}
}

func TestSamePlaintextGetsTheSameKeyedHash(t *testing.T) {
	key, data := keys.NewMasterKeys(), pattern(1000)
	stored := store(t, &storagetest.Store{}, key, data)
	writer, _ := NewWriter(key, int64(len(data)), func(int) (io.WriteCloser, error) { return nopCloser{&bytes.Buffer{}}, nil })
	writer.Write(data)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if !stored.Same(writer.Version()) || stored.ID == writer.Version().ID {
		t.Error("the same plaintext stored and Staged does not match")
	}
	if other := store(t, &storagetest.Store{}, keys.NewMasterKeys(), data); stored.Same(other) {
		t.Error("another drive's hash matches: the hash is not keyed")
	}
	if changed := store(t, &storagetest.Store{}, key, pattern(999)); stored.Same(changed) {
		t.Error("different plaintext matches")
	}
	if (Version{}).Same(Version{}) {
		t.Error("Versions without a hash match")
	}
}

// A Version stored before migration, in format 1 under A alone, reads once
// the drive has B; new Versions are format 2.
func TestFormat1VersionReadsAfterMigration(t *testing.T) {
	contentStore, roots := &storagetest.Store{}, keys.NewMasterKeys()
	want := pattern(int(chunkPlaintext) + 10)
	old := store(t, contentStore, keys.MasterKeys{A: roots.A, Roots: 1}, want)
	if got, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), roots, old, 0, old.Size); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("old Version: %v", err)
	}
	if contentStore.Data(old.Chunks[0].Ref)[0] != seal.FormatV1 {
		t.Error("old drive did not write format 1")
	}
	if contentStore.Data(store(t, contentStore, roots, want).Chunks[0].Ref)[0] != seal.FormatV2 {
		t.Error("two-root drive did not write format 2")
	}
}

func TestResealMovesAVersionToFormat2(t *testing.T) {
	smallChunks(t)
	contentStore := &storagetest.Store{}
	roots := keys.NewMasterKeys()
	old := keys.MasterKeys{A: roots.A, Roots: 1}
	want := pattern(int(2*chunkPlaintext + 1000))
	version := store(t, contentStore, old, want)
	thumbnail, _ := seal.Seal(mustUnwrap(t, old, version), keys.Epoch, thumbnailContext(version.ID), []byte("jpeg"))
	ref, _ := contentStore.Put(ctx, "thumb", bytes.NewReader(thumbnail), int64(len(thumbnail)))
	version.Thumbnail = &Chunk{ID: "thumb", Ref: ref, Size: int64(len(thumbnail))}
	if !version.Outdated() {
		t.Fatal("a format 1 Version isn't outdated")
	}

	resealed, err := Reseal(ctx, Stores{Store: contentStore}, roots, version, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if resealed.Outdated() || resealed.ID != version.ID || resealed.Size != version.Size || !bytes.Equal(resealed.Hash, version.Hash) || len(resealed.Chunks) != 3 {
		t.Fatalf("resealed = %+v", resealed)
	}
	for i, chunk := range resealed.Chunks {
		sealed, _ := contentStore.Get(ctx, chunk.Ref, 0, 1)
		if chunk.Ref == version.Chunks[i].Ref || sealed[0] != seal.FormatV2 {
			t.Errorf("Chunk %d not sealed again in format 2", i)
		}
	}
	if got, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), roots, resealed, 0, resealed.Size); err != nil || !bytes.Equal(got, want) {
		t.Errorf("content after re-seal: %v", err)
	}
	if got, err := ReadThumbnail(roots, resealed, func(chunk Chunk) ([]byte, error) { return contentStore.Get(ctx, chunk.Ref, 0, chunk.Size) }); err != nil || string(got) != "jpeg" {
		t.Errorf("thumbnail after re-seal = %q, %v", got, err)
	}
	if got, err := ReadFrom(FromStore(ctx, Stores{Store: contentStore}), roots, version, 0, version.Size); err != nil || !bytes.Equal(got, want) {
		t.Errorf("the old Chunks are gone: %v", err)
	}

	contentStore.Delete(ctx, ref)
	if resealed, err := Reseal(ctx, Stores{Store: contentStore}, roots, version, 1000); err != nil || resealed.Thumbnail != nil {
		t.Errorf("a lost thumbnail: %+v, %v", resealed.Thumbnail, err)
	}
}

func mustUnwrap(t *testing.T, key keys.MasterKeys, version Version) seal.Keys {
	t.Helper()
	dataKey, err := keys.UnwrapDataKeys(key, []byte(version.ID), version.WrappedKey)
	if err != nil {
		t.Fatal(err)
	}
	return dataKey
}

func storeVersion(ctx context.Context, store storage.Store, masterKey keys.MasterKeys, plaintext io.Reader, size int64) (Version, error) {
	var chunks []*bytes.Buffer
	writer, err := NewWriter(masterKey, size, func(int) (io.WriteCloser, error) {
		chunk := &bytes.Buffer{}
		chunks = append(chunks, chunk)
		return nopWriteCloser{chunk}, nil
	})
	if err != nil {
		return Version{}, err
	}
	if _, err := io.Copy(writer, plaintext); err != nil {
		writer.Close()
		return Version{}, err
	}
	if err := writer.Close(); err != nil {
		return Version{}, err
	}
	version := writer.Version()
	for i := range version.Chunks {
		if err := PutChunk(ctx, store, &version.Chunks[i], chunks[i]); err != nil {
			return Version{}, err
		}
	}
	return version, nil
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
