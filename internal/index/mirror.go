package index

import "obsignet/internal/content"

// MirroredVersions returns every Version under a Mirrored Folder, including
// old ones and those in the Trash: what the Mirror keeps (ADR-0011).
func (index *Index) MirroredVersions() []content.Version {
	index.mu.RLock()
	defer index.mu.RUnlock()
	var versions []content.Version
	for _, entry := range index.entries {
		if index.mirrored(entry) {
			for _, version := range entry.Versions {
				versions = append(versions, version.Version)
			}
		}
	}
	return versions
}

// MirroredFiles is how many files under a Mirrored Folder have a Version
// the Mirror keeps, the Trash included (#546).
func (index *Index) MirroredFiles() int {
	index.mu.RLock()
	defer index.mu.RUnlock()
	files := 0
	for _, entry := range index.entries {
		if !entry.Folder && len(entry.Versions) > 0 && index.mirrored(entry) {
			files++
		}
	}
	return files
}
