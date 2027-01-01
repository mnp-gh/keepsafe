package index

import (
	"slices"
	"testing"
	"time"

	"obsignet/internal/journal"
)

// A folder's Archive choice covers its files below unless a folder or file
// between chooses otherwise, and survives a Snapshot (#547).
func TestArchivedFollowsTheNearestChoice(t *testing.T) {
	built := New()
	changes := []journal.Change{
		{Kind: journal.Create, Entry: "photos", Name: "photos", Folder: true},
		{Kind: journal.Create, Entry: "raw", Parent: "photos", Name: "raw", Folder: true},
		{Kind: journal.Create, Entry: "kept", Parent: "photos", Name: "kept", Folder: true},
		{Kind: journal.Create, Entry: "a", Parent: "raw", Name: "a"},
		{Kind: journal.Create, Entry: "b", Parent: "kept", Name: "b"},
		{Kind: journal.Create, Entry: "out", Parent: "photos", Name: "out", Folder: true},
		{Kind: journal.Create, Entry: "c", Parent: "out", Name: "c"},
		{Kind: journal.Archiving, Entry: "photos", Archiving: journal.ArchiveOn},
		{Kind: journal.Archiving, Entry: "kept", Archiving: journal.ArchiveOn},
		{Kind: journal.Archiving, Entry: "out", Archiving: journal.ArchiveOff},
		{Kind: journal.Archiving, Entry: "c", Archiving: journal.ArchiveOn},
	}
	if err := built.Apply(journal.Record{Time: time.Now(), Changes: changes}); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := built.Snapshot()
	restored := New()
	if err := restored.Restore(snapshot); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[journal.EntryID]bool{"photos": true, "raw": true, "a": true, "b": true, "c": false, "": false} {
		if got := restored.Archived(id); got != want {
			t.Errorf("%q archived %v", id, got)
		}
	}
	if got := restored.ArchivedBy("photos"); !slices.Equal(got, []journal.EntryID{"a"}) {
		t.Errorf("archived by photos: %v", got)
	}
	if left, _ := restored.Entry("c"); left.ArchivedUntil.IsZero() || left.Archiving != "" {
		t.Errorf("a file left archived: %+v", left)
	}
	if err := built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.Archiving, Entry: "photos", Archiving: "maybe"}}}); err == nil {
		t.Error("an unknown choice was applied")
	}
}
