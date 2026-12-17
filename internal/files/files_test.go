package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"keepsafe/internal/content"
	"keepsafe/internal/drive"
	"keepsafe/internal/journal"
	"keepsafe/internal/keys"
	"keepsafe/internal/staging"
	"keepsafe/internal/storage/storagetest"
)

type testFiles struct {
	*Files
	key     keys.MasterKey
	backend *storagetest.Backend
	dir     string
}

func newFiles(t *testing.T) *testFiles {
	t.Helper()
	f := &testFiles{key: keys.NewMasterKey(), backend: &storagetest.Backend{}, dir: t.TempDir()}
	f.reopen(t)
	return f
}

// reopen starts a new Unlocked period over the same disk and Storage
// Backend, as after a restart.
func (f *testFiles) reopen(t *testing.T) {
	t.Helper()
	staged, err := staging.Open(f.dir, 1<<30, f.key)
	if err != nil {
		t.Fatal(err)
	}
	var versions []content.Version
	for _, version := range staged.Versions() {
		versions = append(versions, version.Version)
	}
	opened, err := drive.Open(t.Context(), f.backend, f.key, versions)
	if err != nil {
		t.Fatal(err)
	}
	f.Files = New(opened, staged)
}

func (f *testFiles) save(t *testing.T, upload *staging.Upload, err error, text string) journal.EntryID {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := upload.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := upload.Commit(); err != nil {
		t.Fatal(err)
	}
	return upload.Entry()
}

func (f *testFiles) newFile(t *testing.T, parent journal.EntryID, name, text string) journal.EntryID {
	t.Helper()
	upload, err := f.NewFile(f.key, parent, name, int64(len(text)), nil, false, "")
	return f.save(t, upload, err, text)
}

// storeAll Stores everything Staged, as Run does.
func (f *testFiles) storeAll(t *testing.T) {
	t.Helper()
	for _, version := range f.staging.Versions() {
		if err := f.store(t.Context(), version); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *testFiles) records() int { return count(f.backend.Named(f.key.JournalStoreName())) }

func count(store *storagetest.Store) int {
	objects, _ := store.List(context.Background())
	return len(objects)
}

func (f *testFiles) entry(id journal.EntryID) (Entry, bool) {
	for _, entry := range f.Entries() {
		if entry.ID == id {
			return entry, true
		}
	}
	return Entry{}, false
}

func (f *testFiles) read(t *testing.T, id journal.EntryID) string {
	t.Helper()
	entry, _ := f.drive.Index.Entry(id)
	version := entry.Versions[len(entry.Versions)-1].Version
	plaintext, err := content.Read(t.Context(), f.drive.Content, f.key, version, 0, version.Size)
	if err != nil {
		t.Fatal(err)
	}
	return string(plaintext)
}

func TestANewFileIsListedAtOnceAndJournaledOnlyOnceStored(t *testing.T) {
	f := newFiles(t)
	id := f.newFile(t, "", "a.txt", "hello")

	if entry, ok := f.entry(id); !ok || entry.Name != "a.txt" || len(entry.Staged) != 1 || len(entry.Versions) != 0 {
		t.Fatalf("listed while Staged: %+v", entry)
	}
	if f.records() != 0 {
		t.Fatal("a Staged file reached the Journal")
	}

	f.storeAll(t)
	if f.records() != 1 {
		t.Errorf("Storing wrote %d Journal Records, want create and version in one", f.records())
	}
	if entry, _ := f.entry(id); len(entry.Staged) != 0 || len(entry.Versions) != 1 {
		t.Errorf("after Storing: %+v", entry)
	}
	if got := f.read(t, id); got != "hello" {
		t.Errorf("Stored content = %q", got)
	}
	if len(f.staging.Versions()) != 0 {
		t.Error("the Staged copy was kept")
	}
}

func TestRenameMoveAndDeleteOfAnOnlyStagedFileJournalNothing(t *testing.T) {
	f := newFiles(t)
	f.drive.Record(t.Context(), journal.Change{Kind: journal.Create, Entry: "folder", Name: "Docs", Folder: true})
	before := f.records()

	id := f.newFile(t, "", "a.txt", "hello")
	if err := f.Rename(t.Context(), id, "b.txt"); err != nil {
		t.Fatal(err)
	}
	if err := f.Move(t.Context(), id, "folder", ""); err != nil {
		t.Fatal(err)
	}
	if entry, _ := f.entry(id); entry.Name != "b.txt" || entry.Parent != "folder" {
		t.Errorf("after rename and move: %+v", entry)
	}
	gone := f.newFile(t, "", "gone.txt", "bye")
	if err := f.Delete(t.Context(), gone); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.entry(gone); ok || f.records() != before {
		t.Errorf("deleted Staged file listed: %v, Journal Records added: %d", ok, f.records()-before)
	}

	f.storeAll(t)
	if entry, _ := f.drive.Index.Entry(id); entry.Name != "b.txt" || entry.Parent != "folder" {
		t.Errorf("Stored as %+v", entry)
	}
}

func TestDeletingAFileWithAStagedNewestVersionTrashesTheStoredOnes(t *testing.T) {
	f := newFiles(t)
	id := f.newFile(t, "", "a.txt", "one")
	f.storeAll(t)
	upload, err := f.NewVersion(f.key, id, "", 3, nil, false, "")
	f.save(t, upload, err, "two")

	if err := f.Delete(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	entry, _ := f.entry(id)
	if entry.Trashed.IsZero() || len(entry.Versions) != 1 || len(entry.Staged) != 0 || len(f.staging.Versions()) != 0 {
		t.Errorf("after Delete: %+v", entry)
	}
}

func TestARestartMidStoreUploadsOnlyWhatIsMissingAndRecordsOnce(t *testing.T) {
	f := newFiles(t)
	id := f.newFile(t, "", "a.txt", "hello")
	version := f.staging.Versions()[0]
	contentStore := f.backend.Named(f.key.ContentStoreName())

	// Uploaded, and recorded in the Journal, but the Gateway stopped before
	// removing the Staged copy.
	file, _ := f.staging.Chunk(version.ID, 0)
	ref, _ := contentStore.Put(t.Context(), version.Chunks[0].ID, file, version.Chunks[0].Size)
	file.Close()
	f.staging.Uploaded(version.ID, 0, ref)
	stored := f.staging.Versions()[0]
	f.drive.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: id, Name: "a.txt"},
		journal.Change{Kind: journal.NewVersion, Entry: id, Version: &stored.Version})
	f.staging.Close()

	f.reopen(t)
	records, objects := f.records(), count(contentStore)
	f.storeAll(t)
	if f.records() != records || count(contentStore) != objects {
		t.Errorf("after resuming: %d more Records, %d more Chunks", f.records()-records, count(contentStore)-objects)
	}
	if entry, _ := f.drive.Index.Entry(id); len(entry.Versions) != 1 || len(f.staging.Versions()) != 0 {
		t.Errorf("after resuming: %d Versions, %d still Staged", len(entry.Versions), len(f.staging.Versions()))
	}
}

func TestStagedFilesFollowTheirFolder(t *testing.T) {
	f := newFiles(t)
	f.drive.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: "trashed", Name: "Old", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "purged", Name: "Gone", Folder: true})
	inTrash := f.newFile(t, "trashed", "a.txt", "kept")
	inPurged := f.newFile(t, "purged", "b.txt", "lost")
	f.Delete(t.Context(), "trashed")
	f.Delete(t.Context(), "purged")
	f.drive.Purge(t.Context(), "purged")

	f.storeAll(t)
	if entry, ok := f.drive.Index.Entry(inTrash); !ok || entry.Parent != "trashed" {
		t.Errorf("file in a trashed folder: %+v, %v", entry, ok)
	}
	if _, ok := f.entry(inPurged); ok || len(f.staging.Versions()) != 0 {
		t.Error("a file whose folder was Purged was kept")
	}
}

func TestNewFilesGoOnlyIntoFoldersOutsideTheTrash(t *testing.T) {
	f := newFiles(t)
	f.drive.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: "folder", Name: "Docs", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "inner", Parent: "folder", Name: "Inner", Folder: true})
	f.Delete(t.Context(), "folder")
	for _, parent := range []journal.EntryID{"inner", "missing"} {
		if _, err := f.NewFile(f.key, parent, "a.txt", 1, nil, false, ""); !errors.Is(err, ErrNotFolder) {
			t.Errorf("into %s: %v", parent, err)
		}
	}
}

func TestRunStoresOldestFirst(t *testing.T) {
	f := newFiles(t)
	first := f.newFile(t, "", "first", "1")
	second := f.newFile(t, "", "second", "2")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go f.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for len(f.staging.Versions()) > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	a, _ := f.drive.Index.Entry(first)
	b, _ := f.drive.Index.Entry(second)
	if len(a.Versions) != 1 || len(b.Versions) != 1 || a.Versions[0].Added.After(b.Versions[0].Added) {
		t.Errorf("first %+v, second %+v", a.Versions, b.Versions)
	}
}

func TestAVersionThatKeepsFailingIsSetAside(t *testing.T) {
	firstRetry, maxRetry = time.Millisecond, time.Hour
	t.Cleanup(func() { firstRetry, maxRetry = time.Second, 5*time.Minute })
	f := newFiles(t)
	broken := f.newFile(t, "", "broken", "1")
	if err := os.RemoveAll(filepath.Join(f.dir, f.staging.Versions()[0].ID)); err != nil {
		t.Fatal(err)
	}
	fine := f.newFile(t, "", "fine", "2")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go f.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for f.Stuck() != 1 || len(f.staging.Versions()) != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("stuck %d, Staged %d", f.Stuck(), len(f.staging.Versions()))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := f.drive.Index.Entry(fine); !ok {
		t.Error("the Version behind the broken one was not Stored")
	}
	if _, ok := f.drive.Index.Entry(broken); ok {
		t.Error("the broken Version was recorded")
	}
}

func TestNextKeepsAnEntrysVersionsInOrder(t *testing.T) {
	now := time.Now()
	versions := []staging.Version{
		{Version: content.Version{ID: "a1"}, Entry: "a"},
		{Version: content.Version{ID: "a2"}, Entry: "a"},
		{Version: content.Version{ID: "b1"}, Entry: "b"},
	}
	aside := map[string]time.Time{"a1": now.Add(time.Minute)}
	if version, _, ok := next(versions, aside, now); !ok || version.ID != "b1" {
		t.Errorf("next = %q, %v; want b1, past both of a's", version.ID, ok)
	}
	if _, due, ok := next(versions[:2], aside, now); ok || !due.Equal(now.Add(time.Minute)) {
		t.Errorf("only a's: ok %v, due %v", ok, due)
	}
	if version, _, ok := next(versions, aside, now.Add(2*time.Minute)); !ok || version.ID != "a1" {
		t.Errorf("once due: %q, %v", version.ID, ok)
	}
}

func TestChildFindsStoredAndStagedNamesOutsideTheTrash(t *testing.T) {
	f := newFiles(t)
	f.drive.Record(t.Context(), journal.Change{Kind: journal.Create, Entry: "old", Name: "old.txt"})
	f.Delete(t.Context(), "old")
	staged := f.newFile(t, "", "new.txt", "x")

	if entry, ok := f.Child("", "new.txt"); !ok || entry.ID != staged {
		t.Errorf("Staged name: %+v, %v", entry, ok)
	}
	if _, ok := f.Child("", "old.txt"); ok {
		t.Error("found a name in the Trash")
	}
}

func (f *testFiles) newest(t *testing.T, id journal.EntryID) content.Version {
	t.Helper()
	entry, _ := f.drive.Index.Entry(id)
	return entry.Versions[len(entry.Versions)-1].Version
}

func TestIdenticalContentIsStoredOnce(t *testing.T) {
	f := newFiles(t)
	contentStore := f.backend.Named(f.key.ContentStoreName())
	first := f.newFile(t, "", "a.txt", "same bytes")
	f.storeAll(t)
	objects := count(contentStore)

	second := f.newFile(t, "", "b.txt", "same bytes")
	f.storeAll(t)
	if count(contentStore) != objects {
		t.Errorf("uploaded %d Chunks for identical content", count(contentStore)-objects)
	}
	a, b := f.newest(t, first), f.newest(t, second)
	if b.Chunks[0].Ref != a.Chunks[0].Ref || b.SealedAs != a.ID || b.ID == a.ID {
		t.Errorf("not shared: %+v vs %+v", b, a)
	}
	if got := f.read(t, second); got != "same bytes" {
		t.Errorf("read %q", got)
	}

	f.newFile(t, "", "c.txt", "other bytes")
	f.storeAll(t)
	if count(contentStore) != objects+1 {
		t.Error("different content was not uploaded")
	}
}

func TestADuplicateFoundAfterARestartDeletesWhatItUploaded(t *testing.T) {
	f := newFiles(t)
	contentStore := f.backend.Named(f.key.ContentStoreName())
	staged := f.newFile(t, "", "a.txt", "same bytes")
	version := f.staging.Versions()[0]
	file, _ := f.staging.Chunk(version.ID, 0)
	partial, _ := contentStore.Put(t.Context(), version.Chunks[0].ID, file, version.Chunks[0].Size)
	file.Close()
	f.staging.Uploaded(version.ID, 0, partial)

	// Meanwhile the same content was Stored under another file.
	other, err := content.Store(t.Context(), f.drive.Content, f.key, strings.NewReader("same bytes"), 10)
	if err != nil {
		t.Fatal(err)
	}
	f.drive.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: "other", Name: "other.txt"},
		journal.Change{Kind: journal.NewVersion, Entry: "other", Version: &other})

	f.storeAll(t)
	if contentStore.Data(partial) != nil {
		t.Error("the Chunk uploaded before finding the duplicate was kept")
	}
	if got := f.read(t, staged); got != "same bytes" {
		t.Errorf("read %q", got)
	}
}

func TestDamagedVersionsAreNotSharedWith(t *testing.T) {
	f := newFiles(t)
	contentStore := f.backend.Named(f.key.ContentStoreName())
	first := f.newFile(t, "", "a.txt", "same bytes")
	f.storeAll(t)
	f.drive.Damaged = []content.Version{f.newest(t, first)}
	objects := count(contentStore)

	f.newFile(t, "", "b.txt", "same bytes")
	f.storeAll(t)
	if count(contentStore) != objects+1 {
		t.Error("shared Chunks with a Damaged Version")
	}
}
