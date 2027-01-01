package vault

import (
	"io"
	"strings"
	"testing"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/content"
	"obsignet/internal/content/contenttest"
	"obsignet/internal/drive"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/mirror"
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
	eventually(t, "the Mirror on the archive account", func() bool {
		status := v.Status()
		return status.Mirror == "up to date" && status.Archived != nil && status.Archived.Files == 1
	})
	v.Lock()

	key := v.master
	survived := &sidecarForTest{stores: map[string]*storagetest.Named{}}
	for _, name := range []string{key.MirrorContentStoreName(), key.MirrorJournalStoreName()} {
		survived.stores["arc/"+name] = lost.stores["arc/"+name]
	}
	open := (&accounts.Runner{Listed: listed, Secrets: secrets, Sidecar: survived}).Start(t.Context(), key)
	open.Refresh(t.Context())
	fresh := &storagetest.Backend{}
	fromContent, fromJournal := open.Stores(key.MirrorContentStoreName()).Store("arc"), open.Stores(key.MirrorJournalStoreName()).Store("arc")
	damaged, compartments, err := mirror.RestoreOnAccounts(t.Context(), key, fromContent, fromJournal, fresh, open, "arc")
	if err != nil || damaged != 0 || compartments != 0 {
		t.Fatalf("damaged %d, compartments %d, %v", damaged, compartments, err)
	}

	home, on, err := drive.JournalHome(t.Context(), fresh, key, open.JournalStores(key.JournalStoreName()))
	if err != nil || len(on) != 2 {
		t.Fatalf("the restored Journal is on %v, %v", on, err)
	}
	restored, err := drive.OpenWithAccounts(t.Context(), fresh, open.Stores(key.ContentStoreName()), home, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := restored.Index.Entry("a")
	got := entry.Versions[0].Version
	if chunk := got.Chunks[0]; chunk.Scheme == nil || chunk.Scheme.Copies != 1 || chunk.Places[0].Account == "arc" {
		t.Errorf("restored Chunk %+v", chunk)
	}
	if plaintext, err := content.ReadFrom(content.FromStore(t.Context(), restored.Content), key, got, 0, got.Size); err != nil || string(plaintext) != text {
		t.Errorf("restored file reads %q, %v", plaintext, err)
	}
	if archive, ok := restored.Index.Archive(); !ok || archive != "arc" {
		t.Errorf("restored archive account %q %v", archive, ok)
	}
}
