package index

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"keepsafe/internal/content"
	"keepsafe/internal/journal"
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
		{Kind: journal.NewVersion, Entry: "f", Version: &content.Version{ID: "v", Chunks: []content.Chunk{{ID: "c", Ref: "9"}}}},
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

func TestApplyNewKinds(t *testing.T) {
	index := New()
	added := time.Unix(1_000, 0)
	err := index.Apply(journal.Record{Time: added, Changes: []journal.Change{
		{Kind: journal.Create, Entry: "docs", Name: "Docs", Folder: true},
		{Kind: journal.Create, Entry: "f", Parent: "docs", Name: "a.txt"},
		{Kind: journal.NewVersion, Entry: "f", Version: &content.Version{ID: "v1"}},
		{Kind: journal.NewVersion, Entry: "f", Version: &content.Version{ID: "v2"}},
		{Kind: journal.Expire, Entry: "f", VersionID: "v1"},
		{Kind: journal.Delete, Entry: "f"},
		{Kind: journal.Restore, Entry: "f", Name: "a (2).txt"},
		{Kind: journal.Mirror, Entry: "docs"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	file := index.entries["f"]
	if len(file.Versions) != 1 || file.Versions[0].ID != "v2" || !file.Versions[0].Added.Equal(added) {
		t.Errorf("versions = %+v", file.Versions)
	}
	if !file.Trashed.IsZero() || file.Name != "a (2).txt" || !index.entries["docs"].Mirrored {
		t.Errorf("file = %+v, docs = %+v", file, index.entries["docs"])
	}
	if err := index.Apply(journal.Record{Changes: []journal.Change{{Kind: journal.Unmirror, Entry: "docs"}}}); err != nil || index.entries["docs"].Mirrored {
		t.Errorf("unmirror: %v", err)
	}
}

func TestApplyRefuses(t *testing.T) {
	setup := []journal.Change{
		{Kind: journal.Create, Entry: "a", Name: "A", Folder: true},
		{Kind: journal.Create, Entry: "b", Parent: "a", Name: "B", Folder: true},
		{Kind: journal.Create, Entry: "bin", Name: "Bin", Folder: true},
		{Kind: journal.Delete, Entry: "bin"},
		{Kind: journal.Create, Entry: "f", Name: "f.txt"},
		{Kind: journal.NewVersion, Entry: "f", Version: &content.Version{ID: "v1"}},
		{Kind: journal.Mirror, Entry: "a"},
	}
	for name, change := range map[string]journal.Change{
		"move into itself":           {Kind: journal.Move, Entry: "a", Parent: "a"},
		"move into a descendant":     {Kind: journal.Move, Entry: "a", Parent: "b"},
		"move into the Trash":        {Kind: journal.Move, Entry: "f", Parent: "bin"},
		"move into a file":           {Kind: journal.Move, Entry: "b", Parent: "f"},
		"restore what isn't trashed": {Kind: journal.Restore, Entry: "f"},
		"purge what isn't trashed":   {Kind: journal.Purge, Entry: "f"},
		"expire the newest Version":  {Kind: journal.Expire, Entry: "f", VersionID: "v1"},
		"mirror a file":              {Kind: journal.Mirror, Entry: "f"},
		"mirror inside a mark":       {Kind: journal.Mirror, Entry: "b"},
		"unmirror inside a mark":     {Kind: journal.Unmirror, Entry: "b"},
	} {
		index := New()
		if err := index.Apply(journal.Record{Time: time.Now(), Changes: setup}); err != nil {
			t.Fatal(err)
		}
		if err := index.Fits(change); !errors.Is(err, ErrDoesNotFit) {
			t.Errorf("%s: %v, want ErrDoesNotFit", name, err)
		}
	}
}

func TestApplyRefusesMirroringAboveAMark(t *testing.T) {
	index := New()
	index.Apply(journal.Record{Changes: []journal.Change{
		{Kind: journal.Create, Entry: "a", Folder: true},
		{Kind: journal.Create, Entry: "b", Parent: "a", Folder: true},
		{Kind: journal.Mirror, Entry: "b"},
	}})
	if err := index.Fits(journal.Change{Kind: journal.Mirror, Entry: "a"}); err == nil {
		t.Error("nested mark accepted")
	}
	if err := index.Fits(journal.Change{Kind: journal.Unmirror, Entry: "b"}, journal.Change{Kind: journal.Mirror, Entry: "a"}); err != nil {
		t.Errorf("unmark then mark: %v", err)
	}
}

func TestFitsLeavesTheIndexAlone(t *testing.T) {
	index := New()
	index.Apply(journal.Record{Changes: []journal.Change{
		{Kind: journal.Create, Entry: "f"},
		{Kind: journal.NewVersion, Entry: "f", Version: &content.Version{ID: "v1"}},
		{Kind: journal.NewVersion, Entry: "f", Version: &content.Version{ID: "v2"}},
	}})
	before, _ := index.Snapshot()
	if err := index.Fits(
		journal.Change{Kind: journal.NewVersion, Entry: "f", Version: &content.Version{ID: "v3"}},
		journal.Change{Kind: journal.Expire, Entry: "f", VersionID: "v1"},
		journal.Change{Kind: journal.Delete, Entry: "f"},
		journal.Change{Kind: journal.Purge, Entry: "f"},
	); err != nil {
		t.Fatal(err)
	}
	if after, _ := index.Snapshot(); string(after) != string(before) {
		t.Errorf("Fits changed the Index:\n%s\n%s", before, after)
	}
}

func TestMirroredVersionsCoverTheSubtreeAndTrash(t *testing.T) {
	index := New()
	err := index.Apply(journal.Record{Changes: []journal.Change{
		{Kind: journal.Create, Entry: "photos", Name: "Photos", Folder: true},
		{Kind: journal.Create, Entry: "trip", Parent: "photos", Name: "Trip", Folder: true},
		{Kind: journal.Create, Entry: "a", Parent: "trip", Name: "a.jpg"},
		{Kind: journal.NewVersion, Entry: "a", Version: &content.Version{ID: "a1"}},
		{Kind: journal.NewVersion, Entry: "a", Version: &content.Version{ID: "a2"}},
		{Kind: journal.Create, Entry: "b", Parent: "trip", Name: "b.jpg"},
		{Kind: journal.NewVersion, Entry: "b", Version: &content.Version{ID: "b1"}},
		{Kind: journal.Delete, Entry: "b"},
		{Kind: journal.Create, Entry: "c", Name: "c.txt"},
		{Kind: journal.NewVersion, Entry: "c", Version: &content.Version{ID: "c1"}},
		{Kind: journal.Mirror, Entry: "photos"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, version := range index.MirroredVersions() {
		ids[version.ID] = true
	}
	if len(ids) != 3 || !ids["a1"] || !ids["a2"] || !ids["b1"] {
		t.Errorf("Mirrored Versions = %v, want a1, a2, b1", ids)
	}
}

func TestAskingSurvivesASnapshot(t *testing.T) {
	built := New()
	built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.Create, Entry: "f", Name: "a"}}})
	before, _ := built.Snapshot()
	if built.Asking() != journal.AskAlways || !strings.HasPrefix(string(before), `{"f":`) {
		t.Fatalf("untouched: asking %q, Snapshot %s", built.Asking(), before)
	}
	if err := built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.Ask, Asking: "sometimes"}}}); err == nil {
		t.Error("an unknown way of asking was applied")
	}
	built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.Ask, Asking: journal.AskOptional}}})
	after, _ := built.Snapshot()
	for _, snapshot := range [][]byte{before, after} {
		restored := New()
		if err := restored.Restore(snapshot); err != nil {
			t.Fatal(err)
		}
		want := journal.AskAlways
		if bytes.Equal(snapshot, after) {
			want = journal.AskOptional
		}
		if _, ok := restored.Entry("f"); !ok || restored.Asking() != want {
			t.Errorf("restored %s: asking %q, entry %v", snapshot, restored.Asking(), ok)
		}
	}
}
