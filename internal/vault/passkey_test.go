package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"obsignet/internal/keys/keystest"
	"os"
	"path/filepath"
	"testing"

	"obsignet/internal/keys"
)

func TestUnlockPasskeyIsCheckedKeptAndRemoved(t *testing.T) {
	v, _ := unlockWithDrive(t)
	v.passkeyPath = filepath.Join(t.TempDir(), "unlock-passkey")
	b := v.browser(t)
	record := map[string]any{"v": 4, "secret": "prf", "credential": []byte("cred"), "salt": bytes.Repeat([]byte{1}, 32), "sealed": bytes.Repeat([]byte{2}, 60)}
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
	if err := set(b, keys.NewMasterKeys().RecoveryPhrases()); !errors.Is(err, ErrWrongPhrase) {
		t.Errorf("another drive's phrase = %v", err)
	}
	if err := set(b, "not a phrase"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("malformed phrase = %v", err)
	}
	if err := set(v.browserAs(t, "guest@example.com"), v.master.RecoveryPhrases()); err == nil {
		t.Error("a Guest set it")
	}
	if _, err := os.Stat(v.passkeyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused record was saved")
	}

	for _, old := range []int{0, 2, 3} {
		record["v"] = old
		if err := set(b, v.master.RecoveryPhrases()); !errors.Is(err, ErrBadRequest) {
			t.Errorf("a v%d record = %v", old, err)
		}
	}
	record["v"] = 4
	for name, change := range map[string]map[string]any{
		"unknown secret":       {"secret": "pin"},
		"user ID with a salt":  {"secret": "user-id"},
		"PRF without its salt": {"salt": nil},
	} {
		changed := map[string]any{}
		for k, v := range record {
			changed[k] = v
		}
		for k, v := range change {
			changed[k] = v
		}
		saved := record
		record = changed
		if err := set(b, v.master.RecoveryPhrases()); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s = %v", name, err)
		}
		record = saved
	}
	if err := set(b, v.master.A.RecoveryPhrase()); !errors.Is(err, ErrWrongPhrase) {
		t.Errorf("A alone = %v", err)
	}
	if err := set(b, v.master.RecoveryPhrases()); err != nil {
		t.Fatal(err)
	}
	saved, err := v.UnlockPasskey()
	if err != nil {
		t.Fatal(err)
	}
	var got passkeyRecord
	json.Unmarshal(saved, &got)
	if got.Version != 4 || got.Secret != "prf" || string(got.Credential) != "cred" || len(got.Salt) != 32 || len(got.Sealed) != 60 || bytes.Contains(saved, []byte("phrase")) {
		t.Errorf("saved %s", saved)
	}
	if info, _ := os.Stat(v.passkeyPath); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode().Perm())
	}

	// A drive not yet migrated takes v4 records too, holding phrase A alone,
	// and a passkey manager without PRF gives the user ID alone.
	old := keys.NewMasterKey()
	v1, _ := keystest.SealKeyCheckV1(old)
	v.keyChecks = keys.KeyChecks{V1: v1}
	record["secret"], record["salt"] = "user-id", nil
	if err := set(b, old.RecoveryPhrase()); err != nil {
		t.Fatal(err)
	}

	if err := b.call(t, "DELETE", "/unlock-passkey", nil, func(r Request) ([]byte, error) { return v.RemoveUnlockPasskey(r) }, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := v.UnlockPasskey(); !errors.Is(err, ErrNotFound) {
		t.Errorf("after removing = %v", err)
	}
}
