package main

import (
	"os"
	"path/filepath"
	"testing"

	"keepsafe/internal/config"
)

// A drive restored from a backup has no Unlock Keys; rotate makes one per
// Recovery Phrase (#212).
func TestRotateUnlockKeyAfterRestore(t *testing.T) {
	for _, tc := range []struct {
		checks []string
		want   []string
	}{
		{[]string{"key-check-a"}, []string{"unlock-key"}},
		{[]string{"key-check-a", "key-check-b"}, []string{"unlock-key", "unlock-key-b"}},
	} {
		cfg := config.Config{DataDir: t.TempDir()}
		for _, name := range tc.checks {
			if err := os.WriteFile(filepath.Join(cfg.DataDir, name), []byte("check"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := rotateUnlockKey(cfg); err != nil {
			t.Fatalf("%v: %v", tc.checks, err)
		}
		for _, name := range tc.want {
			if _, err := os.Stat(filepath.Join(cfg.DataDir, name)); err != nil {
				t.Errorf("%v: %v", tc.checks, err)
			}
		}
		if len(tc.want) == 1 {
			if _, err := os.Stat(filepath.Join(cfg.DataDir, "unlock-key-b")); err == nil {
				t.Error("one-root drive got an Unlock Key B")
			}
		}
	}
}
