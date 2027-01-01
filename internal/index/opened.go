package index

import (
	"errors"
	"time"

	"obsignet/internal/journal"
)

func (index *Index) applyOpened(change journal.Change, at time.Time) error {
	entry := index.entries[change.Entry]
	if entry == nil || entry.Folder {
		return errors.New("no such file")
	}
	entry.Opened = at
	if index.cold.Since.IsZero() {
		index.cold.Since = at
	}
	return nil
}
