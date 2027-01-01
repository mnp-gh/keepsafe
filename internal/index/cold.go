package index

import (
	"errors"
	"slices"
	"time"

	"obsignet/internal/journal"
)

// Cold is the drive's cold tier (#548): files unopened for Months months
// go to the archive account, none while Months is 0. Since is when the
// first open was saved, before which no file's clock starts.
type Cold struct {
	Months int       `json:"months,omitempty"`
	Since  time.Time `json:"since,omitzero"`
}

func (index *Index) applyCold(change journal.Change, at time.Time) error {
	if change.Kind == journal.ColdTier {
		if change.Months < 0 {
			return errors.New("no such period")
		}
		index.cold.Months = change.Months
		return nil
	}
	entry := index.entries[change.Entry]
	switch {
	case entry == nil:
		return errors.New("no such Entry")
	case !entry.Folder && change.Cold == journal.ColdLeft:
		entry.LeftCold = at
	case !entry.Folder && change.Cold == "":
		entry.LeftCold = time.Time{}
	case entry.Folder && slices.Contains([]string{"", journal.ColdNever, journal.ColdAllowed}, change.Cold):
		entry.Cold = change.Cold
	default:
		return errors.New("unknown choice for cold")
	}
	return nil
}

// ColdTier is the drive's cold tier as last set.
func (index *Index) ColdTier() Cold {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return index.cold
}

// NeverCold says whether Entry id is in a Never cold folder, or is one
// (#548): the nearest from it upward that chose says journal.ColdNever.
func (index *Index) NeverCold(id journal.EntryID) bool {
	index.mu.RLock()
	defer index.mu.RUnlock()
	chooser := index.nearest(index.entries[id], func(each *Entry) string {
		if each.Folder {
			return each.Cold
		}
		return ""
	})
	return chooser != nil && chooser.Cold == journal.ColdNever
}
