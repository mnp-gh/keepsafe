package mirror

import (
	"context"
	"obsignet/internal/content/contenttest"
	"obsignet/internal/storage"
	"strings"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/storage/storagetest"
)

func TestRestoreIntoANewStorageAccount(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	contentName, journalName := key.ContentStoreName(), key.JournalStoreName()
	lost, mirror, fresh := &storagetest.Backend{}, &storagetest.Backend{}, &storagetest.Backend{}

	old, err := openDrive(ctx, lost, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	store := func(text string) *content.Version {
		version, err := contenttest.Store(ctx, old.Content, key, strings.NewReader(text), int64(len(text)))
		if err != nil {
			t.Fatal(err)
		}
		return &version
	}
	kept := store("in a Mirrored Folder")
	err = old.Record(ctx,
		journal.Change{Kind: journal.Create, Entry: "photos", Name: "Photos", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "a", Parent: "photos", Name: "a.jpg"},
		journal.Change{Kind: journal.NewVersion, Entry: "a", Version: kept},
		journal.Change{Kind: journal.Create, Entry: "b", Name: "b.txt"},
		journal.Change{Kind: journal.NewVersion, Entry: "b", Version: store("only in Telegram")},
		journal.Change{Kind: journal.Mirror, Entry: "photos"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(ctx, old.Content, mirror.Named(contentName), Chunks(old.Content, old.Index.MirroredVersions())); err != nil {
		t.Fatal(err)
	}
	listed, _ := lost.Named(journalName).List(ctx)
	if _, err := Reconcile(ctx, lost.Named(journalName), mirror.Named(journalName), All(listed)); err != nil {
		t.Fatal(err)
	}

	restore := func() (int, error) {
		return Restore(ctx, key.JournalKeys(), DriveState, mirror.Named(contentName), mirror.Named(journalName), func(*index.Index) (Target, error) {
			return OneCopy([]placement.Account{{ID: placement.Overflow, Room: placement.Unlimited}}, func(string) storage.Store { return fresh.Named(contentName) }), nil
		}, fresh.Named(journalName))
	}
	damaged, err := restore()
	if err != nil || damaged != 1 {
		t.Fatalf("damaged %d, %v; want 1", damaged, err)
	}
	restored, err := openDrive(ctx, fresh, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.Check(ctx); err != nil || len(restored.Damaged()) != 1 || len(restored.Index.Entries()) != 3 {
		t.Errorf("restored %d Entries, %d damaged, %v", len(restored.Index.Entries()), len(restored.Damaged()), err)
	}
	entry, _ := restored.Index.Entry("a")
	version := entry.Versions[0].Version
	if text, err := content.ReadFrom(content.FromStore(ctx, restored.Content), key, version, 0, version.Size); err != nil || string(text) != "in a Mirrored Folder" {
		t.Errorf("restored file reads %q, %v", text, err)
	}

	if err := restored.Record(ctx, journal.Change{Kind: journal.Rename, Entry: "a", Name: "c.jpg"}); err != nil {
		t.Fatal(err)
	}
	if _, err := openDrive(ctx, fresh, key, nil); err != nil {
		t.Errorf("the new Journal doesn't continue the chain: %v", err)
	}
	if newest, _ := fresh.Named(journalName).List(ctx); journal.Newest(newest) <= journal.Newest(listed) {
		t.Error("the new Journal is behind the Mirror's, so the Gateway would refuse to reconcile")
	}
	if _, err := restore(); err == nil {
		t.Error("restored over an existing Journal")
	}
}

// A restore from an account puts each Chunk whole on the highest account
// in order with room, as One copy (#546).
func TestRestoreOntoTheAccounts(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	contentName, journalName := key.ContentStoreName(), key.JournalStoreName()
	lost, mirror, fresh := &storagetest.Backend{}, &storagetest.Backend{}, &storagetest.Backend{}
	old, err := openDrive(ctx, lost, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := "in a Mirrored Folder"
	version, err := contenttest.Store(ctx, old.Content, key, strings.NewReader(text), int64(len(text)))
	if err != nil {
		t.Fatal(err)
	}
	err = old.Record(ctx,
		journal.Change{Kind: journal.Create, Entry: "photos", Name: "Photos", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "a", Parent: "photos", Name: "a.jpg"},
		journal.Change{Kind: journal.NewVersion, Entry: "a", Version: &version},
		journal.Change{Kind: journal.Mirror, Entry: "photos"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(ctx, old.Content, mirror.Named(contentName), Chunks(old.Content, old.Index.MirroredVersions())); err != nil {
		t.Fatal(err)
	}
	listed, _ := lost.Named(journalName).List(ctx)
	if _, err := Reconcile(ctx, lost.Named(journalName), mirror.Named(journalName), All(listed)); err != nil {
		t.Fatal(err)
	}
	stores := storagetest.Fixed{"full": &storagetest.Named{}, "roomy": &storagetest.Named{}}
	rooms := []placement.Account{{ID: "full", Room: 1}, {ID: "roomy", Room: 1 << 20}}
	to := func(*index.Index) (Target, error) {
		return OneCopy(rooms, func(id string) storage.Store { return stores[id] }), nil
	}
	if damaged, err := Restore(ctx, key.JournalKeys(), DriveState, mirror.Named(contentName), mirror.Named(journalName), to, fresh.Named(journalName)); err != nil || damaged != 0 {
		t.Fatalf("damaged %d, %v", damaged, err)
	}
	journalStore, _ := fresh.Store(ctx, journalName)
	restored, err := drive.OpenWithAccounts(ctx, fresh, stores, journalStore, "", key, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := restored.Index.Entry("a")
	got := entry.Versions[0].Version
	if chunk := got.Chunks[0]; chunk.Scheme == nil || chunk.Scheme.Copies != 1 || len(chunk.Places) != 1 || chunk.Places[0].Account != "roomy" {
		t.Errorf("restored Chunk %+v", chunk)
	}
	if plaintext, err := content.ReadFrom(content.FromStore(ctx, restored.Content), key, got, 0, got.Size); err != nil || string(plaintext) != text {
		t.Errorf("restored file reads %q, %v", plaintext, err)
	}
}

func openDrive(ctx context.Context, backend storage.Backend, key keys.MasterKeys, staged []content.Version) (*drive.Drive, error) {
	journalStore, err := backend.Store(ctx, key.JournalStoreName())
	if err != nil {
		return nil, err
	}
	return drive.OpenWithAccounts(ctx, backend, nil, journalStore, "", key, staged)
}
