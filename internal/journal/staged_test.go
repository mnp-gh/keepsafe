package journal

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

type heldRecords struct {
	storage.Store
	release chan struct{}
	fail    chan error
}

func (held heldRecords) Put(ctx context.Context, name string, body io.Reader, size int64) (string, error) {
	if strings.HasPrefix(name, "r-") {
		select {
		case <-held.release:
		case err := <-held.fail:
			return "", err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return held.Store.Put(ctx, name, body, size)
}

type stagedJournal struct {
	*testJournal
	dir string
}

func openStaged(t *testing.T, store storage.Store, objects *storagetest.Store, key seal.Keys, dir string) (*stagedJournal, error) {
	t.Helper()
	state := &entries{}
	journal, err := OpenStaged(ctx, store, key, state, dir)
	if err != nil {
		return nil, err
	}
	return &stagedJournal{&testJournal{journal, objects, key, state}, dir}, nil
}

func newStaged(t *testing.T, store func(*storagetest.Store) storage.Store) *stagedJournal {
	t.Helper()
	objects := &storagetest.Store{}
	journal, err := openStaged(t, store(objects), objects, keys.NewMasterKeys().JournalKeys(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return journal
}

func plain(objects *storagetest.Store) storage.Store { return objects }

func (journal *stagedJournal) run(t *testing.T) {
	t.Helper()
	running, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		journal.Run(running)
		close(done)
	}()
	t.Cleanup(func() {
		stop()
		<-done
	})
}

func (journal *stagedJournal) settleRecords(t *testing.T) {
	t.Helper()
	waiting, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := journal.RecordsSettled(waiting); err != nil {
		t.Fatal(err)
	}
}

func (journal *stagedJournal) onDisk(t *testing.T) []string {
	t.Helper()
	found, err := os.ReadDir(journal.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range found {
		if entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	return names
}

func (journal *stagedJournal) reopenStaged(t *testing.T) *stagedJournal {
	t.Helper()
	again, err := openStaged(t, journal.objects, journal.objects, journal.key, journal.dir)
	if err != nil {
		t.Fatal(err)
	}
	return again
}

func TestAStagedChangeAnswersBeforeItGoesUp(t *testing.T) {
	var held heldRecords
	journal := newStaged(t, func(objects *storagetest.Store) storage.Store {
		held = heldRecords{objects, make(chan struct{}), make(chan error)}
		return held
	})
	journal.run(t)
	journal.create(t, "a")
	journal.create(t, "b")
	if names, _ := journal.names(); len(names) > 0 {
		t.Fatalf("in the Journal Store before the upload: %v", names)
	}
	if got := journal.onDisk(t); !slices.Equal(got, []string{recordName(1), recordName(2)}) {
		t.Fatalf("staged %v", got)
	}
	if saving := journal.Saving(); saving.Records != 2 || saving.Since.IsZero() {
		t.Errorf("Saving = %+v", saving)
	}
	close(held.release)
	journal.settleRecords(t)
	if names, _ := journal.names(); !slices.Equal(names, []string{recordName(1), recordName(2)}) {
		t.Errorf("uploaded %v", names)
	}
	if got := journal.onDisk(t); len(got) > 0 || journal.Saving().Records != 0 {
		t.Errorf("still staged %v, %+v", got, journal.Saving())
	}
	if replayed, err := journal.reopen(t); err != nil || !slices.Equal(replayed.state.IDs, []EntryID{"a", "b"}) {
		t.Errorf("replayed %v, %v", replayed.state.IDs, err)
	}
}

func TestStagedRecordsGoUpAfterARestart(t *testing.T) {
	journal := newStaged(t, plain)
	journal.create(t, "a")
	journal.create(t, "b")

	restarted := journal.reopenStaged(t)
	if !slices.Equal(restarted.state.IDs, []EntryID{"a", "b"}) {
		t.Fatalf("after a restart %v", restarted.state.IDs)
	}
	restarted.create(t, "c")
	restarted.run(t)
	restarted.settleRecords(t)
	if replayed, err := restarted.reopen(t); err != nil || !slices.Equal(replayed.state.IDs, []EntryID{"a", "b", "c"}) {
		t.Errorf("replayed %v, %v", replayed.state.IDs, err)
	}
	if got := restarted.onDisk(t); len(got) > 0 {
		t.Errorf("still staged %v", got)
	}
}

func TestAStagedRecordAlreadyUpIsNotReplayedTwice(t *testing.T) {
	journal := newStaged(t, plain)
	journal.run(t)
	journal.create(t, "a")
	journal.settleRecords(t)
	_, refs := journal.names()
	if err := os.WriteFile(filepath.Join(journal.dir, recordName(1)), journal.objects.Data(refs[recordName(1)]), 0o600); err != nil {
		t.Fatal(err)
	}

	restarted := journal.reopenStaged(t)
	if !slices.Equal(restarted.state.IDs, []EntryID{"a"}) || restarted.Saving().Records != 0 {
		t.Errorf("after a restart %v, %+v", restarted.state.IDs, restarted.Saving())
	}
	if got := restarted.onDisk(t); len(got) > 0 {
		t.Errorf("still staged %v", got)
	}
}

func TestASecondWriterStopsStagedChangesAndTheyAreSetAside(t *testing.T) {
	first := newStaged(t, plain)
	first.create(t, "staged")
	second, err := first.reopen(t)
	if err != nil {
		t.Fatal(err)
	}
	second.create(t, "from the second Gateway")

	first.run(t)
	waiting, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := first.RecordsSettled(waiting); !errors.Is(err, ErrSecondWriter) {
		t.Fatalf("RecordsSettled = %v, want ErrSecondWriter", err)
	}
	if err := first.Append(ctx, Change{Kind: Create, Entry: "more"}); !errors.Is(err, ErrSecondWriter) {
		t.Errorf("Append after a second writer: %v", err)
	}
	if saving := first.Saving(); saving.Records != 1 || !errors.Is(saving.Stopped, ErrSecondWriter) {
		t.Errorf("Saving = %+v", saving)
	}

	restarted := first.reopenStaged(t)
	if !slices.Equal(restarted.state.IDs, []EntryID{"from the second Gateway"}) {
		t.Errorf("after a restart %v", restarted.state.IDs)
	}
	if err := restarted.Append(ctx, Change{Kind: Create, Entry: "more"}); !errors.Is(err, ErrSetAside) {
		t.Errorf("Append after setting aside: %v", err)
	}
	aside, _ := filepath.Glob(filepath.Join(first.dir, "aside", "*", recordName(1)))
	if len(aside) != 1 || len(restarted.onDisk(t)) > 0 {
		t.Errorf("set aside %v, left %v", aside, restarted.onDisk(t))
	}
	if again := restarted.reopenStaged(t); again.Append(ctx, Change{Kind: Create, Entry: "next Unlock"}) != nil {
		t.Error("the next Unlock still refuses Changes")
	}
}

func TestWhenUpWaitsForTheUpload(t *testing.T) {
	journal := newStaged(t, plain)
	journal.create(t, "a")
	var ran atomic.Bool
	up := make(chan struct{})
	journal.WhenUp(ctx, func(context.Context) {
		ran.Store(true)
		close(up)
	})
	if ran.Load() {
		t.Fatal("ran before the upload")
	}
	journal.run(t)
	select {
	case <-up:
	case <-time.After(10 * time.Second):
		t.Fatal("never ran")
	}
}

func TestAFailedUploadIsTriedAgain(t *testing.T) {
	var held heldRecords
	journal := newStaged(t, func(objects *storagetest.Store) storage.Store {
		held = heldRecords{objects, make(chan struct{}), make(chan error, 1)}
		return held
	})
	held.fail <- errors.New("unreachable")
	journal.run(t)
	journal.create(t, "a")
	close(held.release)
	journal.settleRecords(t)
	if names, _ := journal.names(); !slices.Equal(names, []string{recordName(1)}) {
		t.Errorf("uploaded %v", names)
	}
}

func TestASnapshotGoesUpAfterItsRecords(t *testing.T) {
	journal := newStaged(t, plain)
	journal.create(t, manyIDs()...)
	if names, _ := journal.names(); len(names) > 0 {
		t.Fatalf("uploaded before Run: %v", names)
	}
	journal.run(t)
	journal.settleRecords(t)
	journal.settle(t)
	if names, _ := journal.names(); !slices.Equal(names, []string{recordName(1), snapshotName(1)}) {
		t.Errorf("uploaded %v", names)
	}
}

func TestMoveUploadsStagedRecordsFirst(t *testing.T) {
	journal := newStaged(t, plain)
	journal.create(t, "a")
	journal.run(t)
	to := &storagetest.Store{}
	if err := journal.Move(ctx, to, Moving{Accounts: []string{"x", "y"}, NewState: newEntries}); err != nil {
		t.Fatal(err)
	}
	journal.create(t, "b")
	journal.settleRecords(t)
	if replayed, err := open(t, to, journal.key); err != nil || !slices.Equal(replayed.state.IDs, []EntryID{"a", "b"}) {
		t.Errorf("moved %v, %v", replayed.state.IDs, err)
	}
}
