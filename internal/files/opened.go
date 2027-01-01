package files

import (
	"context"
	"maps"
	"slices"
	"sync"

	"obsignet/internal/journal"
)

type opens struct {
	mu  sync.Mutex
	ids map[journal.EntryID]bool
}

// Opened notes that file id was downloaded or previewed (#548), to be
// saved with the others by RecordOpened. It says whether the file was
// cold, so the repair pass can move it back soon.
func (files *Files) Opened(id journal.EntryID) (warmed bool) {
	entry, found := files.drive.Index.Entry(id)
	warmed = found && files.Cold(entry)
	files.note(id)
	return warmed
}

func (files *Files) note(id journal.EntryID) {
	files.opens.mu.Lock()
	defer files.opens.mu.Unlock()
	if files.opens.ids == nil {
		files.opens.ids = map[journal.EntryID]bool{}
	}
	files.opens.ids[id] = true
}

func (files *Files) openedNow(id journal.EntryID) bool {
	files.opens.mu.Lock()
	defer files.opens.mu.Unlock()
	return files.opens.ids[id]
}

// RecordOpened saves the files opened since it last ran to the Journal as
// one Record, an Opened Change each (#548). Files gone since are left out;
// when the Record fails, the opens are kept for the next time.
func (files *Files) RecordOpened(ctx context.Context) error {
	files.opens.mu.Lock()
	ids := files.opens.ids
	files.opens.ids = nil
	files.opens.mu.Unlock()
	var changes []journal.Change
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		if entry, ok := files.drive.Index.Entry(id); ok && !entry.Folder {
			changes = append(changes, journal.Change{Kind: journal.Opened, Entry: id})
		}
	}
	err := files.drive.Record(ctx, changes...)
	if err != nil {
		for id := range ids {
			files.note(id)
		}
	}
	return err
}
