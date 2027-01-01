package vault

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/mirror"
	"obsignet/internal/storage"
)

func (vault *Vault) keepMirror(ctx context.Context, backend storage.Backend, key keys.MasterKeys, opened *drive.Drive, journal storage.Store, wake <-chan struct{}) {
	for ctx.Err() == nil {
		if opened.Index.MirrorToArchive() {
			select {
			case <-ctx.Done():
			case <-wake:
			case <-time.After(mirrorInterval):
			}
			continue
		}
		vault.setMirror(ctx, "connecting")
		connected, stop := context.WithCancel(ctx)
		err := backend.Run(connected, func(string, string) {
			go func() {
				for !opened.Index.MirrorToArchive() {
					target := func(ctx context.Context, contentName, journalName string) (storage.Store, storage.Store, error) {
						return bucketStores(ctx, backend, contentName, journalName)
					}
					_, behind, err := vault.mirrorAll(connected, key, [2]string{key.ContentStoreName(), key.JournalStoreName()}, target, opened, journal, nil)
					vault.setMirrored(connected, behind, err)
					select {
					case <-connected.Done():
						return
					case <-wake:
					case <-time.After(mirrorInterval):
					}
				}
				stop()
			}()
		})
		stop()
		if err != nil && ctx.Err() == nil && !opened.Index.MirrorToArchive() {
			log.Printf("Mirror: %v", err)
			vault.setMirror(ctx, "error: "+err.Error())
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-time.After(mirrorInterval):
		}
	}
}

func (vault *Vault) setMirrored(ctx context.Context, behind int, err error) {
	switch {
	case err != nil && behind == 0:
		log.Printf("Mirror: %v", err)
		vault.setMirror(ctx, "error: "+err.Error())
	case err != nil:
		log.Printf("Mirror: %v", err)
		vault.setMirror(ctx, fmt.Sprintf("%d behind, error: %v", behind, err))
	case behind > 0:
		vault.setMirror(ctx, fmt.Sprintf("%d behind", behind))
	default:
		vault.setMirror(ctx, "up to date")
	}
}

func bucketStores(ctx context.Context, backend storage.Backend, contentName, journalName string) (storage.Store, storage.Store, error) {
	toContent, err := backend.Store(ctx, contentName)
	if err != nil {
		return nil, nil, err
	}
	toJournal, err := backend.Store(ctx, journalName)
	return toContent, toJournal, err
}

func mirroring(versions []content.Version, leave func(content.Chunk) bool) []content.Version {
	if leave == nil {
		return versions
	}
	kept := make([]content.Version, 0, len(versions))
	for _, version := range versions {
		version.Chunks = slices.DeleteFunc(slices.Clone(version.Chunks), leave)
		if version.Thumbnail != nil && leave(*version.Thumbnail) {
			version.Thumbnail = nil
		}
		kept = append(kept, version)
	}
	return kept
}

func reconcile(ctx context.Context, toContent, toJournal storage.Store, from content.Stores, versions []content.Version, journalStore storage.Store) (int, error) {
	listed, err := journalStore.List(ctx)
	if err != nil {
		return 0, err
	}
	mirroredJournal, err := toJournal.List(ctx)
	if err != nil {
		return 0, err
	}
	if err := mirrorFollows(ctx, journalStore, toJournal, listed, mirroredJournal); err != nil {
		return 0, err
	}
	behind, err := mirror.Reconcile(ctx, from, toContent, mirror.Chunks(from, versions))
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return behind, err
	}
	journalBehind, journalErr := mirror.Reconcile(ctx, journalStore, toJournal, mirror.All(listed))
	return behind + journalBehind, errors.Join(err, journalErr)
}

func mirrorFollows(ctx context.Context, journalStore, toJournal storage.Store, listed, mirroredJournal []storage.Object) error {
	if _, ok := journal.Last(mirroredJournal); !ok {
		return nil
	}
	if journal.Newest(mirroredJournal) > journal.Newest(listed) {
		return ErrMirrorAhead
	}
	ours := map[string]storage.Object{}
	for _, object := range listed {
		ours[object.Name] = object
	}
	var shared []storage.Object
	for _, object := range mirroredJournal {
		if _, ok := ours[object.Name]; ok {
			shared = append(shared, object)
		}
	}
	theirs, ok := journal.Last(shared)
	if !ok || ours[theirs.Name].Size != theirs.Size {
		return ErrMirrorDiverged
	}
	mine, err := journalStore.Get(ctx, ours[theirs.Name].Ref, 0, theirs.Size)
	if err != nil {
		return err
	}
	mirrored, err := toJournal.Get(ctx, theirs.Ref, 0, theirs.Size)
	if err != nil {
		return err
	}
	if sha256.Sum256(mine) != sha256.Sum256(mirrored) {
		return ErrMirrorDiverged
	}
	return nil
}

func (vault *Vault) setMirror(ctx context.Context, state string) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		vault.current().mirror = state
	}
}
