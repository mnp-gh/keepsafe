package vault

import (
	"errors"
	"strings"
	"testing"

	"obsignet/internal/accounts"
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
