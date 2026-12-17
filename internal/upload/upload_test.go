package upload

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type fakeDestination struct {
	bytes.Buffer
	committed, aborted bool
}

func (fake *fakeDestination) Commit() error { fake.committed = true; return nil }
func (fake *fakeDestination) Abort()        { fake.aborted = true }

func write(table *Table, id string, offset int64, part string) (int64, error) {
	return table.Write(id, offset, strings.NewReader(part), int64(len(part)))
}

// brokenPart yields its bytes and then fails, as a Part that breaks off does.
type brokenPart struct{ io.Reader }

func (part brokenPart) Read(buffer []byte) (int, error) {
	n, err := part.Reader.Read(buffer)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func TestAPartThatBreaksOffKeepsWhatArrived(t *testing.T) {
	table, destination := New(), &fakeDestination{}
	id := table.Add(destination, 6)
	if offset, err := table.Write(id, 0, brokenPart{strings.NewReader("ab")}, 3); !errors.Is(err, ErrBadPart) || offset != 2 {
		t.Fatalf("broken Part: %d, %v", offset, err)
	}
	if offset, err := write(table, id, 2, "cdef"); err != nil || offset != 6 || destination.String() != "abcdef" {
		t.Errorf("resumed: %d, %v, wrote %q", offset, err, destination.String())
	}
}

func TestPartsGoInOrderAndTheLastCommits(t *testing.T) {
	table, destination := New(), &fakeDestination{}
	id := table.Add(destination, 6)

	if offset, err := write(table, id, 3, "def"); !errors.Is(err, ErrOffset) || offset != 0 {
		t.Errorf("Part ahead of the offset: %d, %v", offset, err)
	}
	if offset, err := write(table, id, 0, "abc"); err != nil || offset != 3 {
		t.Fatalf("first Part: %d, %v", offset, err)
	}
	if offset, _ := table.Offset(id); offset != 3 {
		t.Errorf("Offset = %d", offset)
	}
	if _, err := write(table, id, 3, "defg"); !errors.Is(err, ErrTooLong) {
		t.Errorf("Part past the size: %v", err)
	}
	if offset, err := write(table, id, 3, "def"); err != nil || offset != 6 || !destination.committed {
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
	write(table, busyID, 0, "a")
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
