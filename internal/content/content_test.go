package content

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/seal"
	"github.com/mnp-gh/keepsafe/internal/storage/storagetest"
)

var ctx = context.Background()

// smallChunks makes Chunks three segments long, so multi-Chunk Versions stay small.
func smallChunks(t *testing.T) {
	saved := chunkPlaintext
	chunkPlaintext = 3 * seal.SegmentSize
	t.Cleanup(func() { chunkPlaintext = saved })
}

func pattern(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i * 7)
	}
	return data
}

func store(t *testing.T, channel *storagetest.Channel, key keys.MasterKey, plaintext []byte) Version {
	t.Helper()
	version, err := Store(ctx, channel, key, bytes.NewReader(plaintext), int64(len(plaintext)))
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

func TestMultiChunkVersionRoundTrips(t *testing.T) {
	smallChunks(t)
	channel, key := &storagetest.Channel{}, keys.NewMasterKey()
	want := pattern(int(2*chunkPlaintext + 1000))

	version := store(t, channel, key, want)
	if len(version.Chunks) != 3 {
		t.Fatalf("%d Chunks, want 3", len(version.Chunks))
	}
	got, err := Read(ctx, channel, key, version, 0, version.Size)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("round trip: %v", err)
	}

	// A range that straddles a Chunk boundary.
	got, err = Read(ctx, channel, key, version, chunkPlaintext-10, 20)
	if err != nil || !bytes.Equal(got, want[chunkPlaintext-10:chunkPlaintext+10]) {
		t.Fatalf("range across Chunks: %v", err)
	}
}

func TestRangeReadDownloadsOnlyItsSegment(t *testing.T) {
	smallChunks(t)
	channel, key := &storagetest.Channel{}, keys.NewMasterKey()
	want := pattern(int(2 * chunkPlaintext))
	version := store(t, channel, key, want)

	offset := chunkPlaintext + seal.SegmentSize + 100 // the middle segment of the second Chunk
	got, err := Read(ctx, channel, key, version, offset, 10)
	if err != nil || !bytes.Equal(got, want[offset:offset+10]) {
		t.Fatalf("range read: %v", err)
	}
	if read, oneSegment := channel.BytesRead(), int64(seal.HeaderSize+seal.SegmentSize+seal.SegmentOverhead); read != oneSegment {
		t.Errorf("downloaded %d bytes, want just the header and one segment (%d)", read, oneSegment)
	}
}

func TestMissingChunkGivesNoData(t *testing.T) {
	smallChunks(t)
	channel, key := &storagetest.Channel{}, keys.NewMasterKey()
	version := store(t, channel, key, pattern(int(2*chunkPlaintext)))
	channel.Delete(ctx, version.Chunks[1].MessageID)

	got, err := Read(ctx, channel, key, version, 0, version.Size)
	if !errors.Is(err, ErrContentMissing) || got != nil {
		t.Errorf("got %d bytes, err %v; want no data and ErrContentMissing", len(got), err)
	}
}

func TestSwappedChunksFailToOpen(t *testing.T) {
	smallChunks(t)
	channel, key := &storagetest.Channel{}, keys.NewMasterKey()
	version := store(t, channel, key, pattern(int(2*chunkPlaintext)))
	version.Chunks[0], version.Chunks[1] = version.Chunks[1], version.Chunks[0]

	if _, err := Read(ctx, channel, key, version, 0, 10); !errors.Is(err, seal.ErrAuth) {
		t.Errorf("swapped Chunks: %v, want seal.ErrAuth", err)
	}
}

func TestShortInputFailsTheStore(t *testing.T) {
	channel, key := &storagetest.Channel{}, keys.NewMasterKey()
	if _, err := Store(ctx, channel, key, bytes.NewReader(pattern(10)), 20); err == nil {
		t.Error("stored 10 bytes as a 20-byte Version")
	}
}

func TestRestoredVersionReadsTheSameChunks(t *testing.T) {
	smallChunks(t)
	channel, key := &storagetest.Channel{}, keys.NewMasterKey()
	data := pattern(int(2*chunkPlaintext + 10))
	original := store(t, channel, key, data)
	restored := original.Restored().Restored() // a restore of a restore still opens

	if restored.ID == original.ID || restored.SealedAs != original.ID || restored.Chunks[0] != original.Chunks[0] {
		t.Fatalf("restored = %+v", restored)
	}
	got, err := Read(ctx, channel, key, restored, 0, restored.Size)
	if err != nil || !bytes.Equal(got, data) {
		t.Errorf("Read = %v, %v", len(got), err)
	}
}
