package vault

import (
	"context"
	"testing"
	"time"
)

// The repair pass waits until files haven't been opened for a while (#473).
func TestRepairWaitsForBrowsingToGoQuiet(t *testing.T) {
	old := browsingQuiet
	browsingQuiet = 50 * time.Millisecond
	t.Cleanup(func() { browsingQuiet = old })

	var b browsing
	start := time.Now()
	if err := b.quiet(t.Context()); err != nil || time.Since(start) > 20*time.Millisecond {
		t.Errorf("nothing opened: waited %v, %v", time.Since(start), err)
	}
	b.opened()
	start = time.Now()
	if err := b.quiet(t.Context()); err != nil || time.Since(start) < 40*time.Millisecond {
		t.Errorf("just opened: waited only %v, %v", time.Since(start), err)
	}
	b.opened()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.quiet(ctx); err == nil {
		t.Error("quiet didn't stop when ctx ended")
	}
}
