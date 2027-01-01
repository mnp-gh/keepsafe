package journal

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"obsignet/internal/storage"
)

type heldSnapshots struct {
	storage.Store
	release chan struct{}
	fail    chan error
}

func (held heldSnapshots) Put(ctx context.Context, name string, body io.Reader, size int64) (string, error) {
	if strings.HasPrefix(name, "s-") {
		select {
		case <-held.release:
		case err := <-held.fail:
			return "", err
		}
	}
	return held.Store.Put(ctx, name, body, size)
}

func manyIDs() []EntryID {
	many := make([]EntryID, SnapshotChanges)
	for i := range many {
		many[i] = "x"
	}
	return many
}

// A save that makes a Snapshot due returns before the Snapshot is
// uploaded, later saves don't wait for it either, and no second Snapshot
// starts while it uploads (#191).
func TestSnapshotsUploadInTheBackground(t *testing.T) {
	journal := newJournal(t)
	held := heldSnapshots{journal.objects, make(chan struct{}), make(chan error)}
	journal.store = held
	journal.create(t, manyIDs()...)
	journal.create(t, manyIDs()...)
	journal.create(t, "after")
	if names, _ := journal.names(); slices.ContainsFunc(names, func(name string) bool { return strings.HasPrefix(name, "s-") }) {
		t.Fatalf("a Snapshot before the upload was let through: %v", names)
	}
	held.release <- struct{}{}
	journal.settle(t)
	if journal.snapshotAt != 1 {
		t.Errorf("Snapshot at %d, want 1", journal.snapshotAt)
	}
	journal.create(t, "more")
	close(held.release)
	journal.settle(t)
	if journal.snapshotAt != 4 {
		t.Errorf("the next save's Snapshot is at %d, want 4", journal.snapshotAt)
	}
}

// A Snapshot that fails to upload is taken again on a later save (#191).
func TestAFailedSnapshotIsTakenAgain(t *testing.T) {
	journal := newJournal(t)
	held := heldSnapshots{journal.objects, make(chan struct{}), make(chan error, 1)}
	journal.store = held
	held.fail <- errors.New("unreachable")
	journal.create(t, manyIDs()...)
	journal.settle(t)
	if journal.snapshotAt != 0 {
		t.Fatalf("Snapshot at %d after a failed upload", journal.snapshotAt)
	}
	close(held.release)
	journal.create(t, "again")
	journal.settle(t)
	if journal.snapshotAt != 2 {
		t.Errorf("Snapshot at %d, want 2", journal.snapshotAt)
	}
}

// SnapshotSettled gives up when its context ends (#191).
func TestSnapshotSettledStopsAtItsDeadline(t *testing.T) {
	journal := newJournal(t)
	held := heldSnapshots{journal.objects, make(chan struct{}), make(chan error)}
	journal.store = held
	journal.create(t, manyIDs()...)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if err := journal.SnapshotSettled(ended); !errors.Is(err, context.Canceled) {
		t.Errorf("SnapshotSettled = %v", err)
	}
	close(held.release)
	journal.settle(t)
}
