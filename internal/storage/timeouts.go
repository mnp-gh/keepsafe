package storage

import (
	"context"
	"io"
	"time"
)

// How long a call to a Storage Backend may take before it is abandoned, so a
// stalled connection can't hang Storing while it still looks connected
// (#210). The caller retries as after any failure.
const (
	// objectFloor and objectRate time a Put or Get: a minute, plus the
	// bytes at 256 KB/s (a 128 MB Chunk gets about 9.5 min).
	objectFloor = time.Minute
	objectRate  = 256 << 10
	// listTimeout covers paging through a whole Store: Telegram lists 100
	// objects per request, and Cleanup lists at every Unlock.
	listTimeout = 15 * time.Minute
	// callTimeout covers every other call; Delete adds deletePer100 for
	// each 100 refs.
	callTimeout  = 2 * time.Minute
	deletePer100 = time.Second
)

// ObjectTimeout is how long a Put or Get of size bytes may take.
func ObjectTimeout(size int64) time.Duration {
	return objectFloor + time.Duration(size)*time.Second/objectRate
}

func deleteTimeout(refs int) time.Duration {
	return callTimeout + time.Duration((refs+99)/100)*deletePer100
}

// WithTimeouts gives every call through backend, and through the Stores it
// returns, a deadline. Run is left alone: it lasts as long as the
// connection.
func WithTimeouts(backend Backend) Backend {
	timed := timedBackend{backend}
	if sharing, ok := backend.(Sharing); ok {
		return timedSharing{timed, sharing}
	}
	return timed
}

// StoreWithTimeouts gives every call through store a deadline, as
// WithTimeouts does a backend's Stores: for a Store not found through a
// Backend, such as a Storage Account's.
func StoreWithTimeouts(store Store) Store {
	timed, _ := timedStore{}.wrap(store, nil)
	return timed
}

type timedBackend struct{ Backend }

// Waits passes on the slow-downs of a Throttled Backend, so wrapping it
// doesn't hide them from More (#474); any other Backend has none.
func (backend timedBackend) Waits() Waits {
	if throttled, ok := backend.Backend.(Throttled); ok {
		return throttled.Waits()
	}
	return Waits{}
}

func (backend timedBackend) Store(ctx context.Context, name string) (Store, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return timedStore{}.wrap(backend.Backend.Store(ctx, name))
}

type timedSharing struct {
	timedBackend
	sharing Sharing
}

func (backend timedSharing) Stores(ctx context.Context) ([]StoreInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return backend.sharing.Stores(ctx)
}

func (backend timedSharing) Open(ctx context.Context, id string) (Store, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return timedStore{}.wrap(backend.sharing.Open(ctx, id))
}

func (backend timedSharing) Create(ctx context.Context, title string) (StoreInfo, Store, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	info, store, err := backend.sharing.Create(ctx, title)
	timed, _ := timedStore{}.wrap(store, nil)
	return info, timed, err
}

func (backend timedSharing) Drop(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return backend.sharing.Drop(ctx, id)
}

type timedStore struct{ Store }

func (timedStore) wrap(store Store, err error) (Store, error) {
	if store == nil {
		return nil, err
	}
	if hashing, ok := store.(Hashing); ok { // so the Mirror still sees it (#228)
		return timedHashing{timedStore{store}, hashing}, err
	}
	return timedStore{store}, err
}

type timedHashing struct {
	timedStore
	hashing Hashing
}

func (store timedHashing) PutHashed(ctx context.Context, name string, data io.Reader, size int64, sha256 string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, ObjectTimeout(size))
	defer cancel()
	return store.hashing.PutHashed(ctx, name, data, size, sha256)
}

func (store timedHashing) Hash(ctx context.Context, ref string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return store.hashing.Hash(ctx, ref)
}

func (store timedStore) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, ObjectTimeout(size))
	defer cancel()
	return store.Store.Put(ctx, name, data, size)
}

func (store timedStore) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ObjectTimeout(length))
	defer cancel()
	return store.Store.Get(ctx, ref, offset, length)
}

func (store timedStore) Delete(ctx context.Context, refs ...string) error {
	ctx, cancel := context.WithTimeout(ctx, deleteTimeout(len(refs)))
	defer cancel()
	return store.Store.Delete(ctx, refs...)
}

func (store timedStore) List(ctx context.Context) ([]Object, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	return store.Store.List(ctx)
}
