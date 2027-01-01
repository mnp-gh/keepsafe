package vault

import (
	"context"
	"log"
	"time"

	"obsignet/internal/files"
	"obsignet/internal/journal"
)

const openedInterval = 24 * time.Hour

func (vault *Vault) recordOpenedDaily(ctx context.Context, withStaging *files.Files) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(openedInterval):
		}
		if err := withStaging.RecordOpened(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Saving the files opened today: %v", err)
		}
	}
}

// Opened notes that the Owner was shown drive file entry, read in the
// background (#548), as a download of it would. In a Compartment it does
// nothing.
func (vault *Vault) Opened(request Request, entry string) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if !session.compartment && session.by == "" {
			session.files.Opened(journal.EntryID(entry))
		}
		return nil, nil
	})
}

func (vault *Vault) recordOpened() {
	u := vault.unlocked
	if u == nil || u.files == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), snapshotSettle)
	defer cancel()
	if err := u.files.RecordOpened(ctx); err != nil {
		log.Printf("Lock: the files opened since the last save are lost: %v", err)
	}
}
