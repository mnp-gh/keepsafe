package files

import (
	"context"
	"errors"
	"io"
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/name"
	"obsignet/internal/staging"
)

// Entry is an Index Entry with its Staged Versions on top. A file that is
// only Staged has no Stored Versions.
type Entry struct {
	index.Entry
	// Staged are oldest first, all newer than the Stored ones.
	Staged []staging.Version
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
// and before that from Staging's disk, or for a copy from its source.
func (files *Files) Chunks(ctx context.Context, versionID string) func(number int, chunk content.Chunk) io.ReaderAt {
	stored := content.FromStore(ctx, files.drive.Content)
	copied := files.copied(versionID)
	return func(number int, chunk content.Chunk) io.ReaderAt {
		switch {
		case chunk.Stored():
			return stored(number, chunk)
		case copied != nil:
			return sourceChunk{ctx, files, copied, number, chunk}
		}
		return stagedChunk{files.staging, versionID, number}
	}
}

func (files *Files) copied(versionID string) *staging.Copy {
	for _, version := range files.staging.Versions() {
		if version.ID == versionID {
			return version.Copy
		}
	}
	return nil
}

type sourceChunk struct {
	ctx    context.Context
	files  *Files
	copied *staging.Copy
	number int
	chunk  content.Chunk
}

func (chunk sourceChunk) ReadAt(buffer []byte, offset int64) (int, error) {
	source, err := chunk.files.Source(chunk.copied.From)
	if err != nil {
		return 0, err
	}
	at := chunk.copied.Source(chunk.number)
	at.Size = chunk.chunk.Size
	return content.FromStore(chunk.ctx, source)(chunk.number, at).ReadAt(buffer, offset)
}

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
func (files *Files) Thumbnail(ctx context.Context, masterKey keys.MasterKeys, id journal.EntryID, versionID string) ([]byte, error) {
	version, ok := files.Version(id, versionID)
	if !ok {
		return nil, ErrNotFound
	}
	return content.ReadThumbnail(masterKey, version, func(thumbnail content.Chunk) ([]byte, error) {
		if thumbnail.Stored() {
			return files.drive.Content.GetChunk(ctx, thumbnail, 0, thumbnail.Size)
		}
		if copied := files.copied(versionID); copied != nil {
			source, err := files.Source(copied.From)
			if err != nil {
				return nil, err
			}
			return source.GetChunk(ctx, copied.Source(-1), 0, thumbnail.Size)
		}
		file, err := files.staging.Thumbnail(versionID)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return io.ReadAll(file)
	})
}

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
