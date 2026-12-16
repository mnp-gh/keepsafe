package cache

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"keepsafe/internal/storage"
	"keepsafe/internal/storage/storagetest"
)

var ctx = context.Background()

func pattern(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i * 7)
	}
	return data
}

// setup returns a cached Store over an in-memory one holding a Chunk of
// size bytes.
func setup(t *testing.T, dir string, cap int64, size int) (storage.Store, *storagetest.Store, *Cache, string, []byte) {
	t.Helper()
	backend := &storagetest.Backend{}
	cache, err := Open(dir, cap)
	if err != nil {
		t.Fatal(err)
	}
	store, _ := cache.Backend(backend, "content").Store(ctx, "content")
	data := pattern(size)
	ref, err := store.Put(ctx, "chunk", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return store, backend.Named("content"), cache, ref, data
}

func read(t *testing.T, store storage.Store, ref string, offset, length int64) []byte {
	t.Helper()
	got, err := store.Get(ctx, ref, offset, length)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRepeatedReadsFetchOnlyMissingBlocks(t *testing.T) {
	store, inner, _, ref, data := setup(t, t.TempDir(), 1<<30, 3*BlockSize+100)

	if got := read(t, store, ref, BlockSize-10, 20); !bytes.Equal(got, data[BlockSize-10:BlockSize+10]) {
		t.Fatal("wrong bytes across a block boundary")
	}
	if inner.BytesRead() != 2*BlockSize {
		t.Errorf("fetched %d bytes, want the two blocks", inner.BytesRead())
	}
	read(t, store, ref, BlockSize, 50) // cached already
	if inner.BytesRead() != 2*BlockSize {
		t.Errorf("a cached block was fetched again")
	}
	if got := read(t, store, ref, 3*BlockSize, 100); !bytes.Equal(got, data[3*BlockSize:]) {
		t.Error("wrong bytes in the short last block")
	}
	if inner.BytesRead() != 2*BlockSize+100 {
		t.Errorf("fetched %d bytes after the last block", inner.BytesRead())
	}
}

func TestTheCacheSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	store, inner, _, ref, data := setup(t, dir, 1<<30, 2*BlockSize)
	read(t, store, ref, 0, 2*BlockSize)

	reopened, err := Open(dir, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.used != 2*BlockSize {
		t.Errorf("rebuilt bookkeeping counts %d bytes", reopened.used)
	}
	restarted := cachedStore{inner, reopened, "content"}
	fetched := inner.BytesRead()
	if got := read(t, restarted, ref, 0, 2*BlockSize); !bytes.Equal(got, data) || inner.BytesRead() != fetched {
		t.Errorf("after restart: equal %v, fetched %d more", bytes.Equal(got, data), inner.BytesRead()-fetched)
	}
}

func TestFullCacheEvictsTheLeastRecentlyReadChunk(t *testing.T) {
	dir := t.TempDir()
	store, _, cache, first, _ := setup(t, dir, 2*BlockSize, BlockSize)
	second, _ := store.Put(ctx, "b", bytes.NewReader(pattern(BlockSize)), BlockSize)
	third, _ := store.Put(ctx, "c", bytes.NewReader(pattern(BlockSize)), BlockSize)

	read(t, store, first, 0, 1)
	time.Sleep(10 * time.Millisecond)
	read(t, store, second, 0, 1)
	time.Sleep(10 * time.Millisecond)
	read(t, store, first, 0, 1) // first is now the most recent
	time.Sleep(10 * time.Millisecond)
	read(t, store, third, 0, 1)

	if cache.chunks[Key("content", second)] != nil || cache.chunks[Key("content", first)] == nil || cache.chunks[Key("content", third)] == nil || cache.used > 2*BlockSize {
		t.Errorf("cached first %v, second %v, third %v; used %d", cache.chunks[Key("content", first)] != nil, cache.chunks[Key("content", second)] != nil, cache.chunks[Key("content", third)] != nil, cache.used)
	}
	if _, err := os.Stat(cache.path(Key("content", second), ".data")); !os.IsNotExist(err) {
		t.Error("evicted Chunk left on disk")
	}
}

func TestCachedCountsTheBlocksHeld(t *testing.T) {
	store, _, cache, ref, _ := setup(t, t.TempDir(), 1<<30, 2*BlockSize+100)
	key := Key("content", ref)
	if got := cache.Cached(key); got != 0 {
		t.Errorf("before a read: %d", got)
	}
	read(t, store, ref, 2*BlockSize, 10)
	if got := cache.Cached(key); got != 100 {
		t.Errorf("after the short last block: %d", got)
	}
	read(t, store, ref, 0, 10)
	if got := cache.Cached(key); got != BlockSize+100 {
		t.Errorf("after the first block: %d", got)
	}
}

func TestDeleteAndKeepDropCachedChunks(t *testing.T) {
	store, _, cache, ref, _ := setup(t, t.TempDir(), 1<<30, BlockSize)
	other, _ := store.Put(ctx, "b", bytes.NewReader(pattern(10)), 10)
	read(t, store, ref, 0, 10)
	read(t, store, other, 0, 10)

	store.Delete(ctx, ref)
	if cache.chunks[Key("content", ref)] != nil {
		t.Error("a deleted Chunk stayed cached")
	}
	cache.Keep(map[string]bool{})
	if cache.chunks[Key("content", other)] != nil || cache.used != 0 {
		t.Errorf("Keep left %d bytes", cache.used)
	}
	files, _ := os.ReadDir(cache.dir)
	if len(files) != 0 {
		t.Errorf("files left: %d", len(files))
	}
}

func TestDamagedBookkeepingIsDroppedAtOpen(t *testing.T) {
	dir := t.TempDir()
	store, _, cache, ref, _ := setup(t, dir, 1<<30, BlockSize)
	read(t, store, ref, 0, 10)
	os.WriteFile(cache.path(Key("content", ref), ".blocks"), []byte("bad"), 0o600)
	os.WriteFile(filepath.Join(dir, "zz.data"), []byte("stray"), 0o600)

	reopened, err := Open(dir, 1<<30)
	if err != nil || len(reopened.chunks) != 0 || reopened.used != 0 {
		t.Fatalf("Open = %v, %d chunks", err, len(reopened.chunks))
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("files left: %d", len(files))
	}
}

// Refs are only unique within a Store: Telegram numbers messages per
// channel, so the drive's Content Store and a Compartment's share refs.
func TestStoresSharingARefKeepTheirOwnChunks(t *testing.T) {
	dir := t.TempDir()
	backend := &storagetest.Backend{}
	small := pattern(100)[50:]
	albumRef, _ := backend.Named("album").Put(ctx, "chunk", bytes.NewReader(small), int64(len(small)))
	drive, _, cache, driveRef, big := setup(t, dir, 1<<30, 3*BlockSize)
	if driveRef != albumRef {
		t.Fatalf("refs %q and %q; the test needs them equal", driveRef, albumRef)
	}
	read(t, drive, driveRef, 2*BlockSize, int64(len(big))-2*BlockSize) // only the drive's last block is cached

	album := cache.Store(backend.Named("album"), "album")
	if got := read(t, album, albumRef, 0, int64(len(small))); !bytes.Equal(got, small) {
		t.Error("the Compartment's Chunk read back as the drive's")
	}
}
