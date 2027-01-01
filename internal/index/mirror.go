package index

import (
	"errors"
	"maps"

	"obsignet/internal/content"
	"obsignet/internal/journal"
)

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

// MirroredFiles is how many files with a Version the Mirror keeps there
// are, the Trash included (#546): under a Mirrored Folder, or any for a
// whole Compartment.
func (index *Index) MirroredFiles(whole bool) int {
	index.mu.RLock()
	defer index.mu.RUnlock()
	files := 0
	for _, entry := range index.entries {
		if !entry.Folder && len(entry.Versions) > 0 && (whole || index.mirrored(entry)) {
			files++
		}
	}
	return files
}

// HasMirrored says whether any folder is a Mirrored Folder.
func (index *Index) HasMirrored() bool {
	index.mu.RLock()
	defer index.mu.RUnlock()
	for _, entry := range index.entries {
		if entry.Mirrored {
			return true
		}
	}
	return false
}

// MirroredCompartments are the Compartments with something in the Mirror,
// by ID, true for those Mirrored whole (#546).
func (index *Index) MirroredCompartments() map[string]bool {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.compartments)
}

func (index *Index) applyCompartmentMirror(change journal.Change) (bool, error) {
	if change.Kind != journal.MirrorCompartment && change.Kind != journal.UnmirrorCompartment {
		return false, nil
	}
	if change.Compartment == "" {
		return true, errors.New("no Compartment")
	}
	compartments := maps.Clone(index.compartments)
	if compartments == nil {
		compartments = map[string]bool{}
	}
	compartments[change.Compartment] = change.Whole
	if change.Kind == journal.UnmirrorCompartment {
		delete(compartments, change.Compartment)
	}
	if len(compartments) == 0 {
		compartments = nil
	}
	index.compartments = compartments
	return true, nil
}

func (index *Index) mirrored(entry *Entry) bool {
	marked := entry.Mirrored
	index.ancestors(entry, func(ancestor *Entry) bool {
		marked = marked || ancestor.Mirrored
		return !marked
	})
	return marked
}
