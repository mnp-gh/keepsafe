package vault

import (
	"context"
	"log"
	"time"

	"obsignet/internal/files"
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
