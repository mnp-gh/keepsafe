package telegram

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gotd/td/session"

	"keepsafe/internal/keys"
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
