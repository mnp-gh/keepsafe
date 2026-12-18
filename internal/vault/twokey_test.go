package vault

import (
	"errors"
	"testing"
	"time"

	"keepsafe/internal/transport"
)

func TestTwoRootDriveMovesToTwoKeyHandoffs(t *testing.T) {
	v := newVault(t)
	if public, _ := v.UnlockPublicKey(); len(public) != len(v.unlockKey.PublicKey().Bytes()) {
		t.Fatal("Unlock Key B served before the first Unlock made it")
	}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatalf("first Unlock, under Unlock Key A alone: %v", err)
	}
	unlockKeys, _ := v.UnlockPublicKey()
	transportKeys, _ := v.TransportPublicKey()
	if len(unlockKeys) != 2*len(v.unlockKey.PublicKey().Bytes()) || len(transportKeys) != len(unlockKeys) {
		t.Fatalf("serving %d and %d bytes of public keys; want two of each", len(unlockKeys), len(transportKeys))
	}

	single, _, _ := transport.NewHandoff(transportKeys[:len(transportKeys)/2], owner)
	if _, err := v.OpenSession(single, owner, true, time.Now().Add(time.Hour)); err == nil {
		t.Error("a single-key session handoff was taken")
	}
	if id, secret := v.openSession(t); id == "" || len(secret) != 2*transport.SecretSize {
		t.Errorf("two-key session: %d-byte secret", len(secret))
	}

	v.Lock()
	old, _ := transport.WrapRecoveryPhrase(v.unlockKey.PublicKey().Bytes(), v.master.RecoveryPhrases(), owner)
	if err := v.UnlockWrapped(old, owner, "b"); !errors.Is(err, ErrMalformedPhrase) {
		t.Errorf("a single-key phrase handoff = %v", err)
	}
	if err := v.unlock(v.master.RecoveryPhrases(), "c"); err != nil {
		t.Errorf("two-key Unlock = %v", err)
	}
	if again, _ := v.TransportPublicKey(); string(again) != string(transportKeys) {
		t.Error("the transport key pairs changed between Unlocks")
	}
}
