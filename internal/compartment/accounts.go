package compartment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

// AccountsJournalSuffix ends the name of a Compartment's Journal Store on
// the Journal Accounts (#361), so Find opens only those.
const AccountsJournalSuffix = ".journal"

// ErrOnAccounts means a Compartment on the Storage Accounts was to be handed
// to a Keeper, which only a Telegram one can be (#361; #182 drops Keepers).
var ErrOnAccounts = errors.New("compartment: a Compartment on the Storage Accounts can't be handed to a Keeper")

// errHanded keeps a Compartment with a Store handed to a Guest on Telegram.
var errHanded = errors.New("a Store was handed to a Guest")

// Accounts is what Compartments use of the Owner's Storage Accounts.
type Accounts interface {
	// JournalStores are the Stores called name on the started Journal
	// Accounts, by account ID.
	JournalStores(name string) map[string]storage.Store
	// Stores are the Stores called name on every started account.
	Stores(name string) content.AccountStores
	// JournalNames are the names of the Stores on the Journal Accounts.
	JournalNames(ctx context.Context) ([]string, error)
}

// PiecesName is the name of its Stores on the Storage Accounts, or "" if
// it isn't there.
func (compartment *Compartment) PiecesName() string { return compartment.closed.header.Pieces }

// OnAccounts says it lives on the Storage Accounts.
func (compartment *Compartment) OnAccounts() bool { return compartment.closed.header.Pieces != "" }

// onJournalAccounts is the Store called name on both Journal Accounts, or
// nil without accounts or unless both have started.
func onJournalAccounts(accounts Accounts, name string) *storage.BothStores {
	if accounts == nil {
		return nil
	}
	stores := accounts.JournalStores(name)
	if len(stores) != 2 {
		return nil
	}
	ids := slices.Sorted(maps.Keys(stores))
	return storage.Both(stores[ids[0]], stores[ids[1]])
}

// journalAccountIDs are the started Journal Accounts' IDs, sorted.
func journalAccountIDs(accounts Accounts) []string {
	return slices.Sorted(maps.Keys(accounts.JournalStores("")))
}

// copied is a Compartment's header found on the Journal Accounts.
type copied struct {
	header       header
	named        sealedName
	journalInfo  storage.StoreInfo
	journalStore storage.Store
}

// findOnAccounts reads the header of every Compartment Journal Store on the
// Journal Accounts, by Compartment ID. What can't be read is logged.
func findOnAccounts(ctx context.Context, key keys.MasterKeys, local Local) map[string]copied {
	found := map[string]copied{}
	if local.Accounts == nil {
		return found
	}
	names, err := local.Accounts.JournalNames(ctx)
	if err != nil {
		log.Printf("Compartments: listing the Journal Accounts: %v", err)
		return found
	}
	var mu sync.Mutex
	inParallel(len(names), headersAtOnce, func(i int) {
		name := names[i]
		pieces, ok := strings.CutSuffix(name, AccountsJournalSuffix)
		both := onJournalAccounts(local.Accounts, name)
		if !ok || both == nil {
			return
		}
		h, named, ok, err := readHeader(ctx, both, key)
		switch {
		case err != nil:
			log.Printf("Compartment %q: %v", name, err)
		case ok && local.Homes[h.ID].Name == name:
			// Its home (#424), opened from the drive's pointer.
		case ok && local.Homes[h.ID].Name != "":
			// Moved for its chosen accounts (#424): this is what it left.
			if err := deleteAll(ctx, both); err != nil {
				log.Printf("Compartment %s: deleting a Journal it moved from: %v", h.ID, err)
			}
		case ok && h.Pieces == pieces:
			mu.Lock()
			found[h.ID] = copied{h, named, storage.StoreInfo{Title: name}, both}
			mu.Unlock()
		}
	})
	return found
}

// moveIfDue moves a Telegram Compartment's Journal Store, header and name to
// both Journal Accounts (#361), as the drive's Journal moved (#360), unless
// a Store of it was handed to a Guest. Its Content Store stays; new files go
// to the accounts. closed is updated to open it there. A move that fails is
// logged and leaves it on Telegram, for the next Unlock.
func moveIfDue(ctx context.Context, key keys.MasterKeys, local Local, closed *Closed) {
	if closed.header.Pieces != "" || local.Accounts == nil {
		return
	}
	pieces := closed.resume
	if pieces == "" {
		token := make([]byte, 8)
		rand.Read(token)
		pieces = hex.EncodeToString(token)
	}
	both := onJournalAccounts(local.Accounts, pieces+AccountsJournalSuffix)
	if both == nil {
		return
	}
	if err := both.Reachable(ctx); err != nil {
		log.Printf("Compartment %s: not moved to the Journal Accounts yet: %v", closed.ID, err)
		return
	}
	moved := closed.header
	moved.Pieces = pieces
	err := journal.MoveTo(ctx, closed.journalStore, both, key.CompartmentJournalKeys(closed.ID), journal.Moving{
		Accounts: journalAccountIDs(local.Accounts),
		NewState: func() journal.State { return &state{index: index.New()} },
		Allow: func(s journal.State) error {
			if s.(*state).handedAny() {
				return errHanded
			}
			return nil
		},
		Switch: func(ctx context.Context) error {
			// The copy's header names its pieces, then the one left on
			// Telegram says it moved: from here Find opens the copy.
			if err := putHeader(ctx, both, key, moved); err != nil {
				return err
			}
			left := closed.header
			left.Moved = true
			return replaceHeader(ctx, closed.journalStore, key, left)
		},
	})
	if errors.Is(err, errHanded) {
		return
	}
	if err != nil {
		log.Printf("Compartment %s: not moved to the Journal Accounts yet: %v", closed.ID, err)
		return
	}
	log.Printf("Compartment %s: moved to the Journal Accounts", closed.ID)
	closed.oldJournal = closed.journalInfo.ID
	closed.header, closed.journalStore, closed.resume = moved, both, ""
	closed.journalInfo = storage.StoreInfo{Title: pieces + AccountsJournalSuffix}
	closed.pieces = local.Accounts.Stores(pieces)
	closed.journalOn = journalAccountIDs(local.Accounts)
}

// homeStore is the Store a Compartment's Journal is kept in at home: on
// both its accounts, or on its account and its Telegram Store (#424).
func homeStore(ctx context.Context, sharing storage.Sharing, accounts Accounts, home index.Home) (storage.Store, error) {
	var sides []storage.Store
	for _, id := range home.Accounts {
		var store storage.Store
		if accounts != nil {
			store = accounts.Stores(home.Name).Store(id)
		}
		if store == nil {
			return nil, fmt.Errorf("its Journal is on %s, which hasn't started", id)
		}
		sides = append(sides, store)
	}
	if home.Telegram != "" {
		store, err := sharing.Open(ctx, home.Telegram)
		if err != nil {
			return nil, err
		}
		sides = append(sides, storage.ByName(store))
	}
	if len(sides) != 2 {
		return nil, fmt.Errorf("its Journal is in %d places, not 2", len(sides))
	}
	return storage.Both(sides[0], sides[1]), nil
}

// on is where home keeps a Journal, with "" for Telegram.
func on(home index.Home) []string {
	if home.Telegram != "" {
		return append(slices.Clone(home.Accounts), "")
	}
	return slices.Clone(home.Accounts)
}

// home is a Compartment's Journal at home (#424), its header read.
type home struct {
	home    index.Home
	store   storage.Store
	header  header
	named   sealedName
	problem error
}

// readHomes reads the header of each Compartment's Journal where the
// drive's Journal says it is, by Compartment ID.
func readHomes(ctx context.Context, sharing storage.Sharing, key keys.MasterKeys, local Local) map[string]home {
	read := map[string]home{}
	var mu sync.Mutex
	ids := slices.Sorted(maps.Keys(local.Homes))
	inParallel(len(ids), headersAtOnce, func(i int) {
		each := home{home: local.Homes[ids[i]]}
		var ok bool
		each.store, each.problem = homeStore(ctx, sharing, local.Accounts, each.home)
		if each.problem == nil {
			each.header, each.named, ok, each.problem = readHeader(ctx, each.store, key)
		}
		if each.problem == nil && !ok {
			each.problem = errors.New("its Journal has no header")
		}
		mu.Lock()
		read[ids[i]] = each
		mu.Unlock()
	})
	return read
}

// openHome opens a Compartment from its Journal at home (#424), or returns
// it Closed if it is secure.
func openHome(ctx context.Context, sharing storage.Sharing, key keys.MasterKeys, local Local, at home, byID map[string]storage.StoreInfo, oldJournal string) (*Compartment, *Closed, error) {
	if at.problem != nil {
		return nil, nil, at.problem
	}
	h, named := at.header, at.named
	contentStore, err := sharing.Open(ctx, h.Content)
	if err != nil {
		return nil, nil, err
	}
	on := Closed{ID: h.ID, header: h, contentInfo: byID[h.Content], journalInfo: storage.StoreInfo{Title: at.home.Name}, contentStore: contentStore,
		journalStore: at.store, pieces: local.Accounts.Stores(h.Pieces), oldJournal: oldJournal, journalOn: on(at.home), telegramJournal: at.home.Telegram}
	if h.Secure {
		return nil, &on, nil
	}
	if named.err != nil {
		return nil, nil, named.err
	}
	name := named.name
	if !named.found {
		name = byID[h.Content].Title // made before ADR-0015
	}
	opened, err := open(ctx, key, local, on, name)
	return opened, nil, err
}

// JournalOn are the accounts its Journal is on, with "" for Telegram, or
// nil if it isn't on the accounts.
func (compartment *Compartment) JournalOn() []string {
	compartment.journalMu.Lock()
	defer compartment.journalMu.Unlock()
	return slices.Clone(compartment.closed.journalOn)
}

// MoveJournal moves the Compartment's Journal, with its header and name, to
// to: two accounts, or one and "" for a new Telegram Store (#424). The
// Journal is copied and checked while nothing is written to it, point
// records its new home in the drive's Journal, and only then is the old one
// deleted. A failure leaves it where it was.
func (compartment *Compartment) MoveJournal(ctx context.Context, sharing storage.Sharing, accounts Accounts, to []string, point func(context.Context, index.Home) error) error {
	if !compartment.OnAccounts() {
		return errors.New("compartment: not on the Storage Accounts")
	}
	token := make([]byte, 4)
	rand.Read(token)
	home := index.Home{Name: compartment.closed.header.Pieces + "-" + hex.EncodeToString(token) + AccountsJournalSuffix}
	for _, id := range to {
		if id != "" {
			home.Accounts = append(home.Accounts, id)
		}
	}
	if slices.Contains(to, "") {
		if sharing == nil {
			return errors.New("compartment: no Telegram to keep a Journal on")
		}
		info, _, err := sharing.Create(ctx, home.Name)
		if err != nil {
			return err
		}
		home.Telegram = info.ID
	}
	store, err := homeStore(ctx, sharing, accounts, home)
	if err == nil {
		err = compartment.Drive.Journal.Move(ctx, watched{store, compartment.failed}, journal.Moving{
			Accounts: on(home),
			NewState: func() journal.State { return &state{index: index.New()} },
			Switch:   func(ctx context.Context) error { return point(ctx, home) },
		})
	}
	if err != nil {
		var left []error // what was copied, which nothing points to
		if store != nil {
			left = append(left, deleteAll(ctx, store))
		}
		if home.Telegram != "" {
			left = append(left, empty(ctx, sharing, home.Telegram))
		}
		if err := errors.Join(left...); err != nil {
			log.Printf("Compartment %s: deleting a Journal copy a move left: %v", compartment.ID, err)
		}
		return err
	}
	compartment.journalMu.Lock()
	old, oldTelegram := compartment.closed.journalStore, compartment.closed.telegramJournal
	compartment.journal = watched{store, compartment.failed}
	compartment.stores[1] = storage.StoreInfo{Title: home.Name}
	compartment.closed.journalStore, compartment.closed.journalInfo = store, storage.StoreInfo{Title: home.Name}
	compartment.closed.journalOn, compartment.closed.telegramJournal = on(home), home.Telegram
	compartment.journalMu.Unlock()
	where := home.Accounts
	if home.Telegram != "" {
		where = append(slices.Clone(where), "Telegram")
	}
	log.Printf("Compartment %s: its Journal moved to %s", compartment.ID, strings.Join(where, " and "))
	if err := deleteAll(ctx, old); err != nil {
		log.Printf("Compartment %s: deleting the Journal it moved from: %v", compartment.ID, err)
	}
	if oldTelegram != "" {
		if err := empty(ctx, sharing, oldTelegram); err != nil {
			log.Printf("Compartment %s: deleting the Journal it moved from: %v", compartment.ID, err)
		}
	}
	return nil
}

func putHeader(ctx context.Context, store storage.Store, key keys.MasterKeys, h header) error {
	plaintext, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return put(ctx, store, key.CompartmentHeaderKeys(), headerName, headerContext, plaintext)
}

// replaceHeader puts h as the Store's header, then deletes the ones before.
func replaceHeader(ctx context.Context, store storage.Store, key keys.MasterKeys, h header) error {
	objects, err := store.List(ctx)
	if err != nil {
		return err
	}
	var old []string
	for _, object := range objects {
		if object.Name == headerName {
			old = append(old, object.Ref)
		}
	}
	if err := putHeader(ctx, store, key, h); err != nil {
		return err
	}
	return store.Delete(ctx, replaced(old, headerName)...)
}

// deleteAll deletes every object in a Store.
func deleteAll(ctx context.Context, store storage.Store) error {
	objects, err := store.List(ctx)
	if err != nil {
		return err
	}
	refs := make([]string, 0, len(objects))
	for _, object := range objects {
		refs = append(refs, object.Ref)
	}
	if len(refs) == 0 {
		return nil
	}
	return store.Delete(ctx, refs...)
}
