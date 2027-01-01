package vault

import (
	"context"
	"errors"
	"maps"
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/files"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/mirror"
	"obsignet/internal/storage"
)

type mirrorTarget func(ctx context.Context, contentName, journalName string) (storage.Store, storage.Store, error)

func (vault *Vault) mirrorAll(ctx context.Context, key keys.MasterKeys, names [2]string, target mirrorTarget, opened *drive.Drive, journalStore storage.Store, leave func(content.Chunk) bool) (Archived, int, error) {
	toContent, toJournal, err := target(ctx, names[0], names[1])
	if err != nil {
		return Archived{}, 0, err
	}
	behind, err := reconcile(ctx, toContent, toJournal, opened.Content, mirroring(opened.Index.MirroredVersions(), leave), journalStore)
	if err != nil {
		return Archived{}, behind, err
	}
	archived, err := kept(ctx, opened.Index.MirroredFiles(false), toContent, toJournal)
	if err != nil {
		return Archived{}, behind, err
	}
	spaces, spacesBehind, err := vault.mirrorCompartments(ctx, key, target, opened)
	archived.Files, archived.Bytes = archived.Files+spaces.Files, archived.Bytes+spaces.Bytes
	return archived, behind + spacesBehind, err
}

func (vault *Vault) mirrorCompartments(ctx context.Context, key keys.MasterKeys, target mirrorTarget, opened *drive.Drive) (Archived, int, error) {
	marked := opened.Index.MirroredCompartments()
	vault.mu.Lock()
	spaces, shredded := slices.Clone(vault.current().compartments), slices.Collect(maps.Keys(vault.current().mirrorShredded))
	vault.mu.Unlock()
	var archived Archived
	var behind int
	var failed []error
	for _, each := range spaces {
		whole, ok := marked[each.ID]
		if !ok {
			continue
		}
		contentName, journalName := key.CompartmentMirrorStoreNames(each.ID)
		toContent, toJournal, err := target(ctx, contentName, journalName)
		if err == nil && !whole && !each.Drive.Index.HasMirrored() {
			err = vault.emptyMirror(ctx, opened, each.ID, toContent, toJournal)
		} else if err == nil {
			versions := each.Drive.Index.MirroredVersions()
			if whole {
				versions = each.Drive.Index.Versions()
			}
			var spaceBehind int
			spaceBehind, err = reconcile(ctx, toContent, toJournal, each.Drive.Content, versions, each.JournalStore())
			behind += spaceBehind
			var counted Archived
			if counted, err = keptToo(ctx, err, each.Drive.Index.MirroredFiles(whole), toContent, toJournal); err == nil {
				archived.Files, archived.Bytes = archived.Files+counted.Files, archived.Bytes+counted.Bytes
			}
		}
		failed = append(failed, err)
	}
	for _, id := range shredded {
		contentName, journalName := key.CompartmentMirrorStoreNames(id)
		toContent, toJournal, err := target(ctx, contentName, journalName)
		if err == nil {
			err = vault.emptyMirror(ctx, opened, id, toContent, toJournal)
		}
		if err == nil {
			vault.mu.Lock()
			delete(vault.current().mirrorShredded, id)
			vault.mu.Unlock()
		}
		failed = append(failed, err)
	}
	return archived, behind, errors.Join(failed...)
}

func (vault *Vault) emptyMirror(ctx context.Context, opened *drive.Drive, id string, stores ...storage.Store) error {
	for _, store := range stores {
		if _, err := mirror.Reconcile(ctx, nil, store, nil); err != nil {
			return err
		}
	}
	return opened.Record(ctx, journal.Change{Kind: journal.UnmirrorCompartment, Compartment: id})
}

func keptToo(ctx context.Context, err error, files int, stores ...storage.Store) (Archived, error) {
	if err != nil {
		return Archived{}, err
	}
	return kept(ctx, files, stores...)
}

func kept(ctx context.Context, files int, stores ...storage.Store) (Archived, error) {
	archived := Archived{Files: files}
	for _, store := range stores {
		listed, err := store.List(ctx)
		if err != nil {
			return Archived{}, err
		}
		for _, object := range listed {
			archived.Bytes += object.Size
		}
	}
	return archived, nil
}

// MirrorCompartment Mirrors a whole Compartment, or stops, for the Owner
// (#546): the drive's Journal records it. Stopped, its Mirrored Folders
// stay Mirrored, and with none the next pass empties its Mirror Stores.
func (vault *Vault) MirrorCompartment(ctx context.Context, request Request, id string, marked bool) ([]byte, error) {
	return vault.respond(request, nil, func(opened) (any, error) {
		vault.mu.Lock()
		u := vault.current()
		drive, opening := u.drive, u.opening
		found := slices.ContainsFunc(u.compartments, func(each *space) bool { return each.ID == id })
		vault.mu.Unlock()
		switch {
		case !request.Owner:
			return nil, ErrForbidden
		case !found || drive == nil:
			return nil, notFound(opening)
		}
		whole, ok := drive.Index.MirroredCompartments()[id]
		if marked == whole || !marked && !ok {
			return nil, nil
		}
		return nil, drive.Record(ctx, journal.Change{Kind: journal.MirrorCompartment, Compartment: id, Whole: marked})
	})
}

func (vault *Vault) markMirrored(ctx context.Context, of *files.Files) error {
	each := vault.spaceOf(of)
	vault.mu.Lock()
	drive := vault.current().drive
	vault.mu.Unlock()
	if each == nil || drive == nil || !each.Drive.Index.HasMirrored() {
		return nil
	}
	if _, ok := drive.Index.MirroredCompartments()[each.ID]; ok {
		return nil
	}
	return drive.Record(ctx, journal.Change{Kind: journal.MirrorCompartment, Compartment: each.ID})
}

func (vault *Vault) shredMirror(id string) {
	vault.mu.Lock()
	u := vault.current()
	drive := u.drive
	if drive != nil {
		if _, ok := drive.Index.MirroredCompartments()[id]; ok {
			if u.mirrorShredded == nil {
				u.mirrorShredded = map[string]bool{}
			}
			u.mirrorShredded[id] = true
		}
	}
	vault.mu.Unlock()
	vault.wakeMirror()
}

func (vault *Vault) wakeMirror() {
	vault.mu.Lock()
	drive := vault.current().drive
	vault.mu.Unlock()
	if drive != nil && drive.Recorded != nil {
		drive.Recorded()
	}
}
