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

// me is the identity the tests' uploads belong to.
const me = "me@example.com"

func write(table *Table, id string, offset int64, part string) (int64, error) {
	return table.Write(id, me, offset, strings.NewReader(part), int64(len(part)))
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
	id := table.Add(destination, 6, me)
	if offset, err := table.Write(id, me, 0, brokenPart{strings.NewReader("ab")}, 3); !errors.Is(err, ErrBadPart) || offset != 2 {
		t.Fatalf("broken Part: %d, %v", offset, err)
	}
	if offset, err := write(table, id, 2, "cdef"); err != nil || offset != 6 || destination.String() != "abcdef" {
		t.Errorf("resumed: %d, %v, wrote %q", offset, err, destination.String())
	}
}

func TestPartsGoInOrderAndTheLastCommits(t *testing.T) {
	table, destination := New(), &fakeDestination{}
	id := table.Add(destination, 6, me)

	if offset, err := write(table, id, 3, "def"); !errors.Is(err, ErrOffset) || offset != 0 {
		t.Errorf("Part ahead of the offset: %d, %v", offset, err)
	}
	if offset, err := write(table, id, 0, "abc"); err != nil || offset != 3 {
		t.Fatalf("first Part: %d, %v", offset, err)
	}
	if offset, _ := table.Offset(id, me); offset != 3 {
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
	if _, err := table.Offset(id, me); !errors.Is(err, ErrNotFound) {
		t.Errorf("a finished upload is still there: %v", err)
	}
}

func TestIdleUploadsAreDeleted(t *testing.T) {
	table, clock := New(), time.Unix(1_000_000, 0)
	table.now = func() time.Time { return clock }
	idle, busy := &fakeDestination{}, &fakeDestination{}
	idleID, busyID := table.Add(idle, 10, me), table.Add(busy, 10, me)

	clock = clock.Add(Idle / 2)
	write(table, busyID, 0, "a")
	clock = clock.Add(Idle / 2)
	table.deleteIdle()

	if _, err := table.Offset(idleID, me); !errors.Is(err, ErrNotFound) || !idle.aborted {
		t.Errorf("idle upload: %v, aborted %v", err, idle.aborted)
	}
	if _, err := table.Offset(busyID, me); err != nil || busy.aborted {
		t.Errorf("busy upload: %v, aborted %v", err, busy.aborted)
	}
}

func TestEndingRunDeletesEveryUpload(t *testing.T) {
	table, destination := New(), &fakeDestination{}
	id := table.Add(destination, 10, me)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	table.Run(ctx)
	if _, err := table.Offset(id, me); !errors.Is(err, ErrNotFound) || !destination.aborted {
		t.Errorf("after Run ended: %v, aborted %v", err, destination.aborted)
	}
}

func TestDeleteAbortsAnUploadForItsOwnerOnly(t *testing.T) {
	table, destination := New(), &fakeDestination{}
	id := table.Add(destination, 6, me)
	write(table, id, 0, "abc")
	if err := table.Delete(id, "other@example.com"); !errors.Is(err, ErrNotFound) || destination.aborted {
		t.Errorf("another identity's delete: %v, aborted %v", err, destination.aborted)
	}
	if err := table.Delete(id, me); err != nil || !destination.aborted {
		t.Errorf("delete: %v, aborted %v", err, destination.aborted)
	}
	if _, err := write(table, id, 3, "def"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Part after delete: %v", err)
	}
	if err := table.Delete(id, me); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
}

func TestOnlyItsOwnerContinuesAnUpload(t *testing.T) {
	table := New()
	id := table.Add(&fakeDestination{}, 6, me)
	if _, err := table.Write(id, "other@example.com", 0, strings.NewReader("abc"), 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("another identity's Part: %v", err)
	}
	if _, err := table.Offset(id, "other@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("another identity's offset: %v", err)
	}
	if offset, err := write(table, id, 0, "abc"); err != nil || offset != 3 {
		t.Errorf("the owner's Part: %d, %v", offset, err)
	}
}
