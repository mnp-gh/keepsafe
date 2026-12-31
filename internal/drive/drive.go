// Package drive opens the drive for one Unlocked period: it finds the two
// Stores, rebuilds the Index from the Journal and cleans up the Content
// Store (ADR-0001, ADR-0007).
package drive

import (
	"context"
	"keepsafe/internal/progress"
	"keepsafe/internal/seal"
	"slices"
	"sync"
	"time"

	"keepsafe/internal/content"
	"keepsafe/internal/index"
	"keepsafe/internal/journal"
	"keepsafe/internal/keys"
	"keepsafe/internal/storage"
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
	// Damaged lists the Versions with a Chunk missing from the Storage Backend.
	Damaged []content.Version
	// Recorded, if set before the drive is used, is called after each
	// alteration reaches the Journal.
	Recorded func()
}

// Open needs nothing but the Master Key and a connected Storage Backend, so
// it works the same on an empty disk. On a new Storage Account it creates the
// Stores. staged are the Versions waiting in Staging: Cleanup keeps the
// Chunks they have already uploaded, though no Journal Record refers to them
// yet.
func Open(ctx context.Context, backend storage.Backend, key keys.MasterKeys, staged []content.Version) (*Drive, error) {
	return OpenWithAccounts(ctx, backend, nil, key, staged)
}

// OpenWithAccounts is Open for a drive whose Chunks may also be on Storage
// Accounts (#359): accounts are their Content Stores, by account ID.
func OpenWithAccounts(ctx context.Context, backend storage.Backend, accounts map[string]storage.Store, key keys.MasterKeys, staged []content.Version) (*Drive, error) {
	contentStore, err := backend.Store(ctx, key.ContentStoreName())
	if err != nil {
		return nil, err
	}
	journalStore, err := backend.Store(ctx, key.JournalStoreName())
	if err != nil {
		return nil, err
	}
	built := index.New()
	return OpenStores(ctx, content.Stores{Store: contentStore, Accounts: accounts}, journalStore, key.JournalKeys(), built, built, staged)
}

// OpenStores opens a drive from its two Stores, as a Compartment does
// (ADR-0010). state is what replaying the Journal rebuilds: built itself,
// or a State that keeps built in step along with more of its own.
func OpenStores(ctx context.Context, contentStores content.Stores, journalStore storage.Store, journalKey seal.Keys, built *index.Index, state journal.State, staged []content.Version) (*Drive, error) {
	drive := &Drive{Index: built, Content: contentStores}
	var err error
	if drive.Journal, err = journal.Open(ctx, journalStore, journalKey, state); err != nil {
		return nil, err
	}
	progress.Step(ctx, "files", 0, 0)
	if drive.Damaged, err = content.Cleanup(ctx, drive.Content, append(drive.Index.Versions(), uploaded(staged)...), time.Now()); err != nil {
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
