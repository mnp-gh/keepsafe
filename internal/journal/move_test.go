package journal

import (
	"context"
	"errors"
	"slices"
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
	// The old record chain can't open the last record, as an older Gateway
	// replaying it would try to.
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
