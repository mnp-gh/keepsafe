package telegram

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gotd/td/session"

	"obsignet/internal/keys"
)

func TestSealedSession(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "telegram-session")
	storage := sealedSession{path, keys.NewMasterKeys().BackendKeys("telegram")}

	if _, err := storage.LoadSession(ctx); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("empty: %v", err)
	}
	if err := storage.StoreSession(ctx, []byte("telegram auth key")); err != nil {
		t.Fatal(err)
	}

	onDisk, _ := os.ReadFile(path)
	if bytes.Contains(onDisk, []byte("telegram auth key")) {
		t.Error("session stored in plaintext")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode().Perm())
	}
	if got, err := storage.LoadSession(ctx); err != nil || string(got) != "telegram auth key" {
		t.Errorf("round trip: %q, %v", got, err)
	}

	other := sealedSession{path, keys.NewMasterKeys().BackendKeys("telegram")}
	if _, err := other.LoadSession(ctx); err == nil {
		t.Error("another drive's key opened the session")
	}
}

func TestAnOldSessionIsSealedAgainOnAMigratedDrive(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "telegram-session")
	roots := keys.NewMasterKeys()
	old := sealedSession{path, keys.MasterKeys{A: roots.A, Roots: 1}.BackendKeys("telegram")}
	if err := old.StoreSession(ctx, []byte("auth key")); err != nil {
		t.Fatal(err)
	}
	migrated := sealedSession{path, roots.BackendKeys("telegram")}
	if got, err := migrated.LoadSession(ctx); err != nil || string(got) != "auth key" {
		t.Fatalf("load = %q, %v", got, err)
	}
	if onDisk, _ := os.ReadFile(path); onDisk[0] != 2 {
		t.Errorf("session still in format %d", onDisk[0])
	}
}

func TestRemove(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sessionFile), []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Removed(dir) {
		t.Fatal("removed before Remove")
	}
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, sessionFile)); !errors.Is(err, os.ErrNotExist) || !Removed(dir) {
		t.Errorf("after Remove: session %v, removed %v", err, Removed(dir))
	}
	if err := Remove(dir); err != nil {
		t.Errorf("again: %v", err)
	}
}
