package index

import (
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/journal"
)

// StoredVersions is what Stored on shows for an Entry (#470): a file's
// current Version, or every Version the files in a folder keep, those in
// the Trash left out unless the folder is in it.
func (index *Index) StoredVersions(id journal.EntryID) []content.Version {
	index.mu.RLock()
	defer index.mu.RUnlock()
	top := index.entries[id]
	if top == nil {
		return nil
	}
	if !top.Folder {
		if len(top.Versions) == 0 {
			return nil
		}
		return []content.Version{top.Versions[len(top.Versions)-1].Version}
	}
	trashed := index.inTrash(top)
	var versions []content.Version
	for _, entry := range index.entries {
		if entry.Folder || !index.within(entry, id) || (!trashed && index.inTrash(entry)) {
			continue
		}
		for _, version := range entry.Versions {
			versions = append(versions, version.Version)
		}
	}
	return versions
}

// Relocate replaces every stored object with where(it), as when `obsignet
// restore` moves the drive to a new Storage Backend (#356, #546).
func (index *Index) Relocate(where func(content.Chunk) content.Chunk) {
	index.mu.Lock()
	defer index.mu.Unlock()
	for _, entry := range index.entries {
		for i := range entry.Versions {
			version := &entry.Versions[i]
			version.Chunks = slices.Clone(version.Chunks)
			for j := range version.Chunks {
				version.Chunks[j] = where(version.Chunks[j])
			}
			if version.Thumbnail != nil {
				thumbnail := where(*version.Thumbnail)
				version.Thumbnail = &thumbnail
			}
		}
	}
}
