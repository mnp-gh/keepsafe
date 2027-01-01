package vault

import (
	"context"
	"fmt"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/drive"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

// Archived is what the Mirror keeps on the archive account (#546): how
// many files have a copy there, and every byte it keeps, Journals too.
type Archived struct {
	Files int
	Bytes int64
}

func (vault *Vault) keepArchiveMirror(ctx context.Context, open *accounts.Open, backend storage.Backend, key keys.MasterKeys, opened *drive.Drive, journalStore storage.Store, wake <-chan struct{}) {
	for ctx.Err() == nil {
		switch {
		case opened.Index.MirrorToArchive():
			archived, behind, err := mirrorToArchive(ctx, open, backend, key, opened, journalStore)
			vault.setMirrored(ctx, behind, err)
			vault.setArchived(ctx, archived)
		case vault.newMirror == nil:
			vault.setMirror(ctx, "off")
			vault.setArchived(ctx, nil)
		default:
			vault.setArchived(ctx, nil)
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-time.After(mirrorInterval):
		}
	}
}

func mirrorToArchive(ctx context.Context, open *accounts.Open, backend storage.Backend, key keys.MasterKeys, opened *drive.Drive, journalStore storage.Store) (*Archived, int, error) {
	id, ok := open.Archive()
	if !ok {
		return nil, 0, fmt.Errorf("no archive account is chosen")
	}
	toContent, toJournal, err := archiveStores(ctx, open, backend, key, id)
	if err != nil {
		return nil, 0, err
	}
	behind, err := reconcile(ctx, toContent, toJournal, opened, journalStore)
	if err != nil {
		return nil, behind, err
	}
	archived := &Archived{Files: opened.Index.MirroredFiles()}
	for _, store := range []storage.Store{toContent, toJournal} {
		listed, err := store.List(ctx)
		if err != nil {
			return nil, behind, err
		}
		for _, object := range listed {
			archived.Bytes += object.Size
		}
	}
	return archived, behind, nil
}

func archiveStores(ctx context.Context, open *accounts.Open, backend storage.Backend, key keys.MasterKeys, id string) (storage.Store, storage.Store, error) {
	if id == placement.Overflow {
		toContent, err := backend.Store(ctx, key.MirrorContentStoreName())
		if err != nil {
			return nil, nil, err
		}
		toJournal, err := backend.Store(ctx, key.MirrorJournalStoreName())
		return toContent, toJournal, err
	}
	toContent, toJournal := open.Stores(key.MirrorContentStoreName()).Store(id), open.Stores(key.MirrorJournalStoreName()).Store(id)
	if toContent == nil || toJournal == nil {
		return nil, nil, fmt.Errorf("the archive account %s isn't started", id)
	}
	return toContent, toJournal, nil
}

func (vault *Vault) setArchived(ctx context.Context, archived *Archived) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		vault.current().archived = archived
	}
}
