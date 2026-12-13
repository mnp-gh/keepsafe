package storagetest

import (
	"context"
	"sync"

	"github.com/mnp-gh/keepsafe/internal/storage"
)

// Backend is a Storage Account whose channels live in memory. It outlives
// any one connection, as Telegram does, so a test can Open a drive again.
type Backend struct {
	mu       sync.Mutex
	channels map[string]*Channel
}

func (backend *Backend) Run(ctx context.Context, connected func(storage.Identity)) error {
	connected(storage.Identity{ID: 7, Username: "storage_account"})
	<-ctx.Done()
	return nil
}

func (backend *Backend) Channel(_ context.Context, title string) (storage.Channel, error) {
	return backend.Named(title), nil
}

// Named returns the channel with this title, creating it if needed.
func (backend *Backend) Named(title string) *Channel {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.channels == nil {
		backend.channels = map[string]*Channel{}
	}
	if backend.channels[title] == nil {
		backend.channels[title] = &Channel{}
	}
	return backend.channels[title]
}

// Titles lists the channels created so far.
func (backend *Backend) Titles() []string {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	var titles []string
	for title := range backend.channels {
		titles = append(titles, title)
	}
	return titles
}
