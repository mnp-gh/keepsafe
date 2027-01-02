package compartment

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

type accountsForTest struct {
	mu     sync.Mutex
	stores map[string]*storagetest.Named
}

func (accounts *accountsForTest) store(account, name string) *storagetest.Named {
	accounts.mu.Lock()
	defer accounts.mu.Unlock()
	if accounts.stores == nil {
		accounts.stores = map[string]*storagetest.Named{}
	}
	key := account + "/" + name
	if accounts.stores[key] == nil {
		accounts.stores[key] = &storagetest.Named{}
	}
	return accounts.stores[key]
}

func (accounts *accountsForTest) JournalStores(name string) map[string]storage.NamedStore {
	return map[string]storage.NamedStore{"ja": accounts.store("ja", name), "jb": accounts.store("jb", name)}
}

func (accounts *accountsForTest) Stores(name string) content.AccountStores {
	return storagetest.Fixed{"ja": accounts.store("ja", name), "jb": accounts.store("jb", name), "p1": accounts.store("p1", name)}
}

func (accounts *accountsForTest) JournalNames(context.Context) ([]string, error) {
	accounts.mu.Lock()
	defer accounts.mu.Unlock()
	seen := map[string]bool{}
	for key, store := range accounts.stores {
		account, name, _ := strings.Cut(key, "/")
		if (account == "ja" || account == "jb") && len(store.Names()) > 0 {
			seen[name] = true
		}
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

func withAccounts(t *testing.T) (Local, *accountsForTest) {
	here := local(t)
	accounts := &accountsForTest{}
	here.Accounts = accounts
	return here, accounts
}

func TestCreateOnAccounts(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	if _, err := openDrive(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}
	here, accounts := withAccounts(t)
	created, err := Create(ctx, backend, key, here, "Wedding", false)
	if err != nil {
		t.Fatal(err)
	}
	contentInfo, journalInfo := created.Stores()
	if !created.OnAccounts() || journalInfo.Title != contentInfo.Title+AccountsJournalSuffix {
		t.Fatalf("on accounts %v, Journal Store %q", created.OnAccounts(), journalInfo.Title)
	}
	if slices.Contains(backend.Names(), contentInfo.Title+JournalSuffix) {
		t.Fatal("a Telegram Journal Store was made too")
	}
	a, b := accounts.store("ja", journalInfo.Title), accounts.store("jb", journalInfo.Title)
	if !slices.Contains(a.Names(), headerName) || !slices.Equal(a.Names(), b.Names()) {
		t.Fatalf("Journal Accounts hold %v and %v", a.Names(), b.Names())
	}

	if err := created.Rename(ctx, key, "Wedding 2027"); err != nil {
		t.Fatal(err)
	}
	if err := created.AddGuest(ctx, "member@example.com"); err != nil {
		t.Fatal(err)
	}

	found, _, err := Find(ctx, backend, key, here)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].ID != created.ID || found[0].Name() != "Wedding 2027" || !found[0].OnAccounts() || len(found[0].Guests()) != 1 {
		t.Fatalf("Find = %+v", found)
	}
	if gone, err := found[0].Gone(ctx, backend); err != nil || gone {
		t.Fatalf("Gone = %v, %v", gone, err)
	}

	if err := found[0].Shred(ctx, backend, here.Dir); err != nil {
		t.Fatal(err)
	}
	if len(a.Names())+len(b.Names()) > 0 || slices.Contains(backend.Names(), contentInfo.Title) {
		t.Fatalf("left: %v, %v, %v", a.Names(), b.Names(), backend.Names())
	}
	if _, err := os.Stat(filepath.Join(here.Dir, created.ID)); !os.IsNotExist(err) {
		t.Fatalf("local directory: %v", err)
	}
}

func TestTelegramCompartmentMoves(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	if _, err := openDrive(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}
	before := local(t)
	created, err := Create(ctx, backend, key, before, "Old", false)
	if err != nil {
		t.Fatal(err)
	}
	if created.OnAccounts() {
		t.Fatal("made on accounts without any")
	}
	if err := created.AddGuest(ctx, "member@example.com"); err != nil {
		t.Fatal(err)
	}
	handed, err := Create(ctx, backend, key, before, "Handed", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{handed.content, handed.journalID} {
		if err := backend.Hand(ctx, id, "@guest", []byte("2fa")); err != nil {
			t.Fatal(err)
		}
		if err := handed.Drive.Journal.Append(ctx, journal.Change{Kind: journal.Handed, Email: "keeper@example.com", Store: id, To: "@guest"}); err != nil {
			t.Fatal(err)
		}
	}
	_, oldJournal := created.Stores()

	here, _ := withAccounts(t)
	here.Dir = before.Dir
	for pass := range 2 {
		found, _, err := Find(ctx, backend, key, here)
		if err != nil {
			t.Fatal(err)
		}
		byName := map[string]*Compartment{}
		for _, each := range found {
			byName[each.Name()] = each
		}
		moved, kept := byName["Old"], byName["Handed"]
		if len(found) != 2 || moved == nil || !moved.OnAccounts() || len(moved.Guests()) != 1+pass || kept == nil || kept.OnAccounts() {
			t.Fatalf("Find = %d, moved %+v, handed %+v", len(found), moved, kept)
		}
		if err := moved.AddGuest(ctx, "another@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	telegram, err := backend.Open(ctx, oldJournal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h, _, _, err := readHeader(ctx, telegram, key); err != nil || !h.Moved {
		t.Fatalf("the Telegram header = %+v, %v", h, err)
	}
	if to, err := journal.MovedTo(ctx, telegram, key.CompartmentJournalKeys(created.ID)); err != nil || !slices.Equal(to, []string{"ja", "jb"}) {
		t.Fatalf("the Telegram Journal moved to %v, %v", to, err)
	}

	found, _, _ := Find(ctx, backend, key, here)
	for _, each := range found {
		if each.Name() == "Old" {
			if err := each.Shred(ctx, backend, here.Dir); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := backend.Open(ctx, oldJournal.ID); !errors.Is(err, storage.ErrStoreGone) {
		t.Fatalf("the old Telegram Journal Store: %v", err)
	}
}

// A move cut short after the copy got its header, before the Telegram one
// said so, is taken up again under the same name, and found once.
func TestMoveCutShortIsTakenUp(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{}
	if _, err := openDrive(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}
	before := local(t)
	created, err := Create(ctx, backend, key, before, "Old", false)
	if err != nil {
		t.Fatal(err)
	}
	here, accounts := withAccounts(t)
	here.Dir = before.Dir
	half := created.closed.header
	half.Pieces = "abc"
	both := onJournalAccounts(accounts, "abc"+AccountsJournalSuffix)
	if err := storage.CopyMissing(ctx, created.closed.journalStore, both, nil); err != nil {
		t.Fatal(err)
	}
	if err := putHeader(ctx, both, key, half); err != nil {
		t.Fatal(err)
	}

	found, _, err := Find(ctx, backend, key, here)
	if err != nil {
		t.Fatal(err)
	}
	if _, journalInfo := found[0].Stores(); len(found) != 1 || !found[0].OnAccounts() || journalInfo.Title != "abc"+AccountsJournalSuffix {
		t.Fatalf("Find = %d, %+v", len(found), found[0].closed.header)
	}
}

// A Compartment's Journal moves while open, to one account and Telegram,
// then to two accounts, then to one alone (#646); each time the pointer
// finds it, what it recorded before and after is kept, and the copy it left
// is deleted (#424).
func TestJournalMovesToItsChosenAccounts(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	if _, err := openDrive(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}
	here, accounts := withAccounts(t)
	created, err := Create(ctx, backend, key, here, "Wedding", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.AddGuest(ctx, "before@example.com"); err != nil {
		t.Fatal(err)
	}
	_, first := created.Stores()
	var home index.Home
	point := func(_ context.Context, to index.Home) error { home = to; return nil }

	if err := created.MoveJournal(ctx, backend, accounts, []string{"p1", ""}, point); err != nil {
		t.Fatal(err)
	}
	if home.Store == "" || !slices.Equal(home.Accounts, []string{"p1"}) || !slices.Equal(created.JournalOn(), []string{"p1", ""}) {
		t.Fatalf("home %+v, on %v", home, created.JournalOn())
	}
	if a := accounts.store("ja", first.Title); len(a.Names()) != 0 {
		t.Fatalf("the Journal it left holds %v", a.Names())
	}
	if err := created.AddGuest(ctx, "after@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := created.Rename(ctx, key, "Wedding 2027"); err != nil {
		t.Fatal(err)
	}
	find := func() *Compartment {
		t.Helper()
		here.Homes = map[string]index.Home{created.ID: home}
		found, _, err := Find(ctx, backend, key, here)
		if err != nil || len(found) != 1 {
			t.Fatalf("Find = %d, %v", len(found), err)
		}
		return found[0]
	}
	if found := find(); found.Name() != "Wedding 2027" || len(found.Guests()) != 2 || !slices.Equal(found.JournalOn(), []string{"p1", ""}) {
		t.Fatalf("found %q with %d Guests on %v", found.Name(), len(found.Guests()), found.JournalOn())
	}

	telegram := home.Store
	if err := created.MoveJournal(ctx, backend, accounts, []string{"ja", "p1"}, point); err != nil {
		t.Fatal(err)
	}
	if home.Store != "" || !slices.Equal(home.Accounts, []string{"ja", "p1"}) {
		t.Fatalf("home %+v", home)
	}
	if store, err := backend.Open(ctx, telegram); err == nil {
		if objects, _ := store.List(ctx); len(objects) != 0 {
			t.Fatalf("the Telegram side it left holds %d objects", len(objects))
		}
	}
	if found := find(); len(found.Guests()) != 2 || !slices.Equal(found.JournalOn(), []string{"ja", "p1"}) {
		t.Fatalf("found with %d Guests on %v", len(found.Guests()), found.JournalOn())
	}

	two := home.Name
	if err := created.MoveJournal(ctx, backend, accounts, []string{"p1"}, point); err != nil {
		t.Fatal(err)
	}
	if home.Store != "" || !slices.Equal(home.Accounts, []string{"p1"}) {
		t.Fatalf("home %+v", home)
	}
	if n := len(accounts.store("p1", two).Names()) + len(accounts.store("ja", two).Names()); n != 0 {
		t.Fatalf("the two it left hold %d objects", n)
	}
	if err := created.AddGuest(ctx, "alone@example.com"); err != nil {
		t.Fatal(err)
	}
	found := find()
	if len(found.Guests()) != 3 || !slices.Equal(found.JournalOn(), []string{"p1"}) {
		t.Fatalf("found with %d Guests on %v", len(found.Guests()), found.JournalOn())
	}
	if err := found.Shred(ctx, backend, here.Dir); err != nil {
		t.Fatal(err)
	}
	if n := len(accounts.store("p1", home.Name).Names()) + len(accounts.store("ja", home.Name).Names()); n != 0 {
		t.Fatalf("%d objects left after Shred", n)
	}
}

// A move that fails, here because its pointer can't be recorded, leaves the
// Journal where it was, still written to there (#424).
func TestAFailedJournalMoveLeavesItWhereItWas(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	if _, err := openDrive(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}
	here, accounts := withAccounts(t)
	created, err := Create(ctx, backend, key, here, "Wedding", false)
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("the drive's Journal refused")
	if err := created.MoveJournal(ctx, backend, accounts, []string{"p1", ""}, func(context.Context, index.Home) error { return refused }); !errors.Is(err, refused) {
		t.Fatalf("MoveJournal = %v", err)
	}
	if !slices.Equal(created.JournalOn(), []string{"ja", "jb"}) {
		t.Fatalf("on %v", created.JournalOn())
	}
	if err := created.AddGuest(ctx, "after@example.com"); err != nil {
		t.Fatal(err)
	}
	found, _, err := Find(ctx, backend, key, here)
	if err != nil || len(found) != 1 || len(found[0].Guests()) != 1 {
		t.Fatalf("Find = %+v, %v", found, err)
	}
}

// Once the drive has the new home, a failure to end the old Journal doesn't
// undo the move: the copy stays, is written to, and is what the next Unlock
// finds (#610).
func TestAJournalMoveThatCannotEndTheOldOneStillMoved(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	if _, err := openDrive(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}
	here, accounts := withAccounts(t)
	created, err := Create(ctx, backend, key, here, "Wedding", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.AddGuest(ctx, "before@example.com"); err != nil {
		t.Fatal(err)
	}
	_, first := created.Stores()
	down := func(on bool) {
		accounts.store("ja", first.Title).SetDown(on)
		accounts.store("jb", first.Title).SetDown(on)
	}
	var home index.Home
	if err := created.MoveJournal(ctx, backend, accounts, []string{"p1", ""}, func(_ context.Context, to index.Home) error {
		home = to
		down(true)
		return nil
	}); err != nil {
		t.Fatalf("MoveJournal = %v", err)
	}
	down(false)
	if !slices.Equal(created.JournalOn(), []string{"p1", ""}) {
		t.Errorf("on %v", created.JournalOn())
	}
	if err := created.AddGuest(ctx, "after@example.com"); err != nil {
		t.Fatal(err)
	}
	here.Homes = map[string]index.Home{created.ID: home}
	found, _, err := Find(ctx, backend, key, here)
	if err != nil || len(found) != 1 || len(found[0].Guests()) != 2 {
		t.Fatalf("Find = %+v, %v", found, err)
	}
	if left := accounts.store("ja", first.Title).Names(); len(left) != 0 {
		t.Errorf("the next Unlock left %v of the old Journal", left)
	}
}

func openDrive(ctx context.Context, backend storage.Backend, key keys.MasterKeys, staged []content.Version) (*drive.Drive, error) {
	journalStore, err := backend.Store(ctx, key.JournalStoreName())
	if err != nil {
		return nil, err
	}
	return drive.OpenWithAccounts(ctx, backend, nil, journalStore, "", key, staged)
}
