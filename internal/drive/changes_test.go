package drive

import (
	"obsignet/internal/content/contenttest"
	"strings"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage/storagetest"
)

func change(t *testing.T, drive *Drive, changes ...journal.Change) {
	t.Helper()
	if err := drive.Record(ctx, changes...); err != nil {
		t.Fatal(err)
	}
}

func entry(t *testing.T, drive *Drive, id journal.EntryID) (name string, trashed bool) {
	t.Helper()
	found, ok := drive.Index.Entry(id)
	if !ok {
		t.Fatalf("%s is not in the Index", id)
	}
	return found.Name, !found.Trashed.IsZero()
}

func folder(id journal.EntryID, parent journal.EntryID, name string) journal.Change {
	return journal.Change{Kind: journal.Create, Entry: id, Parent: parent, Name: name, Folder: true}
}

func trash(id journal.EntryID) journal.Change { return journal.Change{Kind: journal.Delete, Entry: id} }

// TestNewKindsSurviveARebuild is #35's own test: restore, expire, mirror and
// unmirror apply, survive a Snapshot, and rebuild to the same Index.
func TestNewKindsSurviveARebuild(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	drive := mustOpen(t, backend, key)
	change(t, drive, folder("folder", "", "Pictures"), folder("inner", "folder", "Inner"))
	storeFile(t, drive, key, "a", "a.txt", "first")
	addVersion(t, drive, key, "a", "second")

	change(t, drive, trash("a"))
	if err := drive.Restore(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := drive.Mirror(ctx, "folder"); err != nil {
		t.Fatal(err)
	}
	forceSnapshot(t, drive)
	if err := drive.Tidy(ctx, time.Now().Add(Retention)); err != nil {
		t.Fatal(err)
	}
	change(t, drive, journal.Change{Kind: journal.Unmirror, Entry: "folder"})

	if found, _ := drive.Index.Entry("a"); len(found.Versions) != 1 {
		t.Errorf("a has %d Versions after Tidy, want the newest only", len(found.Versions))
	}
	if rebuilt := mustOpen(t, backend, key); snapshotOf(t, rebuilt) != snapshotOf(t, drive) {
		t.Errorf("Index changed across a rebuild:\n%s\n%s", snapshotOf(t, rebuilt), snapshotOf(t, drive))
	}
}

func addVersion(t *testing.T, drive *Drive, key keys.MasterKeys, id journal.EntryID, text string) content.Version {
	t.Helper()
	version, err := contenttest.Store(ctx, drive.Content, key, strings.NewReader(text), int64(len(text)))
	if err != nil {
		t.Fatal(err)
	}
	change(t, drive, journal.Change{Kind: journal.NewVersion, Entry: id, Version: &version})
	return version
}

func TestRecordRefusesBeforeTheJournal(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	drive := mustOpen(t, backend, key)
	change(t, drive, folder("a", "", "A"), folder("b", "a", "B"))
	journalStore := backend.Named(key.JournalStoreName())
	before, _ := journalStore.List(ctx)

	if err := drive.Record(ctx, journal.Change{Kind: journal.Move, Entry: "a", Parent: "b"}); err == nil {
		t.Error("moved a folder into its own descendant")
	}
	if after, _ := journalStore.List(ctx); len(after) != len(before) {
		t.Error("a refused Change reached the Journal")
	}
}

func TestRestoreBringsBackTheFolderAndKeepsBothNames(t *testing.T) {
	drive := mustOpen(t, &storagetest.Backend{}, keys.NewMasterKeys())
	change(t, drive,
		folder("docs", "", "Docs"),
		journal.Change{Kind: journal.Create, Entry: "f", Parent: "docs", Name: "report.tar.gz"},
		trash("f"), trash("docs"),
		folder("new-docs", "", "docs"), // the name is taken while the old folder is in the Trash
	)

	if err := drive.Restore(ctx, "f"); err != nil {
		t.Fatal(err)
	}
	if name, trashed := entry(t, drive, "docs"); trashed || name != "Docs (2)" {
		t.Errorf("folder = %q, trashed %v; want it restored as Docs (2)", name, trashed)
	}
	if name, trashed := entry(t, drive, "f"); trashed || name != "report.tar.gz" {
		t.Errorf("file = %q, trashed %v", name, trashed)
	}
}

func TestRestoreVersionSharesChunksUntilNoVersionNeedsThem(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	drive := mustOpen(t, backend, key)
	storeFile(t, drive, key, "f", "f.txt", "original")
	original, _ := drive.Index.Entry("f")
	firstChunk := original.Versions[0].Chunks[0].Ref
	addVersion(t, drive, key, "f", "edited")

	if err := drive.RestoreVersion(ctx, "f", original.Versions[0].ID); err != nil {
		t.Fatal(err)
	}
	contentStore := backend.Named(key.ContentStoreName())
	sent, _ := contentStore.List(ctx)
	if len(sent) != 2 {
		t.Errorf("%d Chunks in Telegram, want 2: restoring must not upload", len(sent))
	}

	// Both earlier Versions Expire, including the original the restore shares Chunks with.
	if err := drive.Tidy(ctx, time.Now().Add(Retention)); err != nil {
		t.Fatal(err)
	}
	if contentStore.Data(firstChunk) == nil {
		t.Fatal("deleted a Chunk the restored Version still uses")
	}
	restored, _ := drive.Index.Entry("f")
	if got, err := content.ReadFrom(content.FromStore(ctx, drive.Content), key, restored.Versions[0].Version, 0, 8); err != nil || string(got) != "original" {
		t.Errorf("restored Version reads %q, %v", got, err)
	}

	change(t, drive, trash("f"))
	if err := drive.Purge(ctx, "f"); err != nil {
		t.Fatal(err)
	}
	if left, _ := contentStore.List(ctx); len(left) != 0 {
		t.Errorf("%d Chunks left after the Purge", len(left))
	}
}

func TestPurgeTakesWhatCameFromInsideAndOnlyFromTheTrash(t *testing.T) {
	drive := mustOpen(t, &storagetest.Backend{}, keys.NewMasterKeys())
	change(t, drive,
		folder("docs", "", "Docs"),
		folder("sub", "docs", "Sub"),
		journal.Change{Kind: journal.Create, Entry: "early", Parent: "sub", Name: "early.txt"},
		journal.Change{Kind: journal.Create, Entry: "kept", Name: "kept.txt"},
	)
	change(t, drive, trash("early")) // sent to the Trash before its folder
	change(t, drive, trash("docs"))

	if err := drive.Purge(ctx, "kept"); err == nil {
		t.Error("Purged an Entry that isn't in the Trash")
	}
	if err := drive.Purge(ctx, "docs"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []journal.EntryID{"docs", "sub", "early"} {
		if _, ok := drive.Index.Entry(id); ok {
			t.Errorf("%s survived its folder's Purge", id)
		}
	}
}

func TestTidyPurgesTheTrashAfterRetention(t *testing.T) {
	drive := mustOpen(t, &storagetest.Backend{}, keys.NewMasterKeys())
	change(t, drive, journal.Change{Kind: journal.Create, Entry: "f", Name: "f.txt"}, trash("f"))

	if err := drive.Tidy(ctx, time.Now().Add(Retention-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok := drive.Index.Entry("f"); !ok {
		t.Fatal("Purged before Retention")
	}
	if err := drive.Tidy(ctx, time.Now().Add(Retention)); err != nil {
		t.Fatal(err)
	}
	if _, ok := drive.Index.Entry("f"); ok {
		t.Error("still in the Trash after Retention")
	}
}

func TestMirrorReplacesMarksInside(t *testing.T) {
	drive := mustOpen(t, &storagetest.Backend{}, keys.NewMasterKeys())
	change(t, drive, folder("a", "", "A"), folder("b", "a", "B"), folder("c", "b", "C"))
	if err := drive.Mirror(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	if err := drive.Mirror(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if c, _ := drive.Index.Entry("c"); c.Mirrored {
		t.Error("inner mark kept under a new outer mark")
	}
	if err := drive.Record(ctx, journal.Change{Kind: journal.Unmirror, Entry: "b"}); err == nil {
		t.Error("unmarked a folder inside a Mirrored Folder")
	}
}

func TestRecordsCarryTheTotalsTheyLeave(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	drive := mustOpen(t, backend, key)
	change(t, drive, folder("folder", "", "Docs"), journal.Change{Kind: journal.Create, Entry: "a", Parent: "folder", Name: "a.txt"})
	forceSnapshot(t, drive)
	forceSnapshot(t, drive) // trims what came before the first, so openAll starts at a Snapshot
	addVersion(t, drive, key, "a", "hello")

	records := openAll(t, key, backend.Named(key.JournalStoreName()))
	newest := string(records[len(records)-1])
	if !strings.Contains(newest, `"totals":{"":{"size":5,"versions_size":5},"folder":{"size":5,"versions_size":5}}`) {
		t.Errorf("newest Record: %s", newest)
	}
	rebuilt := mustOpen(t, backend, key)
	if got := rebuilt.Index.Totals("folder"); got != (journal.Totals{Size: 5, VersionsSize: 5}) {
		t.Errorf("rebuilt docs: %+v", got)
	}
}

// TestRestoreEachInOneAppend restores what it can in one Journal append:
// a shared trashed folder once, two same-named files each a name of its own,
// and an Entry not in the Trash refused on its own (#287).
func TestRestoreEachInOneAppend(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	drive := mustOpen(t, backend, key)
	change(t, drive,
		folder("docs", "", "Docs"),
		journal.Change{Kind: journal.Create, Entry: "a", Parent: "docs", Name: "a.txt"},
		journal.Change{Kind: journal.Create, Entry: "b", Parent: "docs", Name: "b.txt"},
		journal.Change{Kind: journal.Create, Entry: "x", Parent: "", Name: "same.txt"},
		trash("a"), trash("b"), trash("docs"), trash("x"),
		journal.Change{Kind: journal.Create, Entry: "y", Parent: "", Name: "other.txt"},
		journal.Change{Kind: journal.Rename, Entry: "y", Name: "same.txt"},
		trash("y"),
		folder("here", "", "Here"),
	)
	journalStore := backend.Named(key.JournalStoreName())
	before, _ := journalStore.List(ctx)

	failed, err := drive.RestoreEach(ctx, []journal.EntryID{"a", "b", "x", "y", "here", "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := journalStore.List(ctx); len(after) != len(before)+1 {
		t.Errorf("%d Journal appends, want 1", len(after)-len(before))
	}
	if len(failed) != 2 || failed["here"] == nil || failed["gone"] != ErrNotFound {
		t.Errorf("failed = %v, want here (not in the Trash) and gone", failed)
	}
	for _, id := range []journal.EntryID{"docs", "a", "b", "x", "y"} {
		if _, trashed := entry(t, drive, id); trashed {
			t.Errorf("%s still in the Trash", id)
		}
	}
	if x, _ := entry(t, drive, "x"); x != "same.txt" {
		t.Errorf("x = %q", x)
	}
	if y, _ := entry(t, drive, "y"); y != "same (2).txt" {
		t.Errorf("y = %q, want same (2).txt beside x", y)
	}
}
