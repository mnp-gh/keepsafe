package files

import (
	"testing"

	"obsignet/internal/journal"
)

// Opens are saved as one Record of Opened Changes, leaving out files gone
// since, and the Index keeps when each file was last opened (#548).
func TestOpensAreSavedAsOneRecord(t *testing.T) {
	f := newFiles(t)
	ctx := t.Context()
	folder := f.folder(t, "", "docs")
	for _, id := range []journal.EntryID{"a", "b"} {
		if err := f.drive.Record(ctx, journal.Change{Kind: journal.Create, Entry: id, Parent: folder, Name: string(id)}); err != nil {
			t.Fatal(err)
		}
	}
	f.Opened("a")
	f.Opened("a")
	f.Opened("gone")
	f.Opened(folder)
	if err := f.RecordOpened(ctx); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.drive.Index.Entry("a"); a.Opened.IsZero() {
		t.Error("a has no last open")
	}
	if b, _ := f.drive.Index.Entry("b"); !b.Opened.IsZero() {
		t.Errorf("b opened at %v", b.Opened)
	}
	if err := f.RecordOpened(ctx); err != nil {
		t.Errorf("nothing to save: %v", err)
	}
}
