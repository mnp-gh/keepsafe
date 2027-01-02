package journal

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"obsignet/internal/seal"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

func newEntries() State { return &entries{} }

func TestMoveTo(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, "a", "b")
	if err := journal.snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	journal.create(t, "c")
	if to, err := MovedTo(ctx, journal.objects, journal.key); err != nil || to != nil {
		t.Fatalf("before the move: %v, %v", to, err)
	}

	a, b := &storagetest.Named{}, &storagetest.Named{}
	accounts := []string{"one", "two"}
	if err := MoveTo(ctx, journal.objects, storage.Both(a, b), journal.key, Moving{Accounts: accounts, NewState: newEntries}); err != nil {
		t.Fatal(err)
	}
	if to, err := MovedTo(ctx, journal.objects, journal.key); err != nil || !slices.Equal(to, accounts) {
		t.Fatalf("after the move: %v, %v", to, err)
	}
	if _, err := journal.reopen(t); !errors.Is(err, ErrMoved) {
		t.Fatalf("opening the old Journal: %v, want ErrMoved", err)
	}
	names, refs := journal.names()
	last := names[len(names)-1]
	sealed, _ := journal.objects.Get(ctx, refs[last], 0, 1<<20)
	if _, err := seal.OpenBytes(journal.key, recordContext(journal.sequence+1, journal.lastHash), sealed); err == nil {
		t.Fatal("the moved record opens as an ordinary one")
	}

	for _, store := range []*storagetest.Named{a, b} {
		state := &entries{}
		reopened, err := Open(ctx, store, journal.key, state)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(state.IDs, []EntryID{"a", "b", "c"}) || reopened.sequence != journal.sequence {
			t.Fatalf("copy holds %v at %d", state.IDs, reopened.sequence)
		}
	}
}

// A copy that rebuilds something else leaves the Journal where it was.
func TestMoveToChecksTheCopy(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, "a")
	stale := &storagetest.Named{}
	other, err := Open(ctx, stale, journal.key, &entries{})
	if err != nil {
		t.Fatal(err)
	}
	other.window = 0
	if err := other.Append(ctx, Change{Kind: Create, Entry: "x"}); err != nil {
		t.Fatal(err)
	}
	switched := false
	moving := Moving{Accounts: []string{"one", "two"}, NewState: newEntries, Switch: func(context.Context) error { switched = true; return nil }}
	if err := MoveTo(ctx, journal.objects, stale, journal.key, moving); err == nil || switched {
		t.Fatal("moved onto a different Journal")
	}
	if to, _ := MovedTo(ctx, journal.objects, journal.key); to != nil {
		t.Fatalf("marked moved to %v", to)
	}
	if _, err := journal.reopen(t); err != nil {
		t.Fatalf("the Journal no longer opens: %v", err)
	}
}

// Allow can keep a Journal where it is, before anything is copied.
func TestMoveToAsksAllow(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, "a")
	to := &storagetest.Named{}
	refused := errors.New("handed")
	moving := Moving{Accounts: []string{"one", "two"}, NewState: newEntries, Allow: func(state State) error {
		if !slices.Equal(state.(*entries).IDs, []EntryID{"a"}) {
			t.Errorf("Allow saw %v", state)
		}
		return refused
	}}
	if err := MoveTo(ctx, journal.objects, to, journal.key, moving); !errors.Is(err, refused) || len(to.Names()) > 0 {
		t.Fatalf("%v, copied %v", err, to.Names())
	}
}

type pausedCopy struct {
	storage.NamedStore
	reached chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (paused *pausedCopy) Put(ctx context.Context, name string, body io.Reader, size int64) (string, error) {
	paused.once.Do(func() {
		close(paused.reached)
		<-paused.resume
	})
	return paused.NamedStore.Put(ctx, name, body, size)
}

func hold(store storage.NamedStore) *pausedCopy {
	return &pausedCopy{NamedStore: store, reached: make(chan struct{}), resume: make(chan struct{})}
}

// Changes are taken while a Journal is copied, land in the copy in order,
// and a Snapshot falling due meanwhile waits rather than trim what is being
// copied (#612).
func TestMoveTakesChangesWhileCopying(t *testing.T) {
	for _, staged := range []bool{false, true} {
		var journal *testJournal
		if staged {
			each := newStaged(t, plain)
			each.run(t)
			journal = each.testJournal
		} else {
			journal = newJournal(t)
		}
		journal.create(t, "a", "b")
		named := &storagetest.Named{}
		to := hold(named)
		moved := make(chan error, 1)
		go func() { moved <- journal.Move(ctx, to, Moving{Accounts: []string{"one"}, NewState: newEntries}) }()
		<-to.reached
		journal.create(t, "c")
		changes := make([]Change, SnapshotChanges)
		for i := range changes {
			changes[i] = Change{Kind: Rename, Entry: "c"}
		}
		if err := journal.Append(ctx, changes...); err != nil {
			t.Fatal(err)
		}
		close(to.resume)
		if err := <-moved; err != nil {
			t.Fatalf("staged %v: %v", staged, err)
		}
		journal.create(t, "d")
		if err := journal.RecordsSettled(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := journal.SnapshotSettled(t.Context()); err != nil {
			t.Fatal(err)
		}
		state := &entries{}
		if _, err := Open(ctx, named, journal.key, state); err != nil {
			t.Fatalf("staged %v: %v", staged, err)
		}
		if got := slices.Compact(slices.Clone(state.IDs)); len(state.IDs) != SnapshotChanges+4 || !slices.Equal(got, []EntryID{"a", "b", "c", "d"}) {
			t.Errorf("staged %v: the copy holds %d, %v", staged, len(state.IDs), got)
		}
		if to, err := MovedTo(ctx, journal.objects, journal.key); err != nil || len(to) != 1 {
			t.Errorf("staged %v: the old Journal says %v, %v", staged, to, err)
		}
		if !slices.ContainsFunc(named.Names(), func(name string) bool { return strings.HasPrefix(name, "s-") }) {
			t.Errorf("staged %v: the Snapshot that fell due never came", staged)
		}
	}
}

// A move that fails after Changes came in leaves the Journal writing where
// it was, and able to move again (#612).
func TestAFailedMoveKeepsWhatCameMeanwhile(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, "a")
	to := hold(&storagetest.Named{})
	refused := errors.New("refused")
	moved := make(chan error, 1)
	go func() {
		moved <- journal.Move(ctx, to, Moving{Accounts: []string{"one"}, NewState: newEntries, Switch: func(context.Context) error { return refused }})
	}()
	<-to.reached
	journal.create(t, "b")
	close(to.resume)
	if err := <-moved; !errors.Is(err, refused) {
		t.Fatalf("Move = %v", err)
	}
	journal.create(t, "c")
	again, err := journal.reopen(t)
	if err != nil || !slices.Equal(again.state.IDs, []EntryID{"a", "b", "c"}) {
		t.Fatalf("reopened with %+v, %v", again, err)
	}
	if err := journal.Snapshot(ctx); err != nil {
		t.Errorf("a Snapshot after a failed move: %v", err)
	}
}

// A copy that joins gets every Change from then on, and the Stores it came
// from stay as they are, with no final record (#554).
func TestACopyJoins(t *testing.T) {
	a, b, c := &storagetest.Named{}, &storagetest.Named{}, &storagetest.Named{}
	home := storage.Both(a, b)
	key := newJournal(t).key
	state := &entries{}
	opened, err := Open(ctx, home, key, state)
	if err != nil {
		t.Fatal(err)
	}
	journal := &testJournal{opened, nil, key, state}
	journal.create(t, "a")
	err = journal.Move(ctx, c, Moving{NewState: newEntries, Joins: true, Switch: func(context.Context) error { home.Join("c", c); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	journal.create(t, "b")
	for _, store := range []*storagetest.Named{a, b, c} {
		state := &entries{}
		if _, err := Open(ctx, store, key, state); err != nil || !slices.Equal(state.IDs, []EntryID{"a", "b"}) {
			t.Errorf("a copy holds %v, %v", state.IDs, err)
		}
	}
}
