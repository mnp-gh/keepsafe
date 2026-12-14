package upload

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

type fakeDestination struct {
	bytes.Buffer
	committed, aborted bool
}

func (fake *fakeDestination) Commit() error { fake.committed = true; return nil }
func (fake *fakeDestination) Abort()        { fake.aborted = true }

func TestPartsGoInOrderAndTheLastCommits(t *testing.T) {
	table, destination := New(), &fakeDestination{}
	id := table.Add(destination, 6)

	if offset, err := table.Write(id, 3, []byte("def")); !errors.Is(err, ErrOffset) || offset != 0 {
		t.Errorf("Part ahead of the offset: %d, %v", offset, err)
	}
	if offset, err := table.Write(id, 0, []byte("abc")); err != nil || offset != 3 {
		t.Fatalf("first Part: %d, %v", offset, err)
	}
	if offset, _ := table.Offset(id); offset != 3 {
		t.Errorf("Offset = %d", offset)
	}
	if _, err := table.Write(id, 3, []byte("defg")); !errors.Is(err, ErrTooLong) {
		t.Errorf("Part past the size: %v", err)
	}
	if offset, err := table.Write(id, 3, []byte("def")); err != nil || offset != 6 || !destination.committed {
		t.Fatalf("last Part: %d, %v, committed %v", offset, err, destination.committed)
	}
	if destination.String() != "abcdef" {
		t.Errorf("wrote %q", destination.String())
	}
	if _, err := table.Offset(id); !errors.Is(err, ErrNotFound) {
		t.Errorf("a finished upload is still there: %v", err)
	}
}

func TestIdleUploadsAreDeleted(t *testing.T) {
	table, clock := New(), time.Unix(1_000_000, 0)
	table.now = func() time.Time { return clock }
	idle, busy := &fakeDestination{}, &fakeDestination{}
	idleID, busyID := table.Add(idle, 10), table.Add(busy, 10)

	clock = clock.Add(Idle / 2)
	table.Write(busyID, 0, []byte("a"))
	clock = clock.Add(Idle / 2)
	table.deleteIdle()

	if _, err := table.Offset(idleID); !errors.Is(err, ErrNotFound) || !idle.aborted {
		t.Errorf("idle upload: %v, aborted %v", err, idle.aborted)
	}
	if _, err := table.Offset(busyID); err != nil || busy.aborted {
		t.Errorf("busy upload: %v, aborted %v", err, busy.aborted)
	}
}

func TestEndingRunDeletesEveryUpload(t *testing.T) {
	table, destination := New(), &fakeDestination{}
	id := table.Add(destination, 10)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	table.Run(ctx)
	if _, err := table.Offset(id); !errors.Is(err, ErrNotFound) || !destination.aborted {
		t.Errorf("after Run ended: %v, aborted %v", err, destination.aborted)
	}
}
