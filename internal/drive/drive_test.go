package drive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/mnp-gh/keepsafe/internal/content"
	"github.com/mnp-gh/keepsafe/internal/journal"
	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/seal"
	"github.com/mnp-gh/keepsafe/internal/storage/storagetest"
)

var ctx = context.Background()

func mustOpen(t *testing.T, backend *storagetest.Backend, key keys.MasterKey) *Drive {
	t.Helper()
	drive, err := Open(ctx, backend, key)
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

func storeFile(t *testing.T, drive *Drive, key keys.MasterKey, id journal.EntryID, name, text string) {
	t.Helper()
	version, err := content.Store(ctx, drive.Content, key, strings.NewReader(text), int64(len(text)))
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
	backend, key := &storagetest.Backend{}, keys.NewMasterKey()
	original := mustOpen(t, backend, key)
	if titles := backend.Titles(); len(titles) != 2 {
		t.Fatalf("channels %v, want the Content and Journal Channels", titles)
	}

	record(t, original, journal.Change{Kind: journal.Create, Entry: "folder", Name: "Pictures", Folder: true})
	storeFile(t, original, key, "a", "a.txt", "first file")
	forceSnapshot(t, original)
	storeFile(t, original, key, "b", "b.txt", "second file")
	record(t, original, journal.Change{Kind: journal.Move, Entry: "b", Parent: "folder"})

	rebuilt := mustOpen(t, backend, mustParse(t, key.RecoveryPhrase()))
	if got, want := snapshotOf(t, rebuilt), snapshotOf(t, original); got != want {
		t.Fatalf("rebuilt Index differs:\n got %s\nwant %s", got, want)
	}
	for _, version := range rebuilt.Index.Versions() {
		if _, err := content.Read(ctx, rebuilt.Content, key, version, 0, version.Size); err != nil {
			t.Errorf("Version %s unreadable after rebuild: %v", version.ID, err)
		}
	}
	if len(rebuilt.Damaged) != 0 {
		t.Errorf("damaged %v", rebuilt.Damaged)
	}
}

func mustParse(t *testing.T, phrase string) keys.MasterKey {
	t.Helper()
	key, err := keys.ParseRecoveryPhrase(phrase)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestTrimmingForgetsAPurgedName(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKey()
	drive := mustOpen(t, backend, key)
	record(t, drive, journal.Change{Kind: journal.Create, Entry: "folder", Folder: true})
	storeFile(t, drive, key, "secret", "tax-return-2026.pdf", "private")
	record(t, drive, journal.Change{Kind: journal.Delete, Entry: "secret"}, journal.Change{Kind: journal.Purge, Entry: "secret"})
	forceSnapshot(t, drive)
	forceSnapshot(t, drive) // the second Snapshot trims everything before the first

	journalChannel := backend.Named(key.JournalChannelTitle())
	for i, plaintext := range openAll(t, key, journalChannel) {
		if bytes.Contains(plaintext, []byte("tax-return-2026.pdf")) {
			t.Errorf("message %d still holds the purged name", i)
		}
	}
	if rebuilt := mustOpen(t, backend, key); snapshotOf(t, rebuilt) != snapshotOf(t, drive) {
		t.Error("Index changed across a trimmed rebuild")
	}
}

// openAll opens every message left in the Journal Channel, walking the
// chain from the oldest, which trimming leaves as a Snapshot. The Contexts
// mirror the stored format in package journal.
func openAll(t *testing.T, key keys.MasterKey, channel *storagetest.Channel) [][]byte {
	t.Helper()
	messages, _ := channel.List(ctx, 0)
	var opened [][]byte
	var sequence uint64
	var hash [32]byte
	for i, message := range messages {
		sealed := channel.Data(message.ID)
		if snapshot, err := seal.OpenBytes(key.JournalKey(), seal.Context("journal-snapshot"), sealed); err == nil {
			sequence = binary.BigEndian.Uint64(snapshot[:8])
			copy(hash[:], snapshot[8:40])
			opened = append(opened, snapshot)
			continue
		}
		if i == 0 {
			t.Fatal("the oldest message left is not a Snapshot")
		}
		sequence++
		record, err := seal.OpenBytes(key.JournalKey(), seal.Context("journal-record", binary.BigEndian.AppendUint64(nil, sequence), hash[:]), sealed)
		if err != nil {
			t.Fatalf("message %d: %v", message.ID, err)
		}
		hash = sha256.Sum256(sealed)
		opened = append(opened, record)
	}
	return opened
}
