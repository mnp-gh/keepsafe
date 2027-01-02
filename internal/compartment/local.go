package compartment

import (
	"context"

	"obsignet/internal/index"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
)

// Local is what Compartments keep on the Gateway's own disk.
type Local struct {
	// Dir holds a directory per Compartment, named by its ID, with a note
	// of its Stores that lets a later Unlock clean up after a Shred done
	// while Locked. Staging may live inside it too.
	Dir string
	// Staging opens a Compartment's Staging. It is closed with the
	// Unlocked period.
	Staging func(id string) (*staging.Staging, error)
	// Cache, if set, makes a Content Store, with its ID, read through the
	// read cache.
	Cache func(store storage.Store, id string) storage.Store
	// Accounts, if set, are the Owner's Storage Accounts (#361): new
	// Compartments are made there, and Telegram ones moved there.
	Accounts Accounts
	// Homes are where Compartments' Journals moved for their chosen
	// accounts, as the drive's Journal says (#424): Find opens those there.
	Homes map[string]index.Home
	// NewJournalOn, if set, are the two accounts for a new Compartment's
	// Journal, "" for Telegram, and SetHome then records it in the drive's
	// Journal (#554); none leaves it to the Journal Accounts.
	NewJournalOn func() []string
	SetHome      func(ctx context.Context, id string, home index.Home) error
	// JournalDir, if set, is where a Compartment's Journal stages its
	// records before they go up (ADR-0018), and then its journal.Journal.Run
	// must run. Without it, records go straight to the Journal Store.
	JournalDir func(id string) string
}

func (local Local) newJournalOn() []string {
	if local.NewJournalOn == nil {
		return nil
	}
	return local.NewJournalOn()
}

func (local Local) journalDir(id string) string {
	if local.JournalDir == nil {
		return ""
	}
	return local.JournalDir(id)
}
