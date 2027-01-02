package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"log"
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/staging"
)

// NewFile starts Staging a new file of size bytes in parent, with an
// optional thumbnail. protected says the browser sealed it under a File
// Password; by is the Guest saving it, or empty for the Owner.
func (files *Files) NewFile(masterKey keys.MasterKeys, parent journal.EntryID, name string, size int64, thumbnail []byte, protected bool, by string) (*staging.Upload, error) {
	if !files.isFolder(parent) {
		return nil, ErrNotFolder
	}
	id := journal.EntryID(rand.Text())
	version := staging.Version{Entry: id, New: true, Parent: parent, Name: name, By: by}
	version.Protected = protected
	return files.staging.Begin(masterKey, version, size, thumbnail)
}

// NewVersion starts Staging a new Version of size bytes of a file, saved
// from its Version starting, as NewFile does.
func (files *Files) NewVersion(masterKey keys.MasterKeys, entry journal.EntryID, starting string, size int64, thumbnail []byte, protected bool, by string) (*staging.Upload, error) {
	stored, ok := files.drive.Index.Entry(entry)
	if ok && stored.Folder || !ok && !files.onlyStaged(entry) {
		return nil, ErrNotFound
	}
	version := staging.Version{Entry: entry, Starting: starting, By: by}
	version.Protected = protected
	return files.staging.Begin(masterKey, version, size, thumbnail)
}

// Rename renames a file or folder.
func (files *Files) Rename(ctx context.Context, id journal.EntryID, name string) error {
	files.mu.Lock()
	defer files.mu.Unlock()
	if _, ok := files.drive.Index.Entry(id); ok {
		return files.drive.Record(ctx, journal.Change{Kind: journal.Rename, Entry: id, Name: name})
	}
	return notFound(files.staging.Rename(id, name))
}

// Move moves a file or folder into parent, renaming it to newName in the
// same step unless newName is empty.
func (files *Files) Move(ctx context.Context, id, parent journal.EntryID, newName string) error {
	files.mu.Lock()
	defer files.mu.Unlock()
	if _, ok := files.drive.Index.Entry(id); ok {
		changes := []journal.Change{{Kind: journal.Move, Entry: id, Parent: parent}}
		if newName != "" {
			changes = append(changes, journal.Change{Kind: journal.Rename, Entry: id, Name: newName})
		}
		return files.drive.Record(ctx, changes...)
	}
	if !files.isFolder(parent) {
		return ErrNotFolder
	}
	return notFound(files.staging.Move(id, parent, newName))
}

// Delete discards a file's Staged Versions and moves what is Stored of it to
// the Trash. A file that is only Staged is gone, with nothing journaled.
// Staged files inside a deleted folder go to the Trash with it once Stored.
func (files *Files) Delete(ctx context.Context, id journal.EntryID) error {
	files.mu.Lock()
	defer files.mu.Unlock()
	discarded, err := files.staging.Discard(id)
	if err != nil {
		return err
	}
	files.deleteUploaded(ctx, discarded...)
	if _, ok := files.drive.Index.Entry(id); ok {
		return files.drive.Record(ctx, journal.Change{Kind: journal.Delete, Entry: id})
	}
	if len(discarded) == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteEach is Delete for many Entries in one Journal append (#287). It
// moves every one it can to the Trash and answers why each of the others
// couldn't be.
func (files *Files) DeleteEach(ctx context.Context, ids []journal.EntryID) (map[journal.EntryID]error, error) {
	files.mu.Lock()
	defer files.mu.Unlock()
	failed := map[journal.EntryID]error{}
	var changes []journal.Change
	for _, id := range ids {
		discarded, err := files.staging.Discard(id)
		if err != nil {
			failed[id] = err
			continue
		}
		files.deleteUploaded(ctx, discarded...)
		if _, ok := files.drive.Index.Entry(id); ok {
			changes = append(changes, journal.Change{Kind: journal.Delete, Entry: id})
		} else if len(discarded) == 0 {
			failed[id] = ErrNotFound
		}
	}
	return failed, files.drive.Record(ctx, changes...)
}

func (files *Files) deleteUploaded(ctx context.Context, versions ...staging.Version) {
	var places []content.Place
	for _, version := range versions {
		for _, chunk := range version.Objects() {
			places = append(places, chunk.Locations()...)
		}
	}
	if err := files.drive.Content.DeleteAt(ctx, places...); err != nil {
		log.Printf("files: deleting %d discarded Chunks: %v", len(places), err)
	}
}

// AddThumbnail gives a Stored Version that has no thumbnail this one, and
// every Version sharing its Chunks with it (#339). A Version with one
// already keeps it; a protected one, which the Gateway can't read, never
// gets one. It is kept as a new file's would be (#630).
func (files *Files) AddThumbnail(ctx context.Context, masterKey keys.MasterKeys, id journal.EntryID, versionID string, thumbnail []byte) error {
	entry, ok := files.drive.Index.Entry(id)
	at := slices.IndexFunc(entry.Versions, func(version index.Version) bool { return version.ID == versionID })
	if !ok || at < 0 {
		return ErrNotFound
	}
	version := entry.Versions[at].Version
	switch {
	case version.Protected:
		return ErrProtected
	case version.Thumbnail != nil:
		return nil
	}
	archived := files.ArchivedByChoice(entry, entry.Versions[at])
	added, err := content.AddThumbnail(masterKey, version, thumbnail, func(chunk *content.Chunk, sealed *bytes.Reader) error {
		return files.putThumbnail(ctx, chunk, sealed, entry.Parent, archived)
	})
	if err != nil {
		return err
	}
	return files.drive.Record(ctx, journal.Change{Kind: journal.Thumbnail, Version: &added})
}

func (files *Files) putThumbnail(ctx context.Context, chunk *content.Chunk, sealed *bytes.Reader, folder journal.EntryID, archived bool) error {
	if !files.Placing() {
		return content.PutChunk(ctx, files.drive.Content, chunk, sealed)
	}
	sizes := []int64{chunk.Size}
	plan, err := files.chooseNew(sizes, files.Rooms(), folder, archived)
	if err != nil {
		return err
	}
	files.use(plan, sizes)
	return content.PutPlaced(ctx, files.drive.Content, chunk, sealed, plan.Scheme, plan.Accounts, files.staging.TempDir())
}

// MakeFolder makes a folder named name in parent for by (empty for the
// Owner) and returns its ID. Folders are journaled at once, so a Staged
// file's folder is always Stored.
func (files *Files) MakeFolder(ctx context.Context, parent journal.EntryID, name, by string) (journal.EntryID, error) {
	if !files.isFolder(parent) {
		return "", ErrNotFolder
	}
	id := journal.EntryID(rand.Text())
	return id, files.drive.Record(ctx, journal.Change{Kind: journal.Create, Entry: id, Parent: parent, Name: name, Folder: true, By: by})
}

// Restore brings a Stored file or folder back from the Trash.
func (files *Files) Restore(ctx context.Context, id journal.EntryID) error {
	return files.stored(id, func() error { return files.drive.Restore(ctx, id) })
}

// RestoreEach is Restore for many Entries in one Journal append (#287).
func (files *Files) RestoreEach(ctx context.Context, ids []journal.EntryID) (map[journal.EntryID]error, error) {
	return files.drive.RestoreEach(ctx, ids)
}

// Purge is Delete Permanently: it removes an Entry in the Trash for good.
func (files *Files) Purge(ctx context.Context, id journal.EntryID) error {
	return files.stored(id, func() error { return files.drive.Purge(ctx, id) })
}

// EmptyTrash Purges everything in the Trash.
func (files *Files) EmptyTrash(ctx context.Context) error {
	var ids []journal.EntryID
	for _, entry := range files.drive.Index.Entries() {
		if !entry.Trashed.IsZero() {
			ids = append(ids, entry.ID)
		}
	}
	return files.drive.Purge(ctx, ids...)
}

// RestoreVersion makes an earlier Stored Version of a file its newest.
func (files *Files) RestoreVersion(ctx context.Context, id journal.EntryID, versionID string) error {
	return files.stored(id, func() error { return files.drive.RestoreVersion(ctx, id, versionID) })
}

// Mirror marks a folder as a Mirrored Folder, or unmarks it.
func (files *Files) Mirror(ctx context.Context, id journal.EntryID, marked bool) error {
	return files.stored(id, func() error {
		if marked {
			return files.drive.Mirror(ctx, id)
		}
		return files.drive.Record(ctx, journal.Change{Kind: journal.Unmirror, Entry: id})
	})
}

func (files *Files) stored(id journal.EntryID, change func() error) error {
	if _, ok := files.drive.Index.Entry(id); !ok {
		return ErrNotFound
	}
	return change()
}

// Copy copies Entry id from another space's Files, from, into parent here as
// name, for the Owner: a folder with everything in it outside the Trash, a
// file as its newest Stored Version. Folders are made at once; each file is
// Staged as a copy, which Storing completes without decrypting anything.
// space names from for Source. It returns the new Entry, or "" if id is a
// file with nothing Stored yet, and the files left out for that reason.
//
// With reseal, between a secure Compartment and anywhere else (#300), each
// file is instead decrypted and sealed again for here, in the background:
// it appears once it is Staged.
func (files *Files) Copy(ctx context.Context, from *Files, space string, id, parent journal.EntryID, name string, reseal *Reseal) (journal.EntryID, []journal.EntryID, error) {
	return copier{files}.copy(ctx, from, space, id, parent, name, reseal)
}
