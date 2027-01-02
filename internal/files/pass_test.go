package files

import (
	"context"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

type heldReads struct {
	storage.Store
	reading chan struct{}
	release chan struct{}
}

func (held heldReads) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	held.reading <- struct{}{}
	select {
	case <-held.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return held.Store.Get(ctx, ref, offset, length)
}

func holdReads(f *testFiles) heldReads {
	held := heldReads{f.drive.Content.Store, make(chan struct{}, 9), make(chan struct{})}
	f.drive.Content.Store = held
	return held
}

func soon(t *testing.T, what string, happened <-chan struct{}) {
	t.Helper()
	select {
	case <-happened:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s didn't happen", what)
	}
}

// A pass moves as many Chunks at once as its Pace lets it, and every one
// ends up moved (#623).
func TestRepairMovesSeveralAtOnce(t *testing.T) {
	f := newFiles(t)
	for _, name := range []string{"a.bin", "b.bin", "c.bin", "d.bin"} {
		f.newFile(t, "", name, randomText(2<<20))
	}
	f.storeAll(t)
	withAccounts(f)
	held := holdReads(f)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if report, err := f.Repair(t.Context()); err != nil || report.Moved != 4 || report.Old != 0 {
			t.Errorf("Repair: %+v, %v", report, err)
		}
	}()
	soon(t, "a first read", held.reading)
	soon(t, "a second read beside it", held.reading)
	select {
	case <-held.reading:
		t.Error("more at once than an account starts with")
	case <-time.After(50 * time.Millisecond):
	}
	close(held.release)
	soon(t, "the end of the pass", ended)
}

// A move that waits for a slow account doesn't hold back those that don't
// use it, whichever comes first.
func TestRepairDoesntWaitForASlowAccount(t *testing.T) {
	f := newFiles(t)
	f.newFile(t, "", "old.bin", randomText(2<<20))
	f.storeAll(t)
	p, _ := withAccounts(f)
	id := f.newFile(t, "", "coded.bin", randomText(3<<20))
	f.storeAll(t)
	draining := f.chunk(t, id).Places[0].Account
	p.draining = map[string]bool{draining: true}
	held := holdReads(f)
	drained := make(chan struct{})
	f.Moved = func(kind Movement, _ int64, _ time.Duration) {
		if kind == Drain {
			close(drained)
		}
	}
	p.overflowFull = true
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if _, err := f.Repair(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	soon(t, "a read from Telegram", held.reading)
	soon(t, "the drain beside it", drained)
	close(held.release)
	soon(t, "the end of the pass", ended)
	for _, place := range f.chunk(t, id).Places {
		if place.Account == draining || place.Account == placement.Overflow {
			t.Errorf("a piece is on %q", place.Account)
		}
	}
}

// Small files go on while a big one from the same account waits for memory
// (#652).
func TestSmallFilesDontWaitForMemoryBehindABigOne(t *testing.T) {
	f := newFiles(t)
	f.Memory = NewMemory()
	big := f.newFile(t, "", "big.bin", randomText(2<<20))
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		f.newFile(t, "", name, name)
	}
	f.storeAll(t)
	withAccounts(f)
	free, err := f.Memory.hold(t.Context(), chunkMemory, chunkMemory)
	if err != nil {
		t.Fatal(err)
	}
	moved := make(chan struct{}, 9)
	f.Moved = func(Movement, int64, time.Duration) { moved <- struct{}{} }
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if report, err := f.Repair(t.Context()); err != nil || report.Moved != 4 {
			t.Errorf("Repair: %+v, %v", report, err)
		}
	}()
	for range 3 {
		soon(t, "a small file's move", moved)
	}
	select {
	case <-moved:
		t.Error("the big one didn't wait for memory")
	case <-time.After(50 * time.Millisecond):
	}
	free()
	soon(t, "the end of the pass", ended)
	if !f.chunk(t, big).Placed() {
		t.Error("the big one never moved")
	}
}

// Moves planned together count each other's bytes, so they don't overfill
// an account.
func TestPlannedMovesReserveTheirRoom(t *testing.T) {
	f := newFiles(t)
	f.newFile(t, "", "old.bin", randomText(2<<20))
	f.storeAll(t)
	p, _ := withAccounts(f)
	pass := f.newPass(seen{stored: map[content.Place]bool{}, answered: map[string]bool{}, delisted: func(string) bool { return false }, draining: f.draining})
	planned, ok := pass.plan(0)
	if !ok {
		t.Fatal("nothing planned")
	}
	for _, account := range planned.targets {
		if p.used[account] == 0 || planned.uses[account] == 0 {
			t.Errorf("%s has no room reserved", account)
		}
	}
	if planned.uses[placement.Overflow] != planned.chunk.Size {
		t.Errorf("uses %v", planned.uses)
	}
}
