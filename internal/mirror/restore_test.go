package mirror

import (
	"context"
	"obsignet/internal/content/contenttest"
	"obsignet/internal/storage"
	"strings"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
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
		return Restore(ctx, key, mirror.Named(contentName), mirror.Named(journalName), fresh.Named(contentName), fresh.Named(journalName))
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

func openDrive(ctx context.Context, backend storage.Backend, key keys.MasterKeys, staged []content.Version) (*drive.Drive, error) {
	journalStore, err := backend.Store(ctx, key.JournalStoreName())
	if err != nil {
		return nil, err
	}
	return drive.OpenWithAccounts(ctx, backend, nil, journalStore, key, staged)
}
