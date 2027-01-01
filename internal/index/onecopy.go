package index

import (
	"errors"
	"slices"
	"strings"

	"obsignet/internal/journal"
)

func (entry *Entry) sendOneCopy(change journal.Change) error {
	if !entry.Folder {
		return errors.New("only a folder chooses where One copy files go")
	}
	switch change.Kind {
	case journal.OneCopyAccounts:
		if change.Where != journal.WhereOrder && change.Where != journal.WhereSpread {
			return errors.New("unknown way of sending One copy files")
		}
	default:
		if change.Where != "" && change.Where != journal.WhereSpread && !strings.HasPrefix(change.Where, journal.WhereAccount) {
			return errors.New("unknown place for One copy files")
		}
	}
	entry.Where, entry.Accounts = change.Where, nil
	if len(change.Accounts) > 0 {
		entry.Accounts = slices.Compact(slices.Sorted(slices.Values(change.Accounts)))
	}
	return nil
}

// OneCopyWhere is where new files in folder id go (#482, #550, #573), as
// the nearest folder from it upward that chose says: the accounts they go
// to first while those have room, Telegram's as "", or nil for every one;
// and whether One copy files go to the one holding the least rather than
// the highest in the account order. Where no folder chose, One copy files
// go as the Compartment chose.
func (index *Index) OneCopyWhere(id journal.EntryID) (accounts []string, spread bool) {
	index.mu.RLock()
	defer index.mu.RUnlock()
	chooser := index.entries[id]
	if chooser == nil {
		return nil, index.chosenSpread
	}
	if chooser.Where == "" {
		index.ancestors(chooser, func(ancestor *Entry) bool {
			chooser = ancestor
			return ancestor.Where == ""
		})
	}
	if chooser.Where == "" {
		return nil, index.chosenSpread
	}
	if account, ok := strings.CutPrefix(chooser.Where, journal.WhereAccount); ok {
		return []string{account}, false
	}
	return slices.Clone(chooser.Accounts), chooser.Where == journal.WhereSpread
}

// KeptAs is what new files in folder id are kept as (#362): the choice of
// the nearest folder from it upward that made one, or "" if none did, for
// the drive's or Compartment's scheme. "" for the root, too.
func (index *Index) KeptAs(id journal.EntryID) string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	entry := index.entries[id]
	if entry == nil {
		return ""
	}
	kept := entry.Keep
	index.ancestors(entry, func(ancestor *Entry) bool {
		if kept == "" {
			kept = ancestor.Keep
		}
		return kept == ""
	})
	return kept
}
