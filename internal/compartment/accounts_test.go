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
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// accountsForTest are two Journal Accounts, "ja" and "jb", and "p1".
type accountsForTest struct {
	mu     sync.Mutex
	stores map[string]*storagetest.Named // by account+"/"+name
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

func (accounts *accountsForTest) JournalStores(name string) map[string]storage.Store {
	return map[string]storage.Store{"ja": accounts.store("ja", name), "jb": accounts.store("jb", name)}
}

func (accounts *accountsForTest) Stores(name string) content.AccountStores {
	stores := accounts.JournalStores(name)
	stores["p1"] = accounts.store("p1", name)
	return content.Fixed(stores)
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
	if _, err := drive.Open(ctx, backend, key, nil); err != nil {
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

	// Renaming puts "n" again under the same name: it must not then delete it.
	if err := created.Rename(ctx, key, "Wedding 2027"); err != nil {
		t.Fatal(err)
	}
	if err := created.Hand(ctx, backend, "keeper@example.com", "@guest", []byte("2fa")); !errors.Is(err, ErrOnAccounts) {
		t.Fatalf("Hand = %v, want ErrOnAccounts", err)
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
	if _, err := drive.Open(ctx, backend, key, nil); err != nil {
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
	if err := handed.Hand(ctx, backend, "keeper@example.com", "@guest", []byte("2fa")); err != nil {
		t.Fatal(err)
	}
	_, oldJournal := created.Stores()

	here, _ := withAccounts(t)
	here.Dir = before.Dir
	for pass := range 2 { // the first moves it, the second finds it moved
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
	if _, err := drive.Open(ctx, backend, key, nil); err != nil {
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
