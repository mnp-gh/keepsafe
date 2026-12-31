// Package cache keeps Chunks on the Gateway's disk exactly as the Storage
// Backend holds them, still sealed, so repeated reads and seeks don't
// download them again (#43). It stores 1 MiB blocks of each Chunk in a
// sparse file, with a bitmap of the blocks it has, and evicts the least
// recently read Chunk, whole, when full. An empty or wiped cache changes
// nothing but speed.
//
// A Chunk is known by its key: its Store and its ref (Key), since a ref is
// only unique within a Store. Telegram numbers messages per channel, so the
// drive's Content Store and a Compartment's hand out the same refs.
//
// On disk, for each cached Chunk, named by the hex of its key:
//
//	<key>.data     the Chunk's sealed bytes, sparse; its mtime is when it was last read
//	<key>.blocks   the Chunk's size (8 bytes, big-endian), then one bit per block
package cache

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"obsignet/internal/storage"
)

// BlockSize is what the cache fetches and keeps at a time: the most one
// Telegram download request returns.
const BlockSize = 1 << 20

// Cache is the read cache in one directory.
type Cache struct {
	dir string
	cap int64

	mu     sync.Mutex
	chunks map[string]*chunk // by key
	sizes  map[string]int64  // every object size seen, cached or not, by key
	used   int64             // bytes of cached blocks
}

type chunk struct {
	size     int64
	blocks   []byte // bitmap
	lastRead time.Time
}

func (c *chunk) has(block int64) bool { return c.blocks[block/8]&(1<<(block%8)) != 0 }

func blockLength(size, block int64) int64 { return min(BlockSize, size-block*BlockSize) }

// bitmapLength is how many bytes hold one bit per block of a Chunk.
func bitmapLength(size int64) int64 { return ((size+BlockSize-1)/BlockSize + 7) / 8 }

// Open opens the cache in dir, creating it if needed, and rebuilds its
// bookkeeping from the files there. It holds at most cap bytes.
func Open(dir string, cap int64) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	cache := &Cache{dir: dir, cap: cap, chunks: map[string]*chunk{}, sizes: map[string]int64{}}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		encoded, ok := strings.CutSuffix(file.Name(), ".blocks")
		if !ok {
			continue
		}
		raw, err := hex.DecodeString(encoded)
		if err != nil {
			continue
		}
		ref := string(raw)
		loaded, err := cache.load(ref)
		if err != nil { // half-written or damaged: start that Chunk again
			cache.remove(ref)
			continue
		}
		cache.chunks[ref] = loaded
		cache.sizes[ref] = loaded.size
		for block := int64(0); block*BlockSize < loaded.size; block++ {
			if loaded.has(block) {
				cache.used += blockLength(loaded.size, block)
			}
		}
	}
	for _, file := range files { // data without a bitmap holds nothing known
		if encoded, ok := strings.CutSuffix(file.Name(), ".data"); ok {
			if raw, err := hex.DecodeString(encoded); err != nil || cache.chunks[string(raw)] == nil {
				os.Remove(filepath.Join(dir, file.Name()))
			}
		}
	}
	cache.evict("")
	return cache, nil
}

func (cache *Cache) path(ref, suffix string) string {
	return filepath.Join(cache.dir, hex.EncodeToString([]byte(ref))+suffix)
}

func (cache *Cache) load(ref string) (*chunk, error) {
	bookkeeping, err := os.ReadFile(cache.path(ref, ".blocks"))
	if err != nil || len(bookkeeping) < 8 {
		return nil, errors.New("cache: bad bitmap")
	}
	size := int64(binary.BigEndian.Uint64(bookkeeping))
	blocks := bookkeeping[8:]
	if size < 0 || int64(len(blocks)) != bitmapLength(size) {
		return nil, errors.New("cache: bad bitmap")
	}
	data, err := os.Stat(cache.path(ref, ".data"))
	if err != nil {
		return nil, err
	}
	return &chunk{size: size, blocks: blocks, lastRead: data.ModTime()}, nil
}

// remove deletes a Chunk's files. Callers hold mu, or own the cache alone.
func (cache *Cache) remove(ref string) {
	if cached := cache.chunks[ref]; cached != nil {
		for block := int64(0); block*BlockSize < cached.size; block++ {
			if cached.has(block) {
				cache.used -= blockLength(cached.size, block)
			}
		}
		delete(cache.chunks, ref)
	}
	os.Remove(cache.path(ref, ".blocks"))
	os.Remove(cache.path(ref, ".data"))
}

// evict drops the least recently read Chunks, other than keep, until the
// cache is within its cap. Callers hold mu, or own the cache alone.
func (cache *Cache) evict(keep string) {
	for cache.used > cache.cap {
		oldest := ""
		for ref, cached := range cache.chunks {
			if ref != keep && (oldest == "" || cached.lastRead.Before(cache.chunks[oldest].lastRead)) {
				oldest = ref
			}
		}
		if oldest == "" {
			return
		}
		cache.remove(oldest)
	}
}

// Key is how the cache knows the Chunk ref names in the Store with ID store.
func Key(store, ref string) string { return store + "/" + ref }

// Forget drops Chunks, by Key, from the cache, for example because one of
// their blocks failed to open.
func (cache *Cache) Forget(keys ...string) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for _, key := range keys {
		cache.remove(key)
	}
}

// Cached is how many bytes of the Chunk with key the cache holds.
func (cache *Cache) Cached(key string) int64 {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cached := cache.chunks[key]
	if cached == nil {
		return 0
	}
	var held int64
	for block := int64(0); block*BlockSize < cached.size; block++ {
		if cached.has(block) {
			held += blockLength(cached.size, block)
		}
	}
	return held
}

// Keep drops every cached Chunk whose Key is not in keys: after each Unlock,
// those no Version refers to.
func (cache *Cache) Keep(keys map[string]bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for key := range cache.chunks {
		if !keys[key] {
			cache.remove(key)
		}
	}
}

// Backend returns backend with its Store named storeName read through the
// cache, with storeName as its ID for Key.
func (cache *Cache) Backend(backend storage.Backend, storeName string) storage.Backend {
	return cachedBackend{backend, storeName, cache}
}

// Store returns store, whose ID for Key is id, read through the cache: for a
// Store not found by name, such as a Compartment's.
func (cache *Cache) Store(store storage.Store, id string) storage.Store {
	return cachedStore{store, cache, id}
}

type cachedBackend struct {
	storage.Backend
	storeName string
	cache     *Cache
}

func (backend cachedBackend) Store(ctx context.Context, name string) (storage.Store, error) {
	store, err := backend.Backend.Store(ctx, name)
	if err != nil || name != backend.storeName {
		return store, err
	}
	return cachedStore{store, backend.cache, name}, nil
}

// cachedStore reads through the cache. Put and List learn object sizes,
// which the cache needs to fetch a Chunk's last, short block; Delete drops
// the deleted Chunks, so Purge and Expire leave nothing cached.
type cachedStore struct {
	storage.Store
	cache *Cache
	id    string // for Key
}

func (store cachedStore) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	ref, err := store.Store.Put(ctx, name, data, size)
	if err == nil {
		store.cache.learn(Key(store.id, ref), size)
	}
	return ref, err
}

func (store cachedStore) List(ctx context.Context) ([]storage.Object, error) {
	objects, err := store.Store.List(ctx)
	for _, object := range objects {
		store.cache.learn(Key(store.id, object.Ref), object.Size)
	}
	return objects, err
}

func (store cachedStore) Delete(ctx context.Context, refs ...string) error {
	err := store.Store.Delete(ctx, refs...)
	for _, ref := range refs {
		store.cache.Forget(Key(store.id, ref))
	}
	return err
}

func (cache *Cache) learn(key string, size int64) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.sizes[key] = size
}

// Get reads from the cached blocks, fetching and keeping the ones missing.
// A Chunk of unknown size is read straight from the Storage Backend.
func (store cachedStore) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	key := Key(store.id, ref)
	store.cache.mu.Lock()
	size, known := store.cache.sizes[key]
	store.cache.mu.Unlock()
	if !known || offset < 0 || length < 0 || offset+length > size {
		return store.Store.Get(ctx, ref, offset, length)
	}

	out := make([]byte, 0, length)
	for block := offset / BlockSize; int64(len(out)) < length; block++ {
		data, err := store.block(ctx, ref, key, size, block)
		if err != nil {
			return nil, err
		}
		from := max(offset-block*BlockSize, 0)
		to := min(int64(len(data)), offset+length-block*BlockSize)
		out = append(out, data[from:to]...)
	}
	store.cache.touch(key)
	return out, nil
}

// block returns one block of a Chunk, from disk if cached, otherwise from
// the Storage Backend, keeping it.
func (store cachedStore) block(ctx context.Context, ref, key string, size, block int64) ([]byte, error) {
	cache := store.cache
	data := make([]byte, blockLength(size, block))
	cache.mu.Lock()
	cached := cache.chunks[key]
	have := cached != nil && cached.has(block)
	cache.mu.Unlock()
	if have {
		if file, err := os.Open(cache.path(key, ".data")); err == nil {
			_, err = file.ReadAt(data, block*BlockSize)
			file.Close()
			if err == nil {
				return data, nil
			}
		}
		cache.Forget(key) // unreadable: start this Chunk again
	}

	fetched, err := store.Store.Get(ctx, ref, block*BlockSize, int64(len(data)))
	if err != nil {
		return nil, err
	}
	cache.keep(key, size, block, fetched)
	return fetched, nil
}

// keep writes a fetched block to disk, then marks it in the bitmap. A block
// that can't be kept is only not cached.
func (cache *Cache) keep(ref string, size, block int64, data []byte) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if int64(len(data)) > cache.cap {
		return
	}
	cached := cache.chunks[ref]
	if cached == nil {
		cached = &chunk{size: size, blocks: make([]byte, bitmapLength(size))}
	}
	if cached.has(block) {
		return
	}
	file, err := os.OpenFile(cache.path(ref, ".data"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	_, err = file.WriteAt(data, block*BlockSize)
	if err == nil {
		err = file.Sync()
	}
	file.Close()
	if err != nil {
		return
	}
	cached.blocks[block/8] |= 1 << (block % 8)
	bookkeeping := binary.BigEndian.AppendUint64(nil, uint64(size))
	if os.WriteFile(cache.path(ref, ".blocks"), append(bookkeeping, cached.blocks...), 0o600) != nil {
		cached.blocks[block/8] &^= 1 << (block % 8)
		return
	}
	cached.lastRead = time.Now()
	cache.chunks[ref] = cached
	cache.used += int64(len(data))
	cache.evict(ref)
}

// touch marks a Chunk as just read, for LRU, on disk too.
func (cache *Cache) touch(ref string) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cached := cache.chunks[ref]; cached != nil {
		cached.lastRead = time.Now()
		// Best effort: the time on disk only orders eviction after a restart.
		_ = os.Chtimes(cache.path(ref, ".data"), cached.lastRead, cached.lastRead)
	}
}
