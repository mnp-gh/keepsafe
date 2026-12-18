package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"keepsafe/internal/keys"
)

func TestUnlockPasskeyIsCheckedKeptAndRemoved(t *testing.T) {
	v, _ := unlockWithDrive(t)
	v.passkeyPath = filepath.Join(t.TempDir(), "unlock-passkey")
	b := v.browser(t)
	record := map[string]any{"v": 2, "credential": []byte("cred"), "salt": bytes.Repeat([]byte{1}, 32), "sealed": bytes.Repeat([]byte{2}, 60)}
	set := func(b browser, phrase string) error {
		body := map[string]any{"phrase": phrase}
		for k, v := range record {
			body[k] = v
		}
		return b.call(t, "PUT", "/unlock-passkey", body, func(r Request) ([]byte, error) { return v.SetUnlockPasskey(r) }, nil)
	}

	if _, err := v.UnlockPasskey(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("none yet = %v", err)
	}
	if err := set(b, keys.NewMasterKey().RecoveryPhrase()); !errors.Is(err, ErrWrongPhrase) {
		t.Errorf("another drive's phrase = %v", err)
	}
	if err := set(b, "not a phrase"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("malformed phrase = %v", err)
	}
	if err := set(v.browserAs(t, "guest@example.com"), v.master.RecoveryPhrase()); err == nil {
		t.Error("a Guest set it")
	}
	if _, err := os.Stat(v.passkeyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused record was saved")
	}

	record["v"] = 0
	if err := set(b, v.master.RecoveryPhrase()); !errors.Is(err, ErrBadRequest) {
		t.Errorf("a record bound to its credential only = %v", err)
	}
	record["v"] = 2
	if err := set(b, v.master.RecoveryPhrase()); err != nil {
		t.Fatal(err)
	}
	saved, err := v.UnlockPasskey()
	if err != nil {
		t.Fatal(err)
	}
	var got passkeyRecord
	json.Unmarshal(saved, &got)
	if got.Version != 2 || string(got.Credential) != "cred" || len(got.Salt) != 32 || len(got.Sealed) != 60 || bytes.Contains(saved, []byte("phrase")) {
		t.Errorf("saved %s", saved)
	}
	if info, _ := os.Stat(v.passkeyPath); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode().Perm())
	}

	// A two-root drive takes v3 records, holding both phrases.
	roots := keys.NewMasterKeys()
	v.keyChecks = keys.SealKeyChecks(roots)
	both := roots.A.RecoveryPhrase() + "\n" + roots.B.RecoveryPhrase()
	if err := set(b, both); !errors.Is(err, ErrBadRequest) {
		t.Errorf("v2 record on a two-root drive = %v", err)
	}
	record["v"] = 3
	if err := set(b, roots.A.RecoveryPhrase()); !errors.Is(err, ErrWrongPhrase) {
		t.Errorf("A alone = %v", err)
	}
	if err := set(b, both); err != nil {
		t.Fatal(err)
	}

	if err := b.call(t, "DELETE", "/unlock-passkey", nil, func(r Request) ([]byte, error) { return v.RemoveUnlockPasskey(r) }, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := v.UnlockPasskey(); !errors.Is(err, ErrNotFound) {
		t.Errorf("after removing = %v", err)
	}
}
