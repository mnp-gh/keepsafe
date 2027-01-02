package storage

import (
	"context"
	"io"
	"time"
)

const (
	objectFloor  = time.Minute
	objectRate   = 256 << 10
	listTimeout  = 15 * time.Minute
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
// returns, a deadline, and measures their transfers (Measured). Run is left
// alone: it lasts as long as the connection.
func WithTimeouts(backend Backend) Backend {
	timed := timedBackend{backend, &Speed{}, &Throttles{}}
	if sharing, ok := backend.(Sharing); ok {
		return timedSharing{timed, sharing}
	}
	return timed
}

// StoreWithTimeouts gives every call through store a deadline, as
// WithTimeouts does a backend's Stores: for a Store not found through a
// Backend, such as a Storage Account's. speed, if set, measures its
// transfers.
func StoreWithTimeouts(store Store, speed *Speed) Store {
	timed, _ := timedStore{speed: speed}.wrap(store, nil)
	return timed
}

type timedBackend struct {
	Backend
	speed     *Speed
	throttles *Throttles
}

const ownAccount = ""

// Speed implements Measured.
func (backend timedBackend) Speed() *Speed { return backend.speed }

// Waits passes on the slow-downs of a Throttled Backend, so wrapping it
// doesn't hide them from More (#474), and adds its Stores' timeouts.
func (backend timedBackend) Waits() Waits {
	var waits Waits
	if throttled, ok := backend.Backend.(Throttled); ok {
		waits = throttled.Waits()
	}
	waits.Timeouts += backend.throttles.All()[ownAccount].Timeouts
	return waits
}

func (backend timedBackend) Store(ctx context.Context, name string) (Store, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return backend.watch(backend.Backend.Store(ctx, name))
}

func (backend timedBackend) watch(store Store, err error) (Store, error) {
	timed, err := timedStore{speed: backend.speed}.wrap(store, err)
	if timed == nil {
		return nil, err
	}
	return backend.throttles.Watch(ownAccount, timed), err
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
	return backend.watch(backend.sharing.Open(ctx, id))
}

func (backend timedSharing) Create(ctx context.Context, title string) (StoreInfo, Store, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	info, store, err := backend.sharing.Create(ctx, title)
	timed, err := backend.watch(store, err)
	return info, timed, err
}

func (backend timedSharing) Drop(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return backend.sharing.Drop(ctx, id)
}

type timedStore struct {
	Store
	speed *Speed
}

func (timed timedStore) wrap(store Store, err error) (Store, error) {
	if store == nil {
		return nil, err
	}
	if hashing, ok := store.(Hashing); ok {
		return timedHashing{timedStore{store, timed.speed}, hashing}, err
	}
	return timedStore{store, timed.speed}, err
}

type timedHashing struct {
	timedStore
	hashing Hashing
}

func (store timedHashing) PutHashed(ctx context.Context, name string, data io.Reader, size int64, sha256 string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, ObjectTimeout(size))
	defer cancel()
	return store.sent(size, func() (string, error) { return store.hashing.PutHashed(ctx, name, data, size, sha256) })
}

func (store timedHashing) Hash(ctx context.Context, ref string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return store.hashing.Hash(ctx, ref)
}

func (store timedStore) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, ObjectTimeout(size))
	defer cancel()
	return store.sent(size, func() (string, error) { return store.Store.Put(ctx, name, data, size) })
}

func (store timedStore) sent(size int64, put func() (string, error)) (string, error) {
	ended := store.speed.began(true)
	ref, err := put()
	if err != nil {
		size = 0
	}
	ended(size)
	return ref, err
}

func (store timedStore) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ObjectTimeout(length))
	defer cancel()
	ended := store.speed.began(false)
	data, err := store.Store.Get(ctx, ref, offset, length)
	ended(int64(len(data)))
	return data, err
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
