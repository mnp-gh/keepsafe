package vault

import (
	"bytes"
	"context"
	"obsignet/internal/content/contenttest"
	"obsignet/internal/keys/keystest"
	"strings"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// sealedIn lists the format of each object in store.
func sealedIn(t *testing.T, store storage.Store) (formats []byte) {
	t.Helper()
	objects, err := store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range objects {
		first, err := store.Get(t.Context(), object.Ref, 0, 1)
		if err != nil {
			t.Fatal(err)
		}
		formats = append(formats, first[0])
	}
	return formats
}

func TestMigratedDriveIsResealed(t *testing.T) {
	v := newVault(t)
	v.master = keys.MasterKeys{A: v.master.A, Roots: 1}
	v1, _ := keystest.SealKeyCheckV1(v.master.A)
	v.keyChecks = keys.KeyChecks{V1: v1}
	v.writeKeyChecks = func(keys.KeyChecks) error { return nil }
	v.resealPause = 0
	backend := reopenedBackend{&storagetest.Backend{}, make(chan struct{}, 2)}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return backend }
	if err := v.unlock(v.master.A.RecoveryPhrase(), "a"); err != nil {
		t.Fatal(err)
	}
	<-backend.opened

	// A file, and another Version restored from it that shares its Chunks.
	first := v.storeFile(t, "a", "first file")
	restored := first.Restored()
	if err := v.current().drive.Record(t.Context(), journal.Change{Kind: journal.Create, Entry: "b", Name: "b"}, journal.Change{Kind: journal.NewVersion, Entry: "b", Version: &restored}); err != nil {
		t.Fatal(err)
	}
	b := v.browser(t)
	var created struct{ ID string }
	if err := b.call(t, "POST", "/compartments", map[string]any{"name": "Wedding"}, func(r Request) ([]byte, error) { return v.CreateCompartment(t.Context(), r) }, &created); err != nil {
		t.Fatal(err)
	}
	inside := v.current().compartments[0].Drive
	storeIn(t, inside, v.master, "c", "in a Compartment")
	oldChunk := first.Chunks[0].Ref

	phrase, err := v.NewKeyBLocal()
	if err != nil {
		t.Fatal(err)
	}
	words := strings.Fields(phrase)
	if err := v.ConfirmKeyBLocal(map[int]string{1: words[0], 2: words[1], 3: words[2]}); err != nil {
		t.Fatal(err)
	}
	<-backend.opened
	roots, _ := keys.ParseRecoveryPhrases([]byte(v.master.A.RecoveryPhrase() + "\n" + phrase))
	v.master = roots

	deadline := time.Now().Add(10 * time.Second)
	for v.Status().Reseal != "done" {
		if time.Now().After(deadline) {
			t.Fatalf("Reseal = %q", v.Status().Reseal)
		}
		time.Sleep(10 * time.Millisecond)
	}

	v.mu.Lock()
	opened, spaces := v.current().drive, v.current().compartments
	v.mu.Unlock()
	for _, each := range append([]*drive.Drive{opened}, spaces[0].Drive) {
		for _, version := range each.Index.Versions() {
			if version.Outdated() {
				t.Errorf("Version %s still in format 1", version.ID)
			}
			if got, err := content.ReadFrom(content.FromStore(t.Context(), each.Content), roots, version, 0, version.Size); err != nil || len(got) == 0 {
				t.Errorf("Version %s after re-seal: %v", version.ID, err)
			}
		}
		if outdated, err := each.Journal.Outdated(t.Context()); outdated || err != nil {
			t.Errorf("Journal outdated = %v, %v", outdated, err)
		}
	}
	versions := opened.Index.Versions()
	if len(versions) != 2 || versions[0].Chunks[0].Ref != versions[1].Chunks[0].Ref {
		t.Error("the restored Version no longer shares its Chunks")
	}
	if _, err := opened.Content.Get(t.Context(), oldChunk, 0, 1); err != nil {
		t.Errorf("the old Chunk was deleted at once, not left for Cleanup: %v", err)
	}
	_, journalStore := spaces[0].Stores()
	compartmentJournal, _ := backend.Open(t.Context(), journalStore.ID)
	if formats := sealedIn(t, compartmentJournal); bytes.IndexByte(formats, 1) >= 0 {
		t.Errorf("the Compartment's Journal Store still holds format 1: %v", formats)
	}

	v.Lock()
	if err := v.unlock(roots.RecoveryPhrases(), "b"); err != nil {
		t.Fatal(err)
	}
	<-backend.opened
	v.waitOpen(t)
	if v.current().compartments == nil || len(v.current().compartments) != 1 || v.current().compartments[0].Name() != "Wedding" {
		t.Error("the Compartment isn't found with its name after its header was sealed again")
	}
}

// storeIn saves text as entry's only Version in opened.
func storeIn(t *testing.T, opened *drive.Drive, key keys.MasterKeys, entry journal.EntryID, text string) {
	t.Helper()
	version, err := contenttest.Store(context.Background(), opened.Content, key, strings.NewReader(text), int64(len(text)))
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.Record(t.Context(), journal.Change{Kind: journal.Create, Entry: entry, Name: string(entry)}, journal.Change{Kind: journal.NewVersion, Entry: entry, Version: &version}); err != nil {
		t.Fatal(err)
	}
}
