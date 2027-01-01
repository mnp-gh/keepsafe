package compartment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"slices"
	"strings"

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
	for _, name := range names {
		pieces, ok := strings.CutSuffix(name, AccountsJournalSuffix)
		both := onJournalAccounts(local.Accounts, name)
		if !ok || both == nil {
			continue
		}
		h, named, ok, err := readHeader(ctx, both, key)
		switch {
		case err != nil:
			log.Printf("Compartment %q: %v", name, err)
		case ok && h.Pieces == pieces:
			found[h.ID] = copied{h, named, storage.StoreInfo{Title: name}, both}
		}
	}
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
