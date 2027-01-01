package index

import (
	"testing"
	"time"

	"obsignet/internal/journal"
)

// The cold tier, Never cold choices, files left cold and when the first
// open was saved survive a Snapshot (#548).
func TestColdSurvivesASnapshot(t *testing.T) {
	built := New()
	at := time.Now()
	changes := []journal.Change{
		{Kind: journal.Create, Entry: "kept", Name: "kept", Folder: true},
		{Kind: journal.Create, Entry: "inner", Parent: "kept", Name: "inner", Folder: true},
		{Kind: journal.Create, Entry: "a", Parent: "inner", Name: "a"},
		{Kind: journal.Create, Entry: "b", Name: "b"},
		{Kind: journal.ColdTier, Months: 6},
		{Kind: journal.Cold, Entry: "kept", Cold: journal.ColdNever},
		{Kind: journal.Cold, Entry: "b", Cold: journal.ColdLeft},
		{Kind: journal.Opened, Entry: "b"},
	}
	if err := built.Apply(journal.Record{Time: at, Changes: changes}); err != nil {
		t.Fatal(err)
	}
	if _, err := built.Fits(journal.Change{Kind: journal.Cold, Entry: "b", Cold: journal.ColdNever}); err == nil {
		t.Error("a file took Never cold")
	}
	snapshot, _ := built.Snapshot()
	restored := New()
	if err := restored.Restore(snapshot); err != nil {
		t.Fatal(err)
	}
	if tier := restored.ColdTier(); tier.Months != 6 || !tier.Since.Equal(at) {
		t.Errorf("tier %+v", tier)
	}
	for id, want := range map[journal.EntryID]bool{"kept": true, "inner": true, "a": true, "b": false} {
		if restored.NeverCold(id) != want {
			t.Errorf("%s Never cold %v", id, !want)
		}
	}
	if b, _ := restored.Entry("b"); !b.LeftCold.Equal(at) || !b.Opened.Equal(at) {
		t.Errorf("b %+v", b)
	}
}
