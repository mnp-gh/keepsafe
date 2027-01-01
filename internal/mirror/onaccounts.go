package mirror

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"obsignet/internal/accounts"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

// RestoreOnAccounts restores the drive from the Mirror on the account from
// (#546): each Chunk goes whole, as One copy, on the highest account in the
// drive's order with room, Telegram included, and the Journal to the
// Journal Accounts other than from, through the Storage Backend's Journal
// Store. It returns how many Versions are damaged, as Restore does, and
// how many Compartments the drive's Journal lists as Mirrored.
func RestoreOnAccounts(ctx context.Context, key keys.MasterKeys, fromContent, fromJournal storage.Store, backend storage.Backend, open *accounts.Open, from string) (damaged, compartments int, err error) {
	toJournal, err := backend.Store(ctx, key.JournalStoreName())
	if err != nil {
		return 0, 0, err
	}
	overflow, err := backend.Store(ctx, key.ContentStoreName())
	if err != nil {
		return 0, 0, err
	}
	journals := open.JournalStores(key.JournalStoreName())
	delete(journals, from)
	for account, store := range journals {
		if listed, err := store.List(ctx); err != nil || len(listed) > 0 {
			return 0, 0, errors.Join(fmt.Errorf("mirror: the Journal Account %s already holds a Journal", account), err)
		}
	}
	to := func(state *index.Index) (Target, error) {
		compartments = len(state.MirroredCompartments())
		open.SetRemoved(state.Removed())
		open.SetLimits(state.Limits())
		open.SetDrained(state.Drained())
		open.SetArchive(state.Archive())
		open.SetOrder(state.Order())
		stores := open.Stores(key.ContentStoreName())
		return OneCopy(open.Rooms(), func(account string) storage.Store {
			if account == placement.Overflow {
				return overflow
			}
			return stores.Store(account)
		}), nil
	}
	if damaged, err = Restore(ctx, key, fromContent, fromJournal, to, toJournal); err != nil {
		return damaged, compartments, err
	}
	if len(journals) != 2 {
		return damaged, compartments, nil
	}
	ids := slices.Sorted(maps.Keys(journals))
	moving := journal.Moving{Accounts: ids, NewState: func() journal.State { return index.New() }}
	if err := journal.MoveTo(ctx, toJournal, storage.Both(journals[ids[0]], journals[ids[1]]), key.JournalKeys(), moving); err != nil {
		return damaged, compartments, fmt.Errorf("mirror: moving the restored Journal to the Journal Accounts: %w", err)
	}
	return damaged, compartments, nil
}
