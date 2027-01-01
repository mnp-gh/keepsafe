package vault

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"obsignet/internal/accounts"
	"obsignet/internal/compartment"
	"obsignet/internal/config"
	"obsignet/internal/content"
	"obsignet/internal/content/contenttest"
	"obsignet/internal/drive"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/mirror"
	"obsignet/internal/placement"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// With every other account lost, the drive comes back from the Mirror on
// its archive account: its files whole on the accounts, its Journal on the
// Journal Accounts (#546).
func TestRestoringFromTheArchiveAccount(t *testing.T) {
	v := newVault(t)
	backend := reopenedBackend{&storagetest.Backend{}, make(chan struct{}, 2)}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return backend }
	secrets := accounts.Secrets{DataDir: t.TempDir()}
	listed := []config.Account{
		{ID: "ja", Type: "drive", Secrets: []string{"token"}, Journal: true},
		{ID: "jb", Type: "b2", Secrets: []string{"key"}, Journal: true},
		{ID: "arc", Type: "koofr", Secrets: []string{"password"}},
	}
	for _, account := range listed {
		if err := secrets.Login(account.ID, account.Secrets, v.master.BackendKeys(accounts.BackendName(account.ID)), io.Discard, func() (string, error) { return "t", nil }); err != nil {
			t.Fatal(err)
		}
	}
	lost := &sidecarForTest{}
	v.accountsRunner = &accounts.Runner{Listed: listed, Secrets: secrets, Sidecar: lost}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ready", func() bool { return v.Status().Index == "ready" && len(v.Status().Accounts) > 3 })
	b := v.browser(t)
	arc := "arc"
	if err := b.call(t, "PUT", "/archive", map[string]*string{"account": &arc}, func(r Request) ([]byte, error) { return v.SetArchive(t.Context(), r) }, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.call(t, "PUT", "/mirror-target", map[string]bool{"archive": true}, func(r Request) ([]byte, error) { return v.SetMirrorTarget(t.Context(), r) }, nil); err != nil {
		t.Fatal(err)
	}
	text := "in a Mirrored Folder"
	version, err := contenttest.Store(t.Context(), v.current().drive.Content, v.master, strings.NewReader(text), int64(len(text)))
	if err != nil {
		t.Fatal(err)
	}
	err = v.current().drive.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: "photos", Name: "Photos", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "a", Parent: "photos", Name: "a.jpg"},
		journal.Change{Kind: journal.NewVersion, Entry: "a", Version: &version},
		journal.Change{Kind: journal.Mirror, Entry: "photos"})
	if err != nil {
		t.Fatal(err)
	}
	old := b.mkdir(t, "photos", "Old")
	if err := b.call(t, "PUT", "/entries/"+old+"/archive", map[string]any{"archive": true}, func(r Request) ([]byte, error) { return v.SetArchived(t.Context(), r, old) }, nil); err != nil {
		t.Fatal(err)
	}
	archived := b.upload(t, map[string]any{"parent": old, "name": "old.jpg"}, "in an Archive folder").Entry
	if stored := v.waitStored(t, archived, 1); stored[0].Chunks[0].Places[0].Account != "arc" {
		t.Fatalf("the Archive folder's file is on %+v", stored[0].Chunks[0].Places)
	}
	id := shareWith(t, v, "Album", "guest@example.com")
	c := v.browser(t)
	c.in = id
	if err := c.call(t, "PUT", "/settings", map[string]any{"accounts": []string{"jb", placement.Overflow}}, func(r Request) ([]byte, error) { return v.SetSettings(t.Context(), r) }, nil); err != nil {
		t.Fatal(err)
	}
	inside, err := b.uploadInto(t, id, "b.jpg", "in a Compartment")
	if err != nil {
		t.Fatal(err)
	}
	waitIn(t, v.space(id), v.master, inside)
	if err := b.call(t, "PUT", "/compartments/"+id+"/mirror", nil, func(r Request) ([]byte, error) { return v.MirrorCompartment(t.Context(), r, id, true) }, nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the Mirror on the archive account", func() bool {
		status := v.Status()
		return status.Mirror == "up to date" && status.Mirrored != nil && status.Mirrored.Files == 3
	})
	if len(v.current().drive.Index.Homes()) != 1 {
		t.Fatalf("the Compartment's Journal has no home of its own: %v", v.current().drive.Index.Homes())
	}
	v.Lock()

	key := v.master
	survived := &sidecarForTest{stores: map[string]*storagetest.Named{}}
	contentName, journalName := key.CompartmentMirrorStoreNames(id)
	for _, name := range []string{key.ContentStoreName(), key.MirrorContentStoreName(), key.MirrorJournalStoreName(), contentName, journalName} {
		survived.stores["arc/"+name] = lost.stores["arc/"+name]
	}
	open := (&accounts.Runner{Listed: listed, Secrets: secrets, Sidecar: survived}).Start(t.Context(), key)
	open.Refresh(t.Context())
	fresh := &storagetest.Backend{}
	onto := mirror.Onto{Backend: fresh, Accounts: open, From: "arc", Stores: func(_ context.Context, contentName, journalName string) (storage.Store, storage.Store, error) {
		return open.Stores(contentName).Store("arc"), open.Stores(journalName).Store("arc"), nil
	}}
	restored, err := onto.Restore(t.Context(), key)
	if err != nil || restored.Damaged != 0 || restored.Compartments != 1 {
		t.Fatalf("restored %+v, %v", restored, err)
	}

	home, on, err := drive.JournalHome(t.Context(), fresh, key, open.JournalStores(key.JournalStoreName()), false)
	if err != nil || len(on) != 2 {
		t.Fatalf("the restored Journal is on %v, %v", on, err)
	}
	rebuilt, err := drive.OpenWithAccounts(t.Context(), fresh, open.Stores(key.ContentStoreName()), home, "", key, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := rebuilt.Index.Entry("a")
	got := entry.Versions[0].Version
	if chunk := got.Chunks[0]; chunk.Scheme == nil || chunk.Scheme.Copies != 1 || chunk.Places[0].Account == "arc" {
		t.Errorf("restored Chunk %+v", chunk)
	}
	if plaintext, err := content.ReadFrom(content.FromStore(t.Context(), rebuilt.Content), key, got, 0, got.Size); err != nil || string(plaintext) != text {
		t.Errorf("restored file reads %q, %v", plaintext, err)
	}
	oldEntry, _ := rebuilt.Index.Entry(archived)
	oldVersion := oldEntry.Versions[0].Version
	if plaintext, err := content.ReadFrom(content.FromStore(t.Context(), rebuilt.Content), key, oldVersion, 0, oldVersion.Size); err != nil || string(plaintext) != "in an Archive folder" || oldVersion.Chunks[0].Places[0].Account != "arc" {
		t.Errorf("the Archive folder's file reads %q, %v, on %+v", plaintext, err, oldVersion.Chunks[0].Places)
	}
	if archive, ok := rebuilt.Index.Archive(); !ok || archive != "arc" {
		t.Errorf("restored archive account %q %v", archive, ok)
	}
	if homes := rebuilt.Index.Homes(); len(homes) != 0 {
		t.Errorf("the old home of the Compartment's Journal is kept: %v", homes)
	}
	dir := t.TempDir()
	found, _, err := compartment.Find(t.Context(), fresh, key, compartment.Local{
		Dir:      dir,
		Staging:  func(id string) (*staging.Staging, error) { return staging.Open(filepath.Join(dir, id), 1<<30, key) },
		Accounts: open,
		Homes:    rebuilt.Index.Homes(),
	})
	if err != nil || len(found) != 1 || found[0].ID != id || found[0].Name() != "Album" || !found[0].OnAccounts() {
		t.Fatalf("found %v, %v", found, err)
	}
	if guests := found[0].Guests(); len(guests) != 1 || guests[0].Email != "guest@example.com" {
		t.Errorf("restored Guests %v", guests)
	}
	inEntry, _ := found[0].Drive.Index.Entry(inside)
	inVersion := inEntry.Versions[0].Version
	if chunk := inVersion.Chunks[0]; chunk.Places[0].Account != "jb" {
		t.Errorf("the Compartment's Chunk went to %+v, not its chosen account", chunk.Places)
	}
	if plaintext, err := content.ReadFrom(content.FromStore(t.Context(), found[0].Drive.Content), key, inVersion, 0, inVersion.Size); err != nil || string(plaintext) != "in a Compartment" {
		t.Errorf("the Compartment's file reads %q, %v", plaintext, err)
	}
}
