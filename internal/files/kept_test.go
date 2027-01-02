package files

import (
	"slices"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
)

// A file is less protected until it is kept as chosen for it: on too few
// accounts, or with a piece on one being drained (#662).
func TestLessProtectedFiles(t *testing.T) {
	f := newFiles(t)
	p, _ := withAccounts(f)
	ctx := t.Context()
	p.overflowFull = true
	all := p.rooms
	check := func(name string, id journal.EntryID, less bool, kept, chosen content.Scheme) {
		t.Helper()
		entry, _ := f.drive.Index.Entry(id)
		if got := f.LessProtected(entry); got != less {
			t.Errorf("%s: less protected %v, want %v", name, got, less)
		}
		if got, want := f.Kept(entry); !slices.Equal(got, []content.Scheme{kept}) || want == nil || *want != chosen {
			t.Errorf("%s: kept %v, chosen %v; want %v, %v", name, got, want, kept, chosen)
		}
	}
	store := func(name, text string) journal.EntryID {
		t.Helper()
		id := f.newFile(t, "", name, text)
		f.storeAll(t)
		return id
	}

	whole, small := store("whole.bin", randomText(3<<20)), store("small.txt", "a note")
	copies := content.Scheme{Copies: placement.SmallCopies}
	check("coded", whole, false, placement.Default, placement.Default)
	check("small", small, false, copies, copies)

	p.rooms = all[:1]
	alone := store("alone.bin", randomText(3<<20))
	check("on one account", alone, true, placement.OneCopy, placement.Default)

	p.draining = map[string]bool{"a": true}
	check("on a draining account", whole, true, placement.Default, placement.Default)
	p.draining = nil

	if err := f.drive.Record(ctx, journal.Change{Kind: journal.Create, Entry: "old", Name: "old", Folder: true}); err != nil {
		t.Fatal(err)
	}
	staged, _ := f.drive.Index.Entry("old")
	if kept, chosen := f.Kept(staged); f.LessProtected(staged) || kept != nil || chosen != nil {
		t.Errorf("a folder: %v, %v", kept, chosen)
	}
}

// An archived file is a single copy by choice, never less protected (#662).
func TestArchivedFilesAreNotLessProtected(t *testing.T) {
	f := newFiles(t)
	withArchive(t, f)
	old := f.folder(t, "", "old")
	if err := f.SetArchived(t.Context(), old, true, false); err != nil {
		t.Fatal(err)
	}
	id := f.newFile(t, old, "a.bin", randomText(3<<20))
	f.storeAll(t)
	entry, _ := f.drive.Index.Entry(id)
	kept, chosen := f.Kept(entry)
	if f.LessProtected(entry) || !slices.Equal(kept, []content.Scheme{placement.OneCopy}) || chosen == nil || *chosen != placement.OneCopy {
		t.Errorf("less protected %v, kept %v, chosen %v", f.LessProtected(entry), kept, chosen)
	}
}
