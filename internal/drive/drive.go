// Package drive opens the drive for one Unlocked period: it finds the two
// channels, rebuilds the Index from the Journal and cleans up the Content
// Channel (ADR-0001, ADR-0007).
package drive

import (
	"context"
	"sync"
	"time"

	"github.com/mnp-gh/keepsafe/internal/content"
	"github.com/mnp-gh/keepsafe/internal/index"
	"github.com/mnp-gh/keepsafe/internal/journal"
	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/storage"
)

// Drive is an opened drive. Make every Change through Record or the methods
// beside it, which check it against the Index first; Journal keeps Index in
// step.
type Drive struct {
	mu sync.Mutex // one alteration at a time, so a check still holds when its Changes are recorded

	Index   *index.Index
	Journal *journal.Journal
	Content storage.Channel
	// Damaged lists the Versions with a Chunk missing from Telegram.
	Damaged []content.Version
}

// Open needs nothing but the Master Key and a connected Storage Backend, so
// it works the same on an empty disk. On a new Storage Account it creates the
// channels.
func Open(ctx context.Context, backend storage.Backend, key keys.MasterKey) (*Drive, error) {
	contentChannel, err := backend.Channel(ctx, key.ContentChannelTitle())
	if err != nil {
		return nil, err
	}
	journalChannel, err := backend.Channel(ctx, key.JournalChannelTitle())
	if err != nil {
		return nil, err
	}

	drive := &Drive{Index: index.New(), Content: contentChannel}
	if drive.Journal, err = journal.Open(ctx, journalChannel, key.JournalKey(), drive.Index); err != nil {
		return nil, err
	}
	if drive.Damaged, err = content.Cleanup(ctx, contentChannel, drive.Index.Versions(), time.Now()); err != nil {
		return nil, err
	}
	return drive, nil
}
