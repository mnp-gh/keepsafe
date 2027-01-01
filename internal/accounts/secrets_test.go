package accounts

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obsignet/internal/keys"
)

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

	if _, err := secrets.Read("b2-free", roots.BackendKeys("account/other")); err == nil {
		t.Error("opened with another account's key")
	}
	os.Rename(filepath.Join(secrets.DataDir, "account-b2-free"), filepath.Join(secrets.DataDir, "account-other"))
	if _, err := secrets.Read("other", key); err == nil {
		t.Error("opened a file moved to another account")
	}
	os.Rename(filepath.Join(secrets.DataDir, "account-other"), filepath.Join(secrets.DataDir, "account-b2-free"))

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

func TestAnAccountWithoutSecrets(t *testing.T) {
	key := keys.NewMasterKeys().BackendKeys(BackendName("disk-a"))
	secrets := Secrets{DataDir: t.TempDir()}
	if values, err := secrets.ReadFor("disk-a", nil, key); err != nil || len(values) != 0 {
		t.Errorf("ReadFor = %v, %v", values, err)
	}
	if _, err := secrets.ReadFor("b2", []string{"key"}, key); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("one that names a secret: %v", err)
	}
	if err := secrets.Keep("disk-a", key, map[string]string{"root": "/x"}); err != nil {
		t.Errorf("Keep = %v", err)
	}
}
