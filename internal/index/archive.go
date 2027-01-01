package index

import (
	"errors"
	"slices"
	"time"

	"obsignet/internal/journal"
)

func (index *Index) applyArchiving(change journal.Change, at time.Time) error {
	entry := index.entries[change.Entry]
	switch {
	case entry == nil:
		return errors.New("no such Entry")
	case change.Archiving != "" && change.Archiving != journal.ArchiveOn && change.Archiving != journal.ArchiveOff:
		return errors.New("unknown choice for archiving")
	case !entry.Folder && change.Archiving == journal.ArchiveOn:
		entry.ArchivedUntil = at
	case !entry.Folder:
		entry.ArchivedUntil = time.Time{}
	default:
		entry.Archiving = change.Archiving
	}
	return nil
}

// Archived says whether Entry id is archived (#547): the nearest from it
// upward that chose says journal.ArchiveOn.
func (index *Index) Archived(id journal.EntryID) bool {
	index.mu.RLock()
	defer index.mu.RUnlock()
	chooser := index.archiveChooser(index.entries[id])
	return chooser != nil && chooser.Archiving == journal.ArchiveOn
}

// ArchivedBy are the files folder id's own choice archives, or the choice
// of a folder above it, rather than their own or a folder's between
// (#547): those that stop being archived when it turns Archive off.
func (index *Index) ArchivedBy(id journal.EntryID) []journal.EntryID {
	index.mu.RLock()
	defer index.mu.RUnlock()
	var ids []journal.EntryID
	for _, entry := range index.entries {
		if entry.Folder || !index.within(entry, id) {
			continue
		}
		chooser := index.archiveChooser(entry)
		if chooser != nil && chooser.Archiving == journal.ArchiveOn && (chooser.ID == id || !index.within(chooser, id)) {
			ids = append(ids, entry.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

func (index *Index) archiveChooser(entry *Entry) *Entry {
	return index.nearest(entry, func(each *Entry) string { return each.Archiving })
}

func (index *Index) nearest(entry *Entry, own func(*Entry) string) *Entry {
	if entry == nil || own(entry) != "" {
		return entry
	}
	var chooser *Entry
	index.ancestors(entry, func(ancestor *Entry) bool {
		if own(ancestor) != "" {
			chooser = ancestor
		}
		return chooser == nil
	})
	return chooser
}
