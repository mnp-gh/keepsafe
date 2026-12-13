package index

import (
	"testing"
	"time"

	"github.com/mnp-gh/keepsafe/internal/content"
	"github.com/mnp-gh/keepsafe/internal/journal"
)

func TestApply(t *testing.T) {
	index := New()
	deletedAt := time.Unix(1_000_000, 0)
	version := &content.Version{ID: "v1", Size: 5}

	err := index.Apply(journal.Record{Time: deletedAt, Changes: []journal.Change{
		{Kind: journal.Create, Entry: "docs", Name: "Docs", Folder: true},
		{Kind: journal.Create, Entry: "f", Parent: "docs", Name: "a.txt"},
		{Kind: journal.NewVersion, Entry: "f", Version: version},
		{Kind: journal.Rename, Entry: "f", Name: "b.txt"},
		{Kind: journal.Move, Entry: "f", Parent: ""},
		{Kind: journal.Delete, Entry: "f"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	file := index.entries["f"]
	if file.Name != "b.txt" || file.Parent != "" || !file.Trashed.Equal(deletedAt) || len(index.Versions()) != 1 {
		t.Errorf("file = %+v", file)
	}

	index.Apply(journal.Record{Changes: []journal.Change{{Kind: journal.Purge, Entry: "f"}}})
	if _, ok := index.entries["f"]; ok || len(index.Versions()) != 0 {
		t.Error("purged Entry still in the Index")
	}
}

func TestApplyRejectsChangesThatDontFitButAppliesTheRest(t *testing.T) {
	index := New()
	err := index.Apply(journal.Record{Changes: []journal.Change{
		{Kind: journal.Rename, Entry: "missing", Name: "x"},
		{Kind: journal.Create, Entry: "folder", Folder: true},
		{Kind: journal.NewVersion, Entry: "folder", Version: &content.Version{}},
		{Kind: journal.Create, Entry: "folder"},
		{Kind: journal.Create, Entry: "ok"},
	}})
	if err == nil {
		t.Error("bad Changes accepted")
	}
	if len(index.entries) != 2 || index.entries["ok"] == nil || len(index.entries["folder"].Versions) != 0 {
		t.Errorf("entries = %v", index.entries)
	}
}

func TestSnapshotRestores(t *testing.T) {
	original := New()
	original.Apply(journal.Record{Changes: []journal.Change{
		{Kind: journal.Create, Entry: "f", Name: "a.txt"},
		{Kind: journal.NewVersion, Entry: "f", Version: &content.Version{ID: "v", Chunks: []content.Chunk{{ID: "c", MessageID: 9}}}},
	}})
	snapshot, err := original.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	restored := New()
	if err := restored.Restore(snapshot); err != nil {
		t.Fatal(err)
	}
	if again, _ := restored.Snapshot(); string(again) != string(snapshot) {
		t.Errorf("restored Index differs:\n%s\n%s", again, snapshot)
	}
}
