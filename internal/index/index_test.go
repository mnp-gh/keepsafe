package index

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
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
		if _, err := index.Fits(change); !errors.Is(err, ErrDoesNotFit) {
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
	if _, err := index.Fits(journal.Change{Kind: journal.Mirror, Entry: "a"}); err == nil {
		t.Error("nested mark accepted")
	}
	if _, err := index.Fits(journal.Change{Kind: journal.Unmirror, Entry: "b"}, journal.Change{Kind: journal.Mirror, Entry: "a"}); err != nil {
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
	if _, err := index.Fits(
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
	if built.Asking() != journal.AskAlways || !strings.HasPrefix(string(before), `{"entries":`) {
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

func TestTotalsFollowChanges(t *testing.T) {
	index := New()
	version := func(id string, size int64) *content.Version { return &content.Version{ID: id, Size: size} }
	apply := func(changes ...journal.Change) {
		t.Helper()
		if err := index.Apply(journal.Record{Time: time.Now(), Changes: changes}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(id journal.EntryID, size, versions int64) {
		t.Helper()
		if got := index.Totals(id); got != (journal.Totals{Size: size, VersionsSize: versions}) {
			t.Errorf("%q: %+v, want %d/%d", id, got, size, versions)
		}
	}

	apply(
		journal.Change{Kind: journal.Create, Entry: "docs", Name: "Docs", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "sub", Parent: "docs", Name: "Sub", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "a", Parent: "sub", Name: "a"},
		journal.Change{Kind: journal.NewVersion, Entry: "a", Version: version("a1", 10)},
		journal.Change{Kind: journal.NewVersion, Entry: "a", Version: version("a2", 4)},
		journal.Change{Kind: journal.Create, Entry: "b", Name: "b"},
		journal.Change{Kind: journal.NewVersion, Entry: "b", Version: version("b1", 100)},
	)
	want("sub", 4, 14)
	want("docs", 4, 14)
	want("", 104, 114)

	apply(journal.Change{Kind: journal.Expire, Entry: "a", VersionID: "a1"})
	want("docs", 4, 4)
	want("", 104, 104)

	apply(journal.Change{Kind: journal.Move, Entry: "b", Parent: "sub"})
	want("sub", 104, 104)
	want("", 104, 104)

	apply(journal.Change{Kind: journal.Delete, Entry: "sub"})
	want("sub", 104, 104)
	want("docs", 0, 0)
	want("", 0, 0)

	apply(journal.Change{Kind: journal.Purge, Entry: "b"})
	want("sub", 4, 4)
	want("", 0, 0)

	apply(journal.Change{Kind: journal.Restore, Entry: "sub"})
	want("docs", 4, 4)
	want("", 4, 4)
}

func TestFitsReturnsTheTotalsEachChangeLeaves(t *testing.T) {
	index := New()
	index.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{
		{Kind: journal.Create, Entry: "docs", Name: "Docs", Folder: true},
		{Kind: journal.Create, Entry: "a", Parent: "docs", Name: "a"},
	}})
	totaled, err := index.Fits(
		journal.Change{Kind: journal.NewVersion, Entry: "a", Version: &content.Version{ID: "a1", Size: 7}},
		journal.Change{Kind: journal.Rename, Entry: "a", Name: "b"},
	)
	if err != nil {
		t.Fatal(err)
	}
	seven := journal.Totals{Size: 7, VersionsSize: 7}
	if got := totaled[0].Totals; len(got) != 2 || got["docs"] != seven || got[""] != seven {
		t.Errorf("NewVersion Totals = %v", got)
	}
	if totaled[1].Totals != nil {
		t.Errorf("Rename Totals = %v", totaled[1].Totals)
	}
	if index.Totals("") != (journal.Totals{}) {
		t.Error("Fits changed the Index")
	}
}

func TestTotalsInARecordAreTrusted(t *testing.T) {
	index := New()
	index.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{
		{Kind: journal.Create, Entry: "docs", Name: "Docs", Folder: true},
		{Kind: journal.Create, Entry: "a", Parent: "docs", Name: "a"},
		{Kind: journal.NewVersion, Entry: "a", Version: &content.Version{ID: "a1", Size: 7}, Totals: map[journal.EntryID]journal.Totals{
			"docs": {Size: 70, VersionsSize: 71}, "": {Size: 80, VersionsSize: 81},
		}},
	}})
	if index.Totals("docs") != (journal.Totals{Size: 70, VersionsSize: 71}) || index.Totals("") != (journal.Totals{Size: 80, VersionsSize: 81}) {
		t.Errorf("docs %+v, root %+v", index.Totals("docs"), index.Totals(""))
	}
}

func TestASnapshotFromBeforeTotalsIsTotaled(t *testing.T) {
	legacy := `{"docs":{"id":"docs","name":"Docs","folder":true},` +
		`"a":{"id":"a","parent":"docs","name":"a","versions":[{"id":"a1","size":3,"chunks":null,"wrapped_key":null,"added":"2026-01-01T00:00:00Z"},{"id":"a2","size":5,"chunks":null,"wrapped_key":null,"added":"2026-01-02T00:00:00Z"}]},` +
		`"gone":{"id":"gone","name":"gone","trashed":"2026-01-03T00:00:00Z","versions":[{"id":"g1","size":9,"chunks":null,"wrapped_key":null,"added":"2026-01-01T00:00:00Z"}]}}`
	restored := New()
	if err := restored.Restore([]byte(legacy)); err != nil {
		t.Fatal(err)
	}
	if restored.Totals("docs") != (journal.Totals{Size: 5, VersionsSize: 8}) || restored.Totals("") != (journal.Totals{Size: 5, VersionsSize: 8}) {
		t.Errorf("docs %+v, root %+v", restored.Totals("docs"), restored.Totals(""))
	}

	again := New()
	snapshot, _ := restored.Snapshot()
	again.Restore(snapshot)
	if again.Totals("docs") != restored.Totals("docs") || again.Totals("") != restored.Totals("") {
		t.Errorf("after a round trip: docs %+v, root %+v", again.Totals("docs"), again.Totals(""))
	}
}

func TestResealReachesEveryVersionSharingChunks(t *testing.T) {
	index := New()
	old := content.Version{ID: "v1", Size: 5, WrappedKey: []byte{1}, Chunks: []content.Chunk{{ID: "c1", Ref: "r1"}}}
	restored := old.Shared("v2")
	index.Apply(journal.Record{Changes: []journal.Change{
		{Kind: journal.Create, Entry: "a", Name: "a"},
		{Kind: journal.NewVersion, Entry: "a", Version: &old},
		{Kind: journal.Create, Entry: "b", Name: "b"},
		{Kind: journal.NewVersion, Entry: "b", Version: &restored},
	}})
	before := index.Totals("")
	resealed := old
	resealed.WrappedKey, resealed.Chunks = []byte{2}, []content.Chunk{{ID: "c2", Ref: "r2"}}
	reseal := journal.Change{Kind: journal.Reseal, Version: &resealed}

	if _, err := index.Fits(reseal); err != nil {
		t.Fatal(err)
	}
	if index.entries["a"].Versions[0].Chunks[0].Ref != "r1" {
		t.Error("Fits changed the Index")
	}
	if err := index.Apply(journal.Record{Changes: []journal.Change{reseal}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []journal.EntryID{"a", "b"} {
		if got := index.entries[id].Versions[0]; got.Chunks[0].Ref != "r2" || got.WrappedKey[0] != 2 || got.ID == "" {
			t.Errorf("%s = %+v", id, got)
		}
	}
	if index.entries["b"].Versions[0].ID != "v2" || index.Totals("") != before {
		t.Error("the Version's ID or the Totals changed")
	}
	gone := content.Version{ID: "gone"}
	if _, err := index.Fits(journal.Change{Kind: journal.Reseal, Version: &gone}); !errors.Is(err, ErrDoesNotFit) {
		t.Errorf("re-sealing a Version no longer there = %v", err)
	}
}

func TestAThumbnailReachesEveryVersionSharingChunks(t *testing.T) {
	index := New()
	old := content.Version{ID: "v1", Size: 5, WrappedKey: []byte{1}, Chunks: []content.Chunk{{ID: "c1", Ref: "r1"}}}
	restored := old.Shared("v2")
	index.Apply(journal.Record{Changes: []journal.Change{
		{Kind: journal.Create, Entry: "a", Name: "a"},
		{Kind: journal.NewVersion, Entry: "a", Version: &old},
		{Kind: journal.Create, Entry: "b", Name: "b"},
		{Kind: journal.NewVersion, Entry: "b", Version: &restored},
	}})
	with := old
	with.Thumbnail = &content.Chunk{ID: "t", Ref: "rt"}
	added := journal.Change{Kind: journal.Thumbnail, Version: &with}
	if _, err := index.Fits(added); err != nil || index.entries["a"].Versions[0].Thumbnail != nil {
		t.Fatalf("Fits = %v, or it changed the Index", err)
	}
	if err := index.Apply(journal.Record{Changes: []journal.Change{added}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []journal.EntryID{"a", "b"} {
		if got := index.entries[id].Versions[0]; got.Thumbnail == nil || got.Thumbnail.Ref != "rt" || got.Chunks[0].Ref != "r1" {
			t.Errorf("%s = %+v", id, got)
		}
	}
	none := old
	if _, err := index.Fits(journal.Change{Kind: journal.Thumbnail, Version: &none}); !errors.Is(err, ErrDoesNotFit) {
		t.Errorf("a Thumbnail Change without one = %v", err)
	}
}

// Relocate makes every object whole at its new ref, as `obsignet restore`
// copies them back from the Mirror whole, Places or not (#356).
func TestRelocateMakesChunksWhole(t *testing.T) {
	index := New()
	placed := content.Chunk{ID: "c", Scheme: &content.Scheme{Data: 4, Parity: 2}, Places: []content.Place{{Account: "a", Ref: "x"}}}
	thumbnail := content.Chunk{ID: "t", Ref: "old"}
	err := index.Apply(journal.Record{Changes: []journal.Change{
		{Kind: journal.Create, Entry: "f", Name: "a.jpg"},
		{Kind: journal.NewVersion, Entry: "f", Version: &content.Version{ID: "v", Chunks: []content.Chunk{placed}, Thumbnail: &thumbnail}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	index.Relocate(func(chunk content.Chunk) content.Chunk {
		chunk.Ref, chunk.Scheme, chunk.Places = "new-"+chunk.ID, nil, nil
		return chunk
	})
	version := index.entries["f"].Versions[0]
	if chunk := version.Chunks[0]; chunk.Ref != "new-c" || chunk.Placed() || chunk.Places != nil {
		t.Errorf("Chunk after Relocate: %+v", chunk)
	}
	if version.Thumbnail.Ref != "new-t" {
		t.Errorf("thumbnail after Relocate: %+v", version.Thumbnail)
	}
}

func TestSchemeSurvivesASnapshot(t *testing.T) {
	built := New()
	if built.Scheme() != nil {
		t.Fatal("a new Index has a scheme")
	}
	if err := built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.Protect}}}); err == nil {
		t.Error("a Protect Change without a scheme was applied")
	}
	built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.Protect, Scheme: &content.Scheme{Data: 6, Parity: 3}}}})
	snapshot, _ := built.Snapshot()
	restored := New()
	if err := restored.Restore(snapshot); err != nil {
		t.Fatal(err)
	}
	if got := restored.Scheme(); got == nil || *got != (content.Scheme{Data: 6, Parity: 3}) {
		t.Errorf("restored scheme %v", got)
	}
}

// Converting, and when One copy was left, survive a Snapshot (#626).
func TestConvertingSurvivesASnapshot(t *testing.T) {
	built, left := New(), time.Now().UTC().Truncate(time.Second)
	for _, change := range []journal.Change{
		{Kind: journal.Protect, Scheme: &content.Scheme{Copies: 1}},
		{Kind: journal.Protect, Scheme: &content.Scheme{Data: 4, Parity: 2}, Convert: true},
	} {
		if err := built.Apply(journal.Record{Time: left, Changes: []journal.Change{change}}); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, _ := built.Snapshot()
	restored := New()
	if err := restored.Restore(snapshot); err != nil {
		t.Fatal(err)
	}
	if !restored.Converting() || !restored.OneCopyUntil().Equal(left) {
		t.Errorf("converting %v, One copy until %v", restored.Converting(), restored.OneCopyUntil())
	}
	restored.Apply(journal.Record{Time: left.Add(time.Hour), Changes: []journal.Change{{Kind: journal.Protect, Scheme: &content.Scheme{Data: 4, Parity: 2}}}})
	if restored.Converting() || !restored.OneCopyUntil().Equal(left) {
		t.Errorf("stopped: converting %v, One copy until %v", restored.Converting(), restored.OneCopyUntil())
	}
}

func TestKeepIsAFoldersOwn(t *testing.T) {
	built := New()
	apply := func(changes ...journal.Change) error {
		return built.Apply(journal.Record{Time: time.Now(), Changes: changes})
	}
	apply(journal.Change{Kind: journal.Create, Entry: "d", Name: "d", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "e", Parent: "d", Name: "e", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "f", Parent: "e", Name: "f"})
	if err := apply(journal.Change{Kind: journal.Keep, Entry: "f", Keep: journal.KeepOneCopy}); err == nil {
		t.Error("a file chose how it is kept")
	}
	if err := apply(journal.Change{Kind: journal.Keep, Entry: "d", Keep: "twice"}); err == nil {
		t.Error("an unknown way was applied")
	}
	if err := apply(journal.Change{Kind: journal.Keep, Entry: "d", Keep: journal.KeepOneCopy}); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := built.Snapshot()
	restored := New()
	restored.Restore(snapshot)
	if restored.KeptAs("e") != journal.KeepOneCopy || restored.KeptAs("") != "" {
		t.Errorf("KeptAs e = %q", restored.KeptAs("e"))
	}
}

// The repair pass's Replace gives every Version sharing a Chunk its new
// places, and a Chunk no Version has is refused (#362).
func TestReplaceAChunk(t *testing.T) {
	built := New()
	old := content.Chunk{ID: "c", Size: 10, Scheme: &content.Scheme{Copies: 1}, Places: []content.Place{{Account: "", Ref: "1"}}}
	version := content.Version{ID: "v", Chunks: []content.Chunk{old}}
	if err := built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{
		{Kind: journal.Create, Entry: "f", Name: "f"}, {Kind: journal.NewVersion, Entry: "f", Version: &version},
		{Kind: journal.Create, Entry: "g", Name: "g"}, {Kind: journal.NewVersion, Entry: "g", Version: &version},
	}}); err != nil {
		t.Fatal(err)
	}
	moved := old
	moved.Places = []content.Place{{Account: "a", Ref: "2"}}
	if _, err := built.Fits(journal.Change{Kind: journal.Replace, Chunk: &content.Chunk{ID: "other", Size: 10}}); err == nil {
		t.Error("replaced a Chunk no Version has")
	}
	trial, err := built.Fits(journal.Change{Kind: journal.Replace, Chunk: &moved})
	if err != nil {
		t.Fatal(err)
	}
	if entry, _ := built.Entry("f"); entry.Versions[0].Chunks[0].Places[0].Account != "" {
		t.Error("Fits changed the Index")
	}
	built.Apply(journal.Record{Time: time.Now(), Changes: trial})
	for _, id := range []journal.EntryID{"f", "g"} {
		if entry, _ := built.Entry(id); entry.Versions[0].Chunks[0].Places[0].Account != "a" {
			t.Errorf("%s: %+v", id, entry.Versions[0].Chunks[0])
		}
	}
}

func TestRemovedAccountsSurviveASnapshot(t *testing.T) {
	built := New()
	remove := func(account string) error {
		return built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.RemoveAccount, Account: account}}})
	}
	if remove("b") != nil || remove("a") != nil || remove("a") == nil || remove("") != nil {
		t.Fatal("removing b, a, a again, then Telegram")
	}
	snapshot, _ := built.Snapshot()
	restored := New()
	restored.Restore(snapshot)
	if got := restored.Removed(); !slices.Equal(got, []string{"", "a", "b"}) {
		t.Errorf("removed %v", got)
	}
}

func TestLimitsSurviveASnapshot(t *testing.T) {
	built := New()
	limit := func(account string, bytes int64) error {
		return built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.Limit, Account: account, Bytes: bytes}}})
	}
	if limit("a", 5<<30) != nil || limit("b", 1<<30) != nil || limit("b", 0) != nil || limit("c", -1) == nil {
		t.Fatal("limiting a, b, b to none, then c below 0")
	}
	snapshot, _ := built.Snapshot()
	restored := New()
	restored.Restore(snapshot)
	if got := restored.Limits(); len(got) != 1 || got["a"] != 5<<30 {
		t.Errorf("limits %v", got)
	}
}

// A Compartment's accounts recorded before Telegram could be left out
// include it; those recorded since are as listed, and survive a Snapshot
// (#543).
func TestChosenAccountsFromBeforeIncludeTelegram(t *testing.T) {
	built := New()
	choose := func(kind journal.Kind, accounts ...string) []string {
		t.Helper()
		if err := built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: kind, Accounts: accounts}}}); err != nil {
			t.Fatal(err)
		}
		return built.Chosen()
	}
	if got := choose(journal.UseAccounts, "b", "a"); !slices.Equal(got, []string{"", "a", "b"}) {
		t.Errorf("from before: %q", got)
	}
	if got := choose(journal.UseAccounts); got != nil {
		t.Errorf("every account, from before: %q", got)
	}
	if got := choose(journal.CompartmentAccounts, "b", "a"); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("since: %q", got)
	}
	snapshot, _ := built.Snapshot()
	restored := New()
	restored.Restore(snapshot)
	if got := restored.Chosen(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("restored: %q", got)
	}
	if err := built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.MirrorTarget, Archive: true}}}); err != nil {
		t.Fatal(err)
	}
	snapshot, _ = built.Snapshot()
	restored = New()
	restored.Restore(snapshot)
	if !restored.MirrorToArchive() {
		t.Error("the Mirror's target isn't kept")
	}
}

// Stored on shows a file's current Version, and every Version a folder's
// files keep, out of the Trash (#470).
func TestStoredVersions(t *testing.T) {
	index := New()
	version := func(id string) *content.Version { return &content.Version{ID: id} }
	index.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{
		{Kind: journal.Create, Entry: "docs", Name: "Docs", Folder: true},
		{Kind: journal.Create, Entry: "sub", Parent: "docs", Name: "Sub", Folder: true},
		{Kind: journal.Create, Entry: "a", Parent: "sub", Name: "a"},
		{Kind: journal.NewVersion, Entry: "a", Version: version("a1")},
		{Kind: journal.NewVersion, Entry: "a", Version: version("a2")},
		{Kind: journal.Create, Entry: "b", Parent: "docs", Name: "b"},
		{Kind: journal.NewVersion, Entry: "b", Version: version("b1")},
		{Kind: journal.Delete, Entry: "b"},
	}})
	ids := func(id journal.EntryID) []string {
		var got []string
		for _, version := range index.StoredVersions(id) {
			got = append(got, version.ID)
		}
		slices.Sort(got)
		return got
	}
	if got := ids("a"); !slices.Equal(got, []string{"a2"}) {
		t.Errorf("file: %v", got)
	}
	if got := ids("docs"); !slices.Equal(got, []string{"a1", "a2"}) {
		t.Errorf("folder: %v", got)
	}
	if got := ids("nothing"); got != nil {
		t.Errorf("missing: %v", got)
	}
}

// Where One copy files go follows the nearest folder that chose, and old
// one-copy-where Changes read as ticked accounts (#482, #550).
func TestOneCopyWhereFollowsItsFolder(t *testing.T) {
	index := New()
	apply := func(changes ...journal.Change) error {
		return index.Apply(journal.Record{Time: time.Now(), Changes: changes})
	}
	where := func(id journal.EntryID) string {
		accounts, spread := index.OneCopyWhere(id)
		return fmt.Sprint(accounts, spread)
	}
	if err := apply(
		journal.Change{Kind: journal.Create, Entry: "top", Name: "Top", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "sub", Parent: "top", Name: "Sub", Folder: true},
	); err != nil {
		t.Fatal(err)
	}
	if got := where("sub"); got != "[] false" {
		t.Errorf("nothing chosen: %s", got)
	}
	for _, c := range []struct {
		change journal.Change
		want   string
	}{
		{journal.Change{Kind: journal.OneCopyWhere, Entry: "top", Where: journal.WhereAccount + "gdrive-3"}, "[gdrive-3] false"},
		{journal.Change{Kind: journal.OneCopyWhere, Entry: "sub", Where: journal.WhereSpread}, "[] true"},
		{journal.Change{Kind: journal.OneCopyWhere, Entry: "sub", Where: journal.WhereAccount}, "[] false"},
		{journal.Change{Kind: journal.OneCopyWhere, Entry: "sub"}, "[gdrive-3] false"},
		{journal.Change{Kind: journal.OneCopyAccounts, Entry: "sub", Where: journal.WhereSpread, Accounts: []string{"p2", "", "p1"}}, "[ p1 p2] true"},
		{journal.Change{Kind: journal.OneCopyAccounts, Entry: "sub", Where: journal.WhereOrder}, "[] false"},
	} {
		if err := apply(c.change); err != nil {
			t.Fatal(err)
		}
		if got := where("sub"); got != c.want {
			t.Errorf("after %+v: %s, want %s", c.change, got, c.want)
		}
	}
	if err := apply(journal.Change{Kind: journal.OneCopyAccounts, Entry: "sub", Where: journal.WhereSpread, Accounts: []string{"p1"}}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := index.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	index = New()
	if err := index.Restore(snapshot); err != nil || where("sub") != "[p1] true" || where("top") != "[gdrive-3] false" {
		t.Errorf("across a Snapshot: %v, %s, %s", err, where("sub"), where("top"))
	}
	for _, change := range []journal.Change{
		{Kind: journal.OneCopyWhere, Entry: "sub", Where: "somewhere"},
		{Kind: journal.OneCopyAccounts, Entry: "sub"},
		{Kind: journal.OneCopyAccounts, Entry: "sub", Where: journal.WhereAccount + "p1"},
	} {
		if err := apply(change); err == nil {
			t.Errorf("%+v was taken", change)
		}
	}
}

func TestHomeReadsTheOldStoreName(t *testing.T) {
	var home Home
	if err := json.Unmarshal([]byte(`{"name":"j","accounts":["p1"],"telegram":"s1"}`), &home); err != nil {
		t.Fatal(err)
	}
	if home.Name != "j" || !slices.Equal(home.Accounts, []string{"p1"}) || home.Store != "s1" {
		t.Errorf("old JSON read as %+v", home)
	}
	written, err := json.Marshal(home)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), `"store":"s1"`) || strings.Contains(string(written), "telegram") {
		t.Errorf("written as %s", written)
	}
}

// The archive account, Telegram's "" too, survives a Snapshot, and can be
// cleared (#546).
func TestArchiveSurvivesASnapshot(t *testing.T) {
	built := New()
	archive := func(account string, on bool) {
		if err := built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{{Kind: journal.ArchiveAccount, Account: account, Archive: on}}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := built.Archive(); ok {
		t.Fatal("an archive account before any was chosen")
	}
	archive("tg", true)
	archive("", true)
	snapshot, _ := built.Snapshot()
	restored := New()
	restored.Restore(snapshot)
	if account, ok := restored.Archive(); !ok || account != "" {
		t.Errorf("archive %q, %v", account, ok)
	}
	archive("", false)
	if _, ok := built.Archive(); ok {
		t.Error("cleared, still an archive account")
	}
}

// The drive keeps which Compartments have something in the Mirror, and
// which whole, across a Snapshot (#546).
func TestMirroredCompartmentsSurviveASnapshot(t *testing.T) {
	built := New()
	err := built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{
		{Kind: journal.MirrorCompartment, Compartment: "a", Whole: true},
		{Kind: journal.MirrorCompartment, Compartment: "b"},
		{Kind: journal.MirrorCompartment, Compartment: "c"},
		{Kind: journal.UnmirrorCompartment, Compartment: "c"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, _ := built.Snapshot()
	restored := New()
	restored.Restore(snapshot)
	if got := restored.MirroredCompartments(); len(got) != 2 || !got["a"] || got["b"] {
		t.Errorf("mirrored %v", got)
	}
}

// A Compartment's One copy files go as it chose where no folder did (#573).
func TestOneCopyFilesFollowTheCompartment(t *testing.T) {
	index := New()
	apply := func(changes ...journal.Change) error {
		return index.Apply(journal.Record{Time: time.Now(), Changes: changes})
	}
	if err := apply(
		journal.Change{Kind: journal.Create, Entry: "top", Name: "Top", Folder: true},
		journal.Change{Kind: journal.CompartmentAccounts, Accounts: []string{"p1"}, Where: journal.WhereSpread},
	); err != nil {
		t.Fatal(err)
	}
	if _, spread := index.OneCopyWhere(""); !spread {
		t.Error("the Compartment itself: not spread")
	}
	if accounts, spread := index.OneCopyWhere("top"); accounts != nil || !spread {
		t.Errorf("a folder that didn't choose: %v %v", accounts, spread)
	}
	snapshot, err := index.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := New()
	if err := restored.Restore(snapshot); err != nil || !restored.ChosenSpread() {
		t.Errorf("across a Snapshot: %v", err)
	}
	if err := apply(journal.Change{Kind: journal.OneCopyAccounts, Entry: "top", Where: journal.WhereOrder}); err != nil {
		t.Fatal(err)
	}
	if _, spread := index.OneCopyWhere("top"); spread {
		t.Error("a folder that chose the order: spread")
	}
	if err := apply(journal.Change{Kind: journal.CompartmentAccounts, Where: "somewhere"}); err == nil {
		t.Error("an unknown way was taken")
	}
}
