package vault

import (
	"errors"
	"io"
	"strings"
	"testing"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// A Koofr account is added once its login works, and a second one with
// the same Koofr email is refused, naming the first (#555).
func TestAddingAKoofrAccount(t *testing.T) {
	v := newVault(t)
	backend := &storagetest.Backend{}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return backend }
	sidecar := &sidecarForTest{}
	v.accountsRunner = &accounts.Runner{Secrets: accounts.Secrets{DataDir: t.TempDir()}, Sidecar: sidecar}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ready", func() bool { return v.Status().Index == "ready" })
	b := v.browser(t)
	add := func(kind, id, email, password string) error {
		return b.call(t, "POST", "/accounts", map[string]string{"type": kind, "id": id, "email": email, "password": password}, func(r Request) ([]byte, error) { return v.AddAccount(t.Context(), r) }, nil)
	}
	if err := add("dropbox", "koofr-1", "me@example.com", "app"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("another type: %v", err)
	}
	if err := add("koofr", "Bad ID", "me@example.com", "app"); !errors.Is(err, ErrAccountID) {
		t.Errorf("a bad ID: %v", err)
	}
	if err := add("koofr", "koofr-1", "me@example.com", "wrong"); !errors.Is(err, ErrAccountLogin) {
		t.Errorf("a wrong password: %v", err)
	}
	if len(v.Status().Accounts) != 1 {
		t.Fatalf("a wrong password saved the account: %+v", v.Status().Accounts)
	}
	if err := add("koofr", "koofr-1", " me@example.com ", "app"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "its Koofr email known", func() bool {
		states := others(v.Status().Accounts)
		return len(states) == 1 && states[0].Type == "koofr" && states[0].Email == "me@example.com"
	})
	sidecar.mu.Lock()
	note := sidecar.notes["koofr-1/obsignet-account.txt"]
	sidecar.mu.Unlock()
	if !strings.Contains(note, "koofr-account: me@example.com") {
		t.Errorf("the note %q", note)
	}
	if err := add("koofr", "koofr-2", "ME@example.com", "app"); !errors.Is(err, ErrSameLogin) || err.Error() != "the Koofr account ME@example.com is already added as koofr-1" {
		t.Errorf("the same Koofr email again: %v", err)
	}
	v.mu.Lock()
	open, kept := v.current().accounts, v.current().files
	v.mu.Unlock()
	if err := sameLogin(open, kept, "drive", "me@example.com"); err != nil {
		t.Errorf("a Google account with the Koofr email refused: %v", err)
	}
}

// The Owner changes a Koofr account's app password once Koofr accepts it.
// A wrong one or too many tries saves nothing; a Guest, an unknown account
// and one with no password are refused (#601).
func TestChangingAnAccountPassword(t *testing.T) {
	v := newVault(t)
	backend := &storagetest.Backend{}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return backend }
	secrets := accounts.Secrets{DataDir: t.TempDir()}
	v.accountsRunner = &accounts.Runner{Listed: []config.Account{{ID: "gdrive", Type: "drive", Secrets: []string{"token"}}}, Secrets: secrets, Sidecar: &sidecarForTest{}}
	if err := secrets.Login("gdrive", []string{"token"}, v.master.BackendKeys(accounts.BackendName("gdrive")), io.Discard, func() (string, error) { return "t", nil }); err != nil {
		t.Fatal(err)
	}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ready", func() bool { return v.Status().Index == "ready" })
	b := v.browser(t)
	if err := b.call(t, "POST", "/accounts", map[string]string{"type": "koofr", "id": "koofr-1", "email": "me@example.com", "password": "app"}, func(r Request) ([]byte, error) { return v.AddAccount(t.Context(), r) }, nil); err != nil {
		t.Fatal(err)
	}
	change := func(b browser, id, password string) error {
		return b.call(t, "PUT", "/accounts/"+id+"/password", map[string]string{"password": password}, func(r Request) ([]byte, error) { return v.ChangeAccountPassword(t.Context(), r, id) }, nil)
	}
	saved := func() string {
		kept, err := secrets.Read("koofr-1", v.master.BackendKeys(accounts.BackendName("koofr-1")))
		if err != nil {
			t.Fatal(err)
		}
		return kept["password"]
	}

	if err := change(b, "koofr-1", "wrong"); !errors.Is(err, ErrAccountLogin) {
		t.Errorf("a wrong password = %v", err)
	}
	if err := change(b, "koofr-1", "busy"); !errors.Is(err, ErrAccountTooManyTries) {
		t.Errorf("too many tries = %v", err)
	}
	if saved() != "app" {
		t.Fatalf("a refused password saved %q", saved())
	}
	album := shareWith(t, v, "Album", "guest@example.com")
	g := v.browserAs(t, "guest@example.com")
	g.in = album
	if err := change(g, "koofr-1", "app-2"); !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest = %v", err)
	}
	if err := change(b, "nope", "app-2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account = %v", err)
	}
	if err := change(b, "gdrive", "app-2"); !errors.Is(err, ErrRefused) {
		t.Errorf("an account with no password = %v", err)
	}
	if err := change(b, "koofr-1", "app-2"); err != nil {
		t.Fatal(err)
	}
	if saved() != "app-2" {
		t.Errorf("sealed %q", saved())
	}
}
