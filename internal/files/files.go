// Package files is the drive as the Owner sees it: the Stored Index with
// the Staged Versions on top. Each change either edits the Staging Manifest
// or goes into the Journal, and Run Stores Staged Versions in the
// background, oldest first. Nothing about a new file reaches the Journal
// until its first Version is Stored.
//
// Name checks and conflicts are left to the caller (#42).
package files

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log"
	"slices"
	"sync"
	"time"

	"keepsafe/internal/content"
	"keepsafe/internal/drive"
	"keepsafe/internal/index"
	"keepsafe/internal/journal"
	"keepsafe/internal/keys"
	"keepsafe/internal/name"
	"keepsafe/internal/staging"
)

const (
	firstRetry = time.Second
	maxRetry   = 5 * time.Minute
)

var (
	// ErrNotFound means there is no such file or folder.
	ErrNotFound = errors.New("files: no such file or folder")
	// ErrNotFolder means a file can only go into a folder outside the Trash.
	ErrNotFolder = errors.New("files: not a folder outside the Trash")
)

// Files is the opened drive and Staging, for one Unlocked period.
type Files struct {
	mu      sync.Mutex // a Staged file is not edited while Storing records it
	drive   *drive.Drive
	staging *staging.Staging
}

func New(opened *drive.Drive, staged *staging.Staging) *Files {
	return &Files{drive: opened, staging: staged}
}

// Entry is an Index Entry with its Staged Versions on top. A file that is
// only Staged has no Stored Versions.
type Entry struct {
	index.Entry
	Staged []staging.Version // oldest first, all newer than the Stored ones
}

// Adder is who added the Entry, as far as changing it goes: whoever saved
// a file's newest Version, Staged or Stored, or created a folder. Empty is
// the Owner.
func (entry Entry) Adder() string {
	if staged := len(entry.Staged); staged > 0 {
		return entry.Staged[staged-1].By
	}
	if stored := len(entry.Versions); stored > 0 {
		return entry.Versions[stored-1].By
	}
	return entry.By
}

// Entries lists every Entry, Stored or only Staged.
func (files *Files) Entries() []Entry {
	var entries []Entry
	at := map[journal.EntryID]int{}
	for _, entry := range files.drive.Index.Entries() {
		at[entry.ID] = len(entries)
		entries = append(entries, Entry{Entry: entry})
	}
	for _, version := range files.staging.Versions() {
		if version.New {
			at[version.Entry] = len(entries)
			entries = append(entries, Entry{Entry: index.Entry{ID: version.Entry, Parent: version.Parent, Name: version.Name, By: version.By}})
		}
		if i, ok := at[version.Entry]; ok {
			entries[i].Staged = append(entries[i].Staged, version)
		}
	}
	return entries
}

// NewFile starts Staging a new file of size bytes in parent, with an
// optional thumbnail. protected says the browser sealed it under a File
// Password; by is the Guest saving it, or empty for the Owner.
func (files *Files) NewFile(masterKey keys.MasterKey, parent journal.EntryID, name string, size int64, thumbnail []byte, protected bool, by string) (*staging.Upload, error) {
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
func (files *Files) NewVersion(masterKey keys.MasterKey, entry journal.EntryID, starting string, size int64, thumbnail []byte, protected bool, by string) (*staging.Upload, error) {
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

// Run Stores Staged Versions one at a time, oldest first, until ctx ends.
// When Storing fails it tries the same Version again after 1s, then 2s, 4s
// and so on, up to 5 minutes.
func (files *Files) Run(ctx context.Context) {
	wait := firstRetry
	for {
		versions := files.staging.Versions()
		if len(versions) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-files.staging.Ready():
			}
			continue
		}
		err := files.store(ctx, versions[0])
		if err == nil {
			wait = firstRetry
			continue
		}
		if ctx.Err() != nil {
			return
		}
		log.Printf("Storing Version %s: %v", versions[0].ID, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, maxRetry)
	}
}

// store uploads the Chunks of a Staged Version that are not uploaded yet,
// then records it. Each Chunk's ref is saved as it is uploaded, so a restart
// carries on from there. A Version whose plaintext is Stored already
// uploads nothing and shares that Version's Chunks (#56).
func (files *Files) store(ctx context.Context, version staging.Version) error {
	_, duplicate := files.duplicate(version.Version)
	for number, chunk := range version.Chunks {
		if chunk.Ref != "" || duplicate {
			continue
		}
		file, err := files.staging.Chunk(version.ID, number)
		if err != nil {
			return files.unlessDiscarded(version.ID, err)
		}
		ref, err := files.drive.Content.Put(ctx, chunk.ID, file, chunk.Size)
		file.Close()
		if err != nil {
			return err
		}
		if err := files.staging.Uploaded(version.ID, number, ref); err != nil {
			files.drive.Content.Delete(ctx, ref) // if this fails too, Cleanup deletes it later
			return files.unlessDiscarded(version.ID, err)
		}
	}
	if thumbnail := version.Thumbnail; thumbnail != nil && thumbnail.Ref == "" && !duplicate {
		file, err := files.staging.Thumbnail(version.ID)
		if err != nil {
			return files.unlessDiscarded(version.ID, err)
		}
		ref, err := files.drive.Content.Put(ctx, thumbnail.ID, file, thumbnail.Size)
		file.Close()
		if err != nil {
			return err
		}
		if err := files.staging.UploadedThumbnail(version.ID, ref); err != nil {
			files.drive.Content.Delete(ctx, ref)
			return files.unlessDiscarded(version.ID, err)
		}
	}

	files.mu.Lock()
	defer files.mu.Unlock()
	at := slices.IndexFunc(files.staging.Versions(), func(staged staging.Version) bool { return staged.ID == version.ID })
	if at < 0 {
		return nil // discarded while it uploaded
	}
	version = files.staging.Versions()[at] // with any rename or move since

	if slices.ContainsFunc(files.drive.Index.Versions(), func(stored content.Version) bool { return stored.ID == version.ID }) {
		return files.staging.Remove(version.ID) // recorded before a restart
	}
	_, entryStored := files.drive.Index.Entry(version.Entry)
	_, parentStored := files.drive.Index.Entry(version.Parent)
	if version.New && version.Parent != "" && !parentStored || !version.New && !entryStored {
		// Its folder, or its file, was Purged.
		files.deleteUploaded(ctx, version)
		return files.staging.Remove(version.ID)
	}

	var changes []journal.Change
	if !version.New && version.Starting != "" && files.newestStored(version.Entry) != version.Starting {
		// Another save landed since this one's base: keep this one as a
		// Conflict Copy beside the file, so neither edit is lost.
		stored, _ := files.drive.Index.Entry(version.Entry)
		version.Entry, version.New, version.Parent = journal.EntryID(rand.Text()), true, stored.Parent
		version.Name = name.ConflictCopy(stored.Name, time.Now(), func(candidate string) bool {
			_, taken := files.Child(stored.Parent, candidate)
			return taken
		})
	}
	if version.New {
		changes = append(changes, journal.Change{Kind: journal.Create, Entry: version.Entry, Parent: version.Parent, Name: version.Name, By: version.By})
	}
	stored := version.Version
	match, duplicate := files.duplicate(version.Version)
	if duplicate {
		stored = match.Shared(version.ID) // the same ID, so a restart can tell it was recorded
	} else if slices.ContainsFunc(stored.Objects(), func(chunk content.Chunk) bool { return chunk.Ref == "" }) {
		return errors.New("files: the identical Version is gone; uploading this one after all")
	}
	changes = append(changes, journal.Change{Kind: journal.NewVersion, Entry: version.Entry, Version: &stored, By: version.By})
	if err := files.drive.Record(ctx, changes...); err != nil {
		return err
	}
	if duplicate {
		files.deleteUploaded(ctx, version) // what it uploaded before a restart, now unused
	}
	return files.staging.Remove(version.ID)
}

// duplicate finds a Stored Version, not Damaged, holding the same
// plaintext as version.
func (files *Files) duplicate(version content.Version) (content.Version, bool) {
	for _, stored := range files.drive.Index.Versions() {
		if version.Same(stored) && !slices.ContainsFunc(files.drive.Damaged, func(damaged content.Version) bool { return damaged.ID == stored.ID }) {
			return stored, true
		}
	}
	return content.Version{}, false
}

// unlessDiscarded is err, unless the Version was discarded meanwhile, which
// is no failure.
func (files *Files) unlessDiscarded(versionID string, err error) error {
	if !slices.ContainsFunc(files.staging.Versions(), func(staged staging.Version) bool { return staged.ID == versionID }) {
		return nil
	}
	return err
}

// deleteUploaded deletes the Chunks discarded Versions had already uploaded.
// What it can't delete is left for Cleanup.
func (files *Files) deleteUploaded(ctx context.Context, versions ...staging.Version) {
	var refs []string
	for _, version := range versions {
		for _, chunk := range version.Objects() {
			if chunk.Ref != "" {
				refs = append(refs, chunk.Ref)
			}
		}
	}
	if err := files.drive.Content.Delete(ctx, refs...); err != nil {
		log.Printf("files: deleting %d discarded Chunks: %v", len(refs), err)
	}
}

// Version finds a Version of a file, Staged or Stored, as it is now.
func (files *Files) Version(id journal.EntryID, versionID string) (content.Version, bool) {
	entry, ok := files.Entry(id)
	for _, stored := range entry.Versions {
		if ok && stored.ID == versionID {
			return stored.Version, true
		}
	}
	for _, staged := range entry.Staged {
		if ok && staged.ID == versionID {
			return staged.Version, true
		}
	}
	return content.Version{}, false
}

// Chunks reads a Version's Chunks from the Content Store once uploaded,
// and from Staging's disk before that.
func (files *Files) Chunks(ctx context.Context, versionID string) func(number int, chunk content.Chunk) io.ReaderAt {
	stored := content.FromStore(ctx, files.drive.Content)
	return func(number int, chunk content.Chunk) io.ReaderAt {
		if chunk.Ref != "" {
			return stored(number, chunk)
		}
		return stagedChunk{files.staging, versionID, number}
	}
}

// stagedChunk reads a Staged Chunk from disk, opening it for each read so
// nothing is left open if Storing removes it meanwhile.
type stagedChunk struct {
	staging   *staging.Staging
	versionID string
	number    int
}

func (chunk stagedChunk) ReadAt(buffer []byte, offset int64) (int, error) {
	file, err := chunk.staging.Chunk(chunk.versionID, chunk.number)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	return file.ReadAt(buffer, offset)
}

// Thumbnail returns the thumbnail of a Version of a file, Staged or Stored.
func (files *Files) Thumbnail(ctx context.Context, masterKey keys.MasterKey, id journal.EntryID, versionID string) ([]byte, error) {
	version, ok := files.Version(id, versionID)
	if !ok {
		return nil, ErrNotFound
	}
	return content.ReadThumbnail(masterKey, version, func(thumbnail content.Chunk) ([]byte, error) {
		if thumbnail.Ref != "" {
			return files.drive.Content.Get(ctx, thumbnail.Ref, 0, thumbnail.Size)
		}
		file, err := files.staging.Thumbnail(versionID)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return io.ReadAll(file)
	})
}

// isFolder says whether a file can go into id: the root, or a Stored folder
// outside the Trash.
func (files *Files) isFolder(id journal.EntryID) bool {
	if id == "" {
		return true
	}
	folder, ok := files.drive.Index.Entry(id)
	if !ok || !folder.Folder || !folder.Trashed.IsZero() {
		return false
	}
	return !slices.ContainsFunc(files.drive.Index.Ancestors(id), func(ancestor index.Entry) bool { return !ancestor.Trashed.IsZero() })
}

func (files *Files) onlyStaged(id journal.EntryID) bool {
	return slices.ContainsFunc(files.staging.Versions(), func(version staging.Version) bool { return version.Entry == id && version.New })
}

func notFound(err error) error {
	if errors.Is(err, staging.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// Child is the file or folder in parent whose name clashes with childName,
// outside the Trash, whether Stored or only Staged.
func (files *Files) Child(parent journal.EntryID, childName string) (Entry, bool) {
	for _, entry := range files.Entries() {
		if entry.Parent == parent && name.Same(entry.Name, childName) && entry.Trashed.IsZero() {
			return entry, true
		}
	}
	return Entry{}, false
}

// Entry is one Entry, Stored or only Staged.
func (files *Files) Entry(id journal.EntryID) (Entry, bool) {
	for _, entry := range files.Entries() {
		if entry.ID == id {
			return entry, true
		}
	}
	return Entry{}, false
}

// Newest is the ID of a file's newest Version, Staged or Stored, or "" if
// it has none.
func (files *Files) Newest(id journal.EntryID) string {
	if entry, ok := files.Entry(id); ok && len(entry.Staged) > 0 {
		return entry.Staged[len(entry.Staged)-1].ID
	}
	return files.newestStored(id)
}

func (files *Files) newestStored(id journal.EntryID) string {
	if stored, ok := files.drive.Index.Entry(id); ok && len(stored.Versions) > 0 {
		return stored.Versions[len(stored.Versions)-1].ID
	}
	return ""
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

// stored runs change if id is a Stored Entry.
func (files *Files) stored(id journal.EntryID, change func() error) error {
	if _, ok := files.drive.Index.Entry(id); !ok {
		return ErrNotFound
	}
	return change()
}
