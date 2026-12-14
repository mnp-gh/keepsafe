// Package drive opens the drive for one Unlocked period: it finds the two
// Stores, rebuilds the Index from the Journal and cleans up the Content
// Store (ADR-0001, ADR-0007).
package drive

import (
	"context"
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
	Content storage.Store
	// Damaged lists the Versions with a Chunk missing from the Storage Backend.
	Damaged []content.Version
}

// Open needs nothing but the Master Key and a connected Storage Backend, so
// it works the same on an empty disk. On a new Storage Account it creates the
// Stores.
func Open(ctx context.Context, backend storage.Backend, key keys.MasterKey) (*Drive, error) {
	contentStore, err := backend.Store(ctx, key.ContentStoreName())
	if err != nil {
		return nil, err
	}
	journalStore, err := backend.Store(ctx, key.JournalStoreName())
	if err != nil {
		return nil, err
	}

	drive := &Drive{Index: index.New(), Content: contentStore}
	if drive.Journal, err = journal.Open(ctx, journalStore, key.JournalKey(), drive.Index); err != nil {
		return nil, err
	}
	if drive.Damaged, err = content.Cleanup(ctx, contentStore, drive.Index.Versions(), time.Now()); err != nil {
		return nil, err
	}
	return drive, nil
}
