// Package storagetest is an in-memory storage.Backend for tests.
package storagetest

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strconv"
	"sync"
	"time"

	"keepsafe/internal/storage"
)

// Store keeps objects in memory. Tests can reach in to tamper with them, and
// BytesRead counts what Get returned, to check range reads.
type Store struct {
	// Now dates new objects; it defaults to time.Now.
	Now func() time.Time

	mu        sync.Mutex
	gone      bool     // its Backend removed it
	objects   []object // oldest first
	lastRef   int
	bytesRead int64
}

type object struct {
	ref     string
	name    string
	data    []byte
	created time.Time
}

func (store *Store) Put(_ context.Context, name string, data io.Reader, size int64) (string, error) {
	body, err := io.ReadAll(data)
	if err != nil {
		return "", err
	}
	if int64(len(body)) != size {
		return "", io.ErrUnexpectedEOF
	}
	now := time.Now
	if store.Now != nil {
		now = store.Now
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	if store.gone {
		return "", storage.ErrStoreGone
	}
	store.lastRef++
	ref := strconv.Itoa(store.lastRef)
	store.objects = append(store.objects, object{ref, name, body, now()})
	return ref, nil
}

func (store *Store) Get(_ context.Context, ref string, offset, length int64) ([]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.gone {
		return nil, storage.ErrStoreGone
	}
	position := store.find(ref)
	if position < 0 {
		return nil, storage.ErrNotFound
	}
	data := store.objects[position].data
	if offset < 0 || length < 0 || offset+length > int64(len(data)) {
		return nil, io.ErrUnexpectedEOF
	}
	store.bytesRead += length
	return bytes.Clone(data[offset : offset+length]), nil
}

func (store *Store) Delete(_ context.Context, refs ...string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.gone {
		return storage.ErrStoreGone
	}
	store.objects = slices.DeleteFunc(store.objects, func(o object) bool {
		return slices.Contains(refs, o.ref)
	})
	return nil
}

func (store *Store) List(context.Context) ([]storage.Object, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.gone {
		return nil, storage.ErrStoreGone
	}
	var list []storage.Object
	for _, o := range store.objects {
		list = append(list, storage.Object{Ref: o.ref, Name: o.name, Size: int64(len(o.data)), Created: o.created})
	}
	return list, nil
}

func (store *Store) vanish() {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.gone, store.objects = true, nil
}

// Data returns an object's stored bytes, or nil if it is gone.
func (store *Store) Data(ref string) []byte {
	store.mu.Lock()
	defer store.mu.Unlock()
	if position := store.find(ref); position >= 0 {
		return store.objects[position].data
	}
	return nil
}

// SetData replaces an object's stored bytes, as an attacker could.
func (store *Store) SetData(ref string, data []byte) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if position := store.find(ref); position >= 0 {
		store.objects[position].data = data
	}
}

// BytesRead is how many bytes Get has returned so far.
func (store *Store) BytesRead() int64 {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.bytesRead
}

func (store *Store) find(ref string) int {
	return slices.IndexFunc(store.objects, func(o object) bool { return o.ref == ref })
}
