package rclone

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"keepsafe/internal/keys"
)

func answers(values ...string) func() (string, error) {
	return func() (string, error) {
		if len(values) == 0 {
			return "", io.EOF
		}
		value := values[0]
		values = values[1:]
		return value, nil
	}
}

func TestSecretsLoginReadKeep(t *testing.T) {
	roots := keys.NewMasterKeys()
	key := roots.BackendKeys(BackendName("b2-free"))
	secrets := Secrets{DataDir: t.TempDir()}
	if _, err := secrets.Read("b2-free", key); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("Read before login = %v", err)
	}
	var out strings.Builder
	if err := secrets.Login("b2-free", []string{"account", "key"}, key, &out, answers(" acc \n", "k1")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "account for b2-free: ") || !strings.Contains(out.String(), "key for b2-free: ") {
		t.Errorf("prompts %q", out.String())
	}
	sealed, _ := os.ReadFile(filepath.Join(secrets.DataDir, "account-b2-free"))
	if strings.Contains(string(sealed), "k1") {
		t.Error("the secret is on disk in the clear")
	}
	values, err := secrets.Read("b2-free", key)
	if err != nil || values["account"] != "acc" || values["key"] != "k1" {
		t.Errorf("Read = %v, %v", values, err)
	}

	// Another account's key, or another drive's, can't open them.
	if _, err := secrets.Read("b2-free", roots.BackendKeys("account/other")); err == nil {
		t.Error("opened with another account's key")
	}
	os.Rename(filepath.Join(secrets.DataDir, "account-b2-free"), filepath.Join(secrets.DataDir, "account-other"))
	if _, err := secrets.Read("other", key); err == nil {
		t.Error("opened a file moved to another account")
	}
	os.Rename(filepath.Join(secrets.DataDir, "account-other"), filepath.Join(secrets.DataDir, "account-b2-free"))

	// A refreshed secret is sealed again; options that aren't secret, and
	// secrets the sidecar didn't send, change nothing.
	before, _ := os.ReadFile(filepath.Join(secrets.DataDir, "account-b2-free"))
	if err := secrets.Keep("b2-free", key, map[string]string{"account": "acc", "hard_delete": "true"}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(filepath.Join(secrets.DataDir, "account-b2-free")); string(after) != string(before) {
		t.Error("sealed again with nothing changed")
	}
	if err := secrets.Keep("b2-free", key, map[string]string{"key": "k2"}); err != nil {
		t.Fatal(err)
	}
	if values, _ := secrets.Read("b2-free", key); values["key"] != "k2" || values["account"] != "acc" || values["hard_delete"] != "" {
		t.Errorf("after Keep: %v", values)
	}
}

func TestSecretsLoginRefuses(t *testing.T) {
	key := keys.NewMasterKeys().BackendKeys("account/x")
	secrets := Secrets{DataDir: t.TempDir()}
	if err := secrets.Login("x", nil, key, io.Discard, answers()); err == nil {
		t.Error("logged in with no secrets listed")
	}
	if err := secrets.Login("x", []string{"token"}, key, io.Discard, answers("  ")); err == nil {
		t.Error("took an empty secret")
	}
	if _, err := os.Stat(filepath.Join(secrets.DataDir, "account-x")); err == nil {
		t.Error("wrote secrets after a refusal")
	}
}

func TestRoomFromAbout(t *testing.T) {
	rc := &fakeRC{}
	pool, err := sidecar(t, rc).Start(t.Context(), accounts)
	if err != nil {
		t.Fatal(err)
	}
	room, err := pool.Room(t.Context(), "gdrive", 0, true)
	if err != nil || room != 5<<30-JournalReserve {
		t.Errorf("Room = %d, %v", room, err)
	}
	if rc.inputs[len(rc.inputs)-1]["fs"] != "acct-gdrive:" {
		t.Errorf("operations/about %v", rc.inputs[len(rc.inputs)-1])
	}
	rc.noFree = true
	if _, err := pool.Room(t.Context(), "gdrive", 0, false); err == nil || !strings.Contains(err.Error(), "size_gb") {
		t.Errorf("no free room reported: %v", err)
	}
}
