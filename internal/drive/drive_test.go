package drive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"obsignet/internal/content/contenttest"
	"obsignet/internal/storage"
	"strings"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/seal"
	"obsignet/internal/storage/storagetest"
)

var ctx = context.Background()

func mustOpen(t *testing.T, backend *storagetest.Backend, key keys.MasterKeys) *Drive {
	t.Helper()
	drive, err := openDrive(ctx, backend, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	return drive
}

func record(t *testing.T, drive *Drive, changes ...journal.Change) {
	t.Helper()
	if err := drive.Journal.Append(ctx, changes...); err != nil {
		t.Fatal(err)
	}
}

func storeFile(t *testing.T, drive *Drive, key keys.MasterKeys, id journal.EntryID, name, text string) {
	t.Helper()
	version, err := contenttest.Store(ctx, drive.Content, key, strings.NewReader(text), int64(len(text)))
	if err != nil {
		t.Fatal(err)
	}
	record(t, drive,
		journal.Change{Kind: journal.Create, Entry: id, Name: name},
		journal.Change{Kind: journal.NewVersion, Entry: id, Version: &version})
}

func snapshotOf(t *testing.T, drive *Drive) string {
	t.Helper()
	snapshot, err := drive.Index.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return string(snapshot)
}

// forceSnapshot fills the Journal with enough Changes to take a Snapshot.
func forceSnapshot(t *testing.T, drive *Drive) {
	t.Helper()
	renames := make([]journal.Change, journal.SnapshotChanges)
	for i := range renames {
		renames[i] = journal.Change{Kind: journal.Rename, Entry: "folder", Name: "Photos"}
	}
	record(t, drive, renames...)
}

// TestIndexRebuildsOnAnEmptyDisk is M3's own test: with only the Recovery
// Phrase and the Storage Account, the Index comes back exactly, and the
// content is readable.
func TestIndexRebuildsOnAnEmptyDisk(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	original := mustOpen(t, backend, key)
	if titles := backend.Names(); len(titles) != 2 {
		t.Fatalf("Stores %v, want the Content and Journal Stores", titles)
	}

	record(t, original, journal.Change{Kind: journal.Create, Entry: "folder", Name: "Pictures", Folder: true})
	storeFile(t, original, key, "a", "a.txt", "first file")
	forceSnapshot(t, original)
	storeFile(t, original, key, "b", "b.txt", "second file")
	record(t, original, journal.Change{Kind: journal.Move, Entry: "b", Parent: "folder"})

	rebuilt := mustOpen(t, backend, mustParse(t, key.RecoveryPhrases()))
	if got, want := snapshotOf(t, rebuilt), snapshotOf(t, original); got != want {
		t.Fatalf("rebuilt Index differs:\n got %s\nwant %s", got, want)
	}
	for _, version := range rebuilt.Index.Versions() {
		if _, err := content.ReadFrom(content.FromStore(ctx, rebuilt.Content), key, version, 0, version.Size); err != nil {
			t.Errorf("Version %s unreadable after rebuild: %v", version.ID, err)
		}
	}
	if err := rebuilt.Check(ctx); err != nil || len(rebuilt.Damaged()) != 0 {
		t.Errorf("damaged %v, %v", rebuilt.Damaged(), err)
	}
}

func mustParse(t *testing.T, phrase string) keys.MasterKeys {
	t.Helper()
	key, err := keys.ParseRecoveryPhrases([]byte(phrase))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestTrimmingForgetsAPurgedName(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	drive := mustOpen(t, backend, key)
	record(t, drive, journal.Change{Kind: journal.Create, Entry: "folder", Folder: true})
	storeFile(t, drive, key, "secret", "tax-return-2026.pdf", "private")
	record(t, drive, journal.Change{Kind: journal.Delete, Entry: "secret"}, journal.Change{Kind: journal.Purge, Entry: "secret"})
	forceSnapshot(t, drive)
	forceSnapshot(t, drive) // the second Snapshot trims everything before the first

	journalStore := backend.Named(key.JournalStoreName())
	for i, plaintext := range openAll(t, key, journalStore) {
		if bytes.Contains(plaintext, []byte("tax-return-2026.pdf")) {
			t.Errorf("object %d still holds the purged name", i)
		}
	}
	if rebuilt := mustOpen(t, backend, key); snapshotOf(t, rebuilt) != snapshotOf(t, drive) {
		t.Error("Index changed across a trimmed rebuild")
	}
}

// openAll opens every object left in the Journal Store, walking the
// chain from the oldest, which trimming leaves as a Snapshot. The Contexts
// mirror the stored format in package journal.
func openAll(t *testing.T, key keys.MasterKeys, store *storagetest.Store) [][]byte {
	t.Helper()
	messages, _ := store.List(ctx)
	var opened [][]byte
	var sequence uint64
	var hash [32]byte
	for i, message := range messages {
		sealed := store.Data(message.Ref)
		if snapshot, err := seal.OpenBytes(key.JournalKeys(), seal.Context("journal-snapshot"), sealed); err == nil {
			sequence = binary.BigEndian.Uint64(snapshot[:8])
			copy(hash[:], snapshot[8:40])
			opened = append(opened, snapshot)
			continue
		}
		if i == 0 {
			t.Fatal("the oldest object left is not a Snapshot")
		}
		sequence++
		record, err := seal.OpenBytes(key.JournalKeys(), seal.Context("journal-record", binary.BigEndian.AppendUint64(nil, sequence), hash[:]), sealed)
		if err != nil {
			t.Fatalf("object %s: %v", message.Ref, err)
		}
		hash = sha256.Sum256(sealed)
		opened = append(opened, record)
	}
	return opened
}

func TestOpenKeepsChunksAStagedVersionUploaded(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	contentStore := backend.Named(key.ContentStoreName())
	contentStore.Now = func() time.Time { return time.Now().Add(-2 * content.OrphanAge) }
	staged, _ := contentStore.Put(ctx, "staged", strings.NewReader("sealed"), 6)
	orphan, _ := contentStore.Put(ctx, "orphan", strings.NewReader("sealed"), 6)

	version := content.Version{ID: "v", Chunks: []content.Chunk{{ID: "staged", Ref: staged}, {ID: "not uploaded yet"}}}
	drive, err := openDrive(ctx, backend, key, []content.Version{version})
	if err == nil {
		err = drive.Check(ctx)
	}
	if err != nil || len(drive.Damaged()) != 0 {
		t.Fatalf("Open: damaged %v, %v", drive.Damaged(), err)
	}
	if contentStore.Data(staged) == nil || contentStore.Data(orphan) != nil {
		t.Errorf("staged kept: %v, orphan deleted: %v", contentStore.Data(staged) != nil, contentStore.Data(orphan) == nil)
	}
}

func openDrive(ctx context.Context, backend storage.Backend, key keys.MasterKeys, staged []content.Version) (*Drive, error) {
	journalStore, err := backend.Store(ctx, key.JournalStoreName())
	if err != nil {
		return nil, err
	}
	return OpenWithAccounts(ctx, backend, nil, journalStore, key, staged)
}
