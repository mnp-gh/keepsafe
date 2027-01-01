// Package drive opens the drive for one Unlocked period: it finds the two
// Stores, rebuilds the Index from the Journal and cleans up the Content
// Store (ADR-0001, ADR-0007).
package drive

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"obsignet/internal/seal"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

// Drive is an opened drive. Make every Change through Record or the methods
// beside it, which check it against the Index first; Journal keeps Index in
// step.
type Drive struct {
	mu sync.Mutex // one alteration at a time, so a check still holds when its Changes are recorded

	Index   *index.Index
	Journal *journal.Journal
	// Content is where the drive's Chunks are: its own Content Store, and
	// Storage Accounts once there are any (#356).
	Content content.Stores
	// Recorded, if set before the drive is used, is called after each
	// alteration reaches the Journal.
	Recorded func()

	staged    []content.Version // uploaded Chunks of Versions still Staged at open, which Check keeps
	checkedMu sync.Mutex
	damaged   []content.Version
	checked   chan struct{} // closed once Check has run
}

// Check lists the drive's Stores, marks the Versions with a Chunk missing
// as Damaged, and deletes orphaned Chunks (content.Cleanup). It runs once,
// after open, in the background of an Unlock, so Unlock doesn't wait on
// listing every account (#455).
func (drive *Drive) Check(ctx context.Context) error {
	damaged, err := content.Cleanup(ctx, drive.Content, append(drive.Index.Versions(), drive.staged...), time.Now())
	drive.checkedMu.Lock()
	defer drive.checkedMu.Unlock()
	if err == nil {
		drive.damaged = damaged
	}
	select {
	case <-drive.checked:
	default:
		close(drive.checked)
	}
	return err
}

// Damaged are the Versions with a Chunk missing, as Check found: none
// until it has run.
func (drive *Drive) Damaged() []content.Version {
	drive.checkedMu.Lock()
	defer drive.checkedMu.Unlock()
	return slices.Clone(drive.damaged)
}

// Checked is closed once Check has run.
func (drive *Drive) Checked() <-chan struct{} { return drive.checked }

// Open needs nothing but the Master Key and a connected Storage Backend, so
// it works the same on an empty disk. On a new Storage Account it creates the
// Stores. staged are the Versions waiting in Staging: Cleanup keeps the
// Chunks they have already uploaded, though no Journal Record refers to them
// yet.
func Open(ctx context.Context, backend storage.Backend, key keys.MasterKeys, staged []content.Version) (*Drive, error) {
	journalStore, err := backend.Store(ctx, key.JournalStoreName())
	if err != nil {
		return nil, err
	}
	return OpenWithAccounts(ctx, backend, nil, journalStore, key, staged)
}

// OpenWithAccounts is Open for a drive whose Chunks may also be on Storage
// Accounts (#359): accounts are their Content Stores, by account ID.
// journalStore is the Journal's home, as JournalHome gives it.
func OpenWithAccounts(ctx context.Context, backend storage.Backend, accounts content.AccountStores, journalStore storage.Store, key keys.MasterKeys, staged []content.Version) (*Drive, error) {
	contentStore, err := backend.Store(ctx, key.ContentStoreName())
	if err != nil {
		return nil, err
	}
	built := index.New()
	return OpenStores(ctx, content.Stores{Store: contentStore, Accounts: accounts}, journalStore, key.JournalKeys(), built, built, staged)
}

// JournalHome is where the drive's Journal is kept (#360): the Storage
// Backend's Journal Store until it has moved to the two Journal Accounts.
// journalAccounts are their Stores for it, by account ID, when both have
// started. While the Journal is still on the Storage Backend and both answer,
// it moves it there, which takes longer than a rebuild. A move that fails
// leaves it where it was, to try again at the next Unlock. on is the
// Journal Accounts it is on, or nil while it is on the Storage Backend.
func JournalHome(ctx context.Context, backend storage.Backend, key keys.MasterKeys, journalAccounts map[string]storage.Store) (home storage.Store, on []string, err error) {
	original, err := backend.Store(ctx, key.JournalStoreName())
	if err != nil {
		return nil, nil, err
	}
	to, err := journal.MovedTo(ctx, original, key.JournalKeys())
	if err != nil {
		return nil, nil, err
	}
	if to != nil {
		if len(to) != 2 || journalAccounts[to[0]] == nil || journalAccounts[to[1]] == nil {
			return nil, nil, fmt.Errorf("the Journal is on the Journal Accounts %s, which haven't both started", strings.Join(to, " and "))
		}
		both := storage.Both(journalAccounts[to[0]], journalAccounts[to[1]])
		if err := both.Even(ctx); err != nil {
			log.Printf("Journal: %v", err)
		}
		return both, to, nil
	}
	if len(journalAccounts) != 2 {
		return original, nil, nil
	}
	ids := slices.Sorted(maps.Keys(journalAccounts))
	both := storage.Both(journalAccounts[ids[0]], journalAccounts[ids[1]])
	if err := both.Reachable(ctx); err != nil {
		log.Printf("Journal: not moved to the Journal Accounts yet: %v", err)
		return original, nil, nil
	}
	if err := journal.MoveTo(ctx, original, both, key.JournalKeys(), journal.Moving{Accounts: ids, NewState: func() journal.State { return index.New() }}); err != nil {
		log.Printf("Journal: not moved to the Journal Accounts yet: %v", err)
		return original, nil, nil
	}
	log.Printf("Journal: moved to the Journal Accounts %s", strings.Join(ids, " and "))
	return both, ids, nil
}

// OpenStores opens a drive from its two Stores, as a Compartment does
// (ADR-0010). state is what replaying the Journal rebuilds: built itself,
// or a State that keeps built in step along with more of its own.
func OpenStores(ctx context.Context, contentStores content.Stores, journalStore storage.Store, journalKey seal.Keys, built *index.Index, state journal.State, staged []content.Version) (*Drive, error) {
	drive := &Drive{Index: built, Content: contentStores, staged: uploaded(staged), checked: make(chan struct{})}
	var err error
	if drive.Journal, err = journal.Open(ctx, journalStore, journalKey, state); err != nil {
		return nil, err
	}
	return drive, nil
}

// uploaded is the part of each Staged Version already in the Content Store.
func uploaded(staged []content.Version) []content.Version {
	var versions []content.Version
	for _, version := range staged {
		version.Chunks = slices.DeleteFunc(slices.Clone(version.Chunks), func(chunk content.Chunk) bool { return !chunk.Stored() })
		versions = append(versions, version)
	}
	return versions
}
