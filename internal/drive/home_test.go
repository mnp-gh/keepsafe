package drive

import (
	"errors"
	"testing"

	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

func TestJournalHomeMovesTheJournalOnce(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	drive := mustOpen(t, backend, key)
	storeFile(t, drive, key, "f", "notes.txt", "hello")
	want := snapshotOf(t, drive)

	if home, _, err := JournalHome(ctx, backend, key, nil, false); err != nil || isBoth(home) {
		t.Fatalf("without accounts: %T, %v", home, err)
	}
	one, two := &storagetest.Named{}, &storagetest.Named{}
	accounts := map[string]storage.NamedStore{"one": one, "two": two}

	two.SetDown(true)
	if home, _, err := JournalHome(ctx, backend, key, accounts, false); err != nil || isBoth(home) {
		t.Fatalf("with an account down: %T, %v", home, err)
	}
	two.SetDown(false)

	home, on, err := JournalHome(ctx, backend, key, accounts, false)
	if err != nil || !isBoth(home) || len(on) != 2 {
		t.Fatalf("moving: %T on %v, %v", home, on, err)
	}
	moved, err := OpenWithAccounts(ctx, backend, nil, home, "", key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshotOf(t, moved); got != want {
		t.Fatalf("moved drive:\n%s\nwant\n%s", got, want)
	}
	record(t, moved, journal.Change{Kind: journal.Rename, Entry: "f", Name: "renamed.txt"})
	if len(one.Names()) != len(two.Names()) {
		t.Fatalf("the Journal Accounts differ: %v and %v", one.Names(), two.Names())
	}

	if _, err := openDrive(ctx, backend, key, nil); !errors.Is(err, journal.ErrMoved) {
		t.Fatalf("opening the old Journal: %v, want ErrMoved", err)
	}
	again, _, err := JournalHome(ctx, backend, key, accounts, false)
	if err != nil || !isBoth(again) {
		t.Fatalf("after the move: %T, %v", again, err)
	}
	reopened, err := OpenWithAccounts(ctx, backend, nil, again, "", key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.Index.Entry("f"); !ok || snapshotOf(t, reopened) == want {
		t.Fatal("the rename is lost")
	}
	if _, _, err := JournalHome(ctx, backend, key, nil, false); err == nil {
		t.Fatal("opened without the Journal Accounts it moved to")
	}
}

func isBoth(store storage.Store) bool {
	_, ok := store.(*storage.BothStores)
	return ok
}
