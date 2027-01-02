package mirror

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/compartment"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

// Onto is where a restore puts the drive and its Mirrored Compartments
// (#546): each Chunk whole, as One copy, on the highest account in the
// drive's order with room, and the Journals on the Journal Accounts.
type Onto struct {
	// Backend is the Storage Backend, Telegram, or nil without one. The
	// drive's Journal goes through its Journal Store to the Journal
	// Accounts, and Compartments' Content Stores are made there.
	Backend storage.Backend
	// Accounts are the Storage Accounts, started.
	Accounts *accounts.Open
	// From is the account the Mirror is on, never a Journal Account for
	// what is restored.
	From string
	// Bucket says the Mirror is the bucket, where the drive's two Stores
	// have the drive's own names (ADR-0011).
	Bucket bool
	// Stores are the Mirror's two Stores called contentName and
	// journalName.
	Stores func(ctx context.Context, contentName, journalName string) (storage.Store, storage.Store, error)
	// NeedsC asks for Master Key C, the first time a secure Compartment is
	// found, and returns key with it.
	NeedsC func(key keys.MasterKeys) (keys.MasterKeys, error)
}

// Restored is what a restore brought back: how many Versions are damaged,
// as Restore counts them, and how many Compartments came back with the
// drive.
type Restored struct {
	Damaged, Compartments int
}

type restoring struct {
	Onto
	key      keys.MasterKeys
	overflow storage.Store
	sharing  storage.Sharing
	restored Restored
}

// Restore restores the drive from the Mirror onto the accounts. A Storage
// Backend Journal Store holding only the record that the Journal moved to
// the Journal Accounts is emptied first.
func (onto Onto) Restore(ctx context.Context, key keys.MasterKeys) (Restored, error) {
	r := &restoring{Onto: onto, key: key}
	journals, err := onto.journals(ctx, key)
	if err != nil {
		return Restored{}, err
	}
	for account, store := range journals {
		if listed, err := store.List(ctx); err != nil || len(listed) > 0 {
			return Restored{}, errors.Join(fmt.Errorf("mirror: the Journal Account %s already holds a Journal", account), err)
		}
	}
	toJournal, err := r.journalStore(ctx, journals)
	if err != nil {
		return Restored{}, err
	}
	contentName, journalName := key.MirrorContentStoreName(), key.MirrorJournalStoreName()
	if onto.Bucket {
		contentName, journalName = key.ContentStoreName(), key.JournalStoreName()
	}
	fromContent, fromJournal, err := onto.Stores(ctx, contentName, journalName)
	if err != nil {
		return Restored{}, err
	}
	if r.restored.Damaged, err = Restore(ctx, key.JournalKeys(), DriveState, fromContent, fromJournal, r.drive(ctx), toJournal); err != nil || onto.Backend == nil || len(journals) < 2 {
		return r.restored, err
	}
	ids := slices.Sorted(maps.Keys(journals))
	moving := journal.Moving{Accounts: ids, NewState: func() journal.State { return index.New() }}
	if err := journal.MoveTo(ctx, toJournal, storage.CopiesOn(journals), key.JournalKeys(), moving); err != nil {
		return r.restored, fmt.Errorf("mirror: moving the restored Journal to the Journal Accounts: %w", err)
	}
	return r.restored, nil
}

func (onto Onto) journals(ctx context.Context, key keys.MasterKeys) (map[string]storage.NamedStore, error) {
	choice, chosen, err := onto.Accounts.JournalChoice()
	if err != nil {
		return nil, err
	}
	journals := onto.Accounts.DriveJournalStores(key.JournalStoreName())
	delete(journals, onto.From)
	if !chosen {
		return journals, nil
	}
	if slices.Contains(choice.Accounts, placement.Overflow) && onto.Backend != nil {
		store, err := onto.Backend.Store(ctx, key.JournalCopyStoreName())
		if err != nil {
			return nil, err
		}
		journals[placement.Overflow] = storage.ByName(store)
	}
	if len(journals) < len(choice.Accounts) {
		return nil, fmt.Errorf("mirror: the drive's Journal is kept on %d accounts, and only %d of them have started", len(choice.Accounts), len(journals))
	}
	return journals, nil
}

func (r *restoring) journalStore(ctx context.Context, journals map[string]storage.NamedStore) (storage.Store, error) {
	if r.Backend == nil {
		if len(journals) < 2 {
			return nil, errors.New("mirror: without a Storage Backend, a restore needs both Journal Accounts started")
		}
		return storage.CopiesOn(journals), nil
	}
	r.sharing, _ = r.Backend.(storage.Sharing)
	var err error
	if r.overflow, err = r.Backend.Store(ctx, r.key.ContentStoreName()); err != nil {
		return nil, err
	}
	toJournal, err := r.Backend.Store(ctx, r.key.JournalStoreName())
	if err != nil {
		return nil, err
	}
	return toJournal, emptyIfMoved(ctx, toJournal, r.key)
}

func emptyIfMoved(ctx context.Context, store storage.Store, key keys.MasterKeys) error {
	listed, err := store.List(ctx)
	if err != nil || journal.Newest(listed) == 0 {
		return err
	}
	if to, err := journal.MovedTo(ctx, store, key.JournalKeys()); err != nil || to == nil {
		return err
	}
	refs := make([]string, 0, len(listed))
	for _, object := range listed {
		refs = append(refs, object.Ref)
	}
	return store.Delete(ctx, refs...)
}

func (r *restoring) drive(ctx context.Context) func(*index.Index) (Target, error) {
	return func(state *index.Index) (Target, error) {
		open := r.Accounts
		open.SetRemoved(state.Removed())
		open.SetLimits(state.Limits())
		open.SetDrained(state.Drained())
		open.SetArchive(state.Archive())
		open.SetOrder(state.Order())
		var forget []journal.Change
		for _, id := range slices.Sorted(maps.Keys(state.MirroredCompartments())) {
			if err := r.compartment(ctx, id); err != nil {
				return nil, fmt.Errorf("mirror: Compartment %s: %w", id, err)
			}
			forget = append(forget, journal.Change{Kind: journal.CompartmentJournal, Compartment: id})
		}
		if len(forget) > 0 {
			if err := state.Apply(journal.Record{Time: time.Now(), Changes: forget}); err != nil {
				return nil, err
			}
		}
		stores := open.Stores(r.key.ContentStoreName())
		at := func(account string) storage.Store {
			if account == placement.Overflow {
				return r.overflow
			}
			return stores.Store(account)
		}
		target := OneCopy(r.rooms(nil), at)
		if kept := at(r.From); !r.Bucket && kept != nil {
			target = KeptOn(target, r.From, kept)
		}
		return target, nil
	}
}

func (r *restoring) compartment(ctx context.Context, id string) error {
	if r.sharing == nil {
		return errors.New("restoring a Compartment needs the Storage Backend")
	}
	contentName, journalName := r.key.CompartmentMirrorStoreNames(id)
	fromContent, fromJournal, err := r.Stores(ctx, contentName, journalName)
	if err != nil {
		return err
	}
	secure, err := compartment.MirroredSecure(ctx, fromJournal, r.key)
	if err != nil {
		return err
	}
	if secure && !r.key.Three() {
		if r.key, err = r.NeedsC(r.key); err != nil {
			return err
		}
	}
	remade, err := compartment.Remake(ctx, r.sharing, r.key, r.Accounts, id, fromJournal)
	if err != nil {
		return err
	}
	to := func(state *index.Index) (Target, error) {
		rooms := []placement.Account{{ID: placement.Overflow, Room: placement.Unlimited}}
		if remade.Pieces != nil {
			rooms = r.rooms(state.Chosen())
		}
		return OneCopy(rooms, func(account string) storage.Store {
			if account == placement.Overflow {
				return remade.Content
			}
			return remade.Pieces.Store(account)
		}), nil
	}
	damaged, err := Restore(ctx, r.key.CompartmentJournalKeys(id), compartment.NewState, fromContent, fromJournal, to, remade.Journal)
	r.restored.Damaged += damaged
	if err == nil {
		r.restored.Compartments++
	}
	return err
}

func (r *restoring) rooms(chosen []string) []placement.Account {
	rooms := slices.DeleteFunc(r.Accounts.Rooms(), func(room placement.Account) bool {
		return room.ID == placement.Overflow && r.overflow == nil
	})
	survived := slices.DeleteFunc(slices.Clone(rooms), func(room placement.Account) bool { return !slices.Contains(chosen, room.ID) })
	if len(survived) > 0 {
		return survived
	}
	return rooms
}
