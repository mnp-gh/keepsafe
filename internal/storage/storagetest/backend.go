package storagetest

import (
	"context"
	"sync"

	"keepsafe/internal/storage"
)

// Backend is a Storage Backend whose Stores live in memory. It outlives any
// one connection, as a real backend does, so a test can Open a drive again.
type Backend struct {
	mu     sync.Mutex
	stores map[string]*Store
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
	if backend.stores == nil {
		backend.stores = map[string]*Store{}
	}
	if backend.stores[name] == nil {
		backend.stores[name] = &Store{}
	}
	return backend.stores[name]
}

// Names lists the Stores created so far.
func (backend *Backend) Names() []string {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	var names []string
	for name := range backend.stores {
		names = append(names, name)
	}
	return names
}
