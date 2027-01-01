package vault

import (
	"context"
	"sync"
	"time"
)

// browsingQuiet is how long after a file or thumbnail was last opened the
// repair pass waits before moving more (#473). A variable for tests.
var browsingQuiet = 10 * time.Second

// browsing knows when a file was last opened, so the repair pass's moves
// can keep out of the way: they read from the same Telegram connection.
type browsing struct {
	mu   sync.Mutex
	last time.Time
}

// opened notes that a file or thumbnail is being read now.
func (browsing *browsing) opened() {
	browsing.mu.Lock()
	defer browsing.mu.Unlock()
	browsing.last = time.Now()
}

// quiet returns once nothing has been opened for browsingQuiet, or when
// ctx ends.
func (browsing *browsing) quiet(ctx context.Context) error {
	for {
		browsing.mu.Lock()
		left := browsingQuiet - time.Since(browsing.last)
		browsing.mu.Unlock()
		if left <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(left):
		}
	}
}
