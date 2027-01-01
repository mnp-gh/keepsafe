package vault

import (
	"context"
	"sync"
	"time"
)

var browsingQuiet = 10 * time.Second

type browsing struct {
	mu   sync.Mutex
	last time.Time
}

func (browsing *browsing) opened() {
	browsing.mu.Lock()
	defer browsing.mu.Unlock()
	browsing.last = time.Now()
}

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
