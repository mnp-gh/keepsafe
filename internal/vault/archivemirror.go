package vault

import (
	"context"
	"fmt"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/content"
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
			archived, behind, err := vault.mirrorToArchive(ctx, open, backend, key, opened, journalStore)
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

func (vault *Vault) mirrorToArchive(ctx context.Context, open *accounts.Open, backend storage.Backend, key keys.MasterKeys, opened *drive.Drive, journalStore storage.Store) (*Archived, int, error) {
	id, ok := open.Archive()
	if !ok {
		return nil, 0, fmt.Errorf("no archive account is chosen")
	}
	target := func(ctx context.Context, contentName, journalName string) (storage.Store, storage.Store, error) {
		return archiveStores(ctx, open, backend, id, contentName, journalName)
	}
	onArchive := func(chunk content.Chunk) bool {
		return chunk.Placed() && len(chunk.Places) == 1 && chunk.Places[0].Account == id
	}
	archived, behind, err := vault.mirrorAll(ctx, key, [2]string{key.MirrorContentStoreName(), key.MirrorJournalStoreName()}, target, opened, journalStore, onArchive)
	if err != nil {
		return nil, behind, err
	}
	return &archived, behind, nil
}

func archiveStores(ctx context.Context, open *accounts.Open, backend storage.Backend, id, contentName, journalName string) (storage.Store, storage.Store, error) {
	if id == placement.Overflow {
		return bucketStores(ctx, backend, contentName, journalName)
	}
	toContent, toJournal := open.Stores(contentName).Store(id), open.Stores(journalName).Store(id)
	if toContent == nil || toJournal == nil {
		return nil, nil, fmt.Errorf("the archive account %s isn't started", id)
	}
	return toContent, toJournal, nil
}

func (vault *Vault) setArchived(ctx context.Context, archived *Archived) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		vault.current().mirrored = archived
	}
}
