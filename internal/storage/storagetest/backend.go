package storagetest

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"keepsafe/internal/storage"
)

// Backend is a Storage Backend whose Stores live in memory. It outlives any
// one connection, as a real backend does, so a test can Open a drive again.
type Backend struct {
	// Password is the account's own, which Hand must be given.
	Password string

	mu     sync.Mutex
	stores []*held // in creation order
	lastID int
}

var _ storage.Sharing = (*Backend)(nil)

type held struct {
	info  storage.StoreInfo
	store *Store
	owner string // "" until Hand
}

func (backend *Backend) Run(ctx context.Context, connected func(account string)) error {
	connected("test_account")
	<-ctx.Done()
	return nil
}

func (backend *Backend) Store(_ context.Context, name string) (storage.Store, error) {
	return backend.Named(name), nil
}

// Named returns the Store with this name, creating it if needed.
func (backend *Backend) Named(name string) *Store {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	for _, h := range backend.stores {
		if h.info.Title == name {
			return h.store
		}
	}
	return backend.create(name).store
}

func (backend *Backend) create(title string) *held {
	backend.lastID++
	h := &held{info: storage.StoreInfo{ID: strconv.Itoa(backend.lastID), Title: title}, store: &Store{}}
	backend.stores = append(backend.stores, h)
	return h
}

// Names lists the Stores created so far.
func (backend *Backend) Names() []string {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	var names []string
	for _, h := range backend.stores {
		names = append(names, h.info.Title)
	}
	return names
}

func (backend *Backend) Stores(context.Context) ([]storage.StoreInfo, error) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	var list []storage.StoreInfo
	for _, h := range backend.stores {
		list = append(list, h.info)
	}
	return list, nil
}

func (backend *Backend) Open(_ context.Context, id string) (storage.Store, error) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	h := backend.find(id)
	if h == nil {
		return nil, storage.ErrStoreGone
	}
	return h.store, nil
}

func (backend *Backend) Create(_ context.Context, title string) (storage.StoreInfo, storage.Store, error) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	h := backend.create(title)
	return h.info, h.store, nil
}

func (backend *Backend) Hand(_ context.Context, id, to string, password []byte) error {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	h := backend.find(id)
	switch {
	case h == nil:
		return storage.ErrStoreGone
	case string(password) != backend.Password:
		return fmt.Errorf("%w: storagetest: wrong password", storage.ErrRefused)
	case h.owner != "":
		return fmt.Errorf("%w: storagetest: already handed to %s", storage.ErrRefused, h.owner)
	}
	h.owner = to
	return nil
}

// Owner is who a Store was handed to, or "" if it wasn't.
func (backend *Backend) Owner(id string) string {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if h := backend.find(id); h != nil {
		return h.owner
	}
	return ""
}

func (backend *Backend) Drop(_ context.Context, id string) error {
	backend.mu.Lock()
	h := backend.find(id)
	backend.mu.Unlock()
	switch {
	case h == nil:
		return storage.ErrStoreGone
	case h.owner != "":
		return fmt.Errorf("%w: storagetest: handed to %s", storage.ErrRefused, h.owner)
	}
	backend.Remove(id)
	return nil
}

// Remove deletes a Store, as its owner could from outside the Gateway. Its
// objects are gone, and any use of it fails, as Telegram's would.
func (backend *Backend) Remove(id string) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	for i, h := range backend.stores {
		if h.info.ID == id {
			h.store.vanish()
			backend.stores = append(backend.stores[:i], backend.stores[i+1:]...)
			return
		}
	}
}

func (backend *Backend) find(id string) *held {
	for _, h := range backend.stores {
		if h.info.ID == id {
			return h
		}
	}
	return nil
}
