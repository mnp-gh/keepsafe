package transport

import (
	"bytes"
	"crypto/hpke"
	"encoding/hex"
	"testing"
)

func TestKeySizes(t *testing.T) {
	key := newKey(t)
	pub, _ := hpke.MLKEM768X25519().NewPublicKey(key.PublicKey().Bytes())
	enc, _, err := hpke.NewSender(pub, kdf, hpke.ExportOnly(), nil)
	if len(key.PublicKey().Bytes()) != publicKeySize || len(enc) != encSize || err != nil {
		t.Errorf("public key %d, enc %d bytes", len(key.PublicKey().Bytes()), len(enc))
	}
}

func TestTwoKeyHandoff(t *testing.T) {
	pairs := []hpke.PrivateKey{newKey(t), newKey(t)}
	wrapped, secret, err := NewHandoff(PublicKeys(pairs), "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) != 2*SecretSize || len(wrapped) != 2*encSize+confirmSize {
		t.Fatalf("secret %d, wrapped %d bytes", len(secret), len(wrapped))
	}
	if got, err := OpenHandoff(pairs, wrapped, "owner@example.com"); err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("OpenHandoff = %v", err)
	}
	for name, open := range map[string]func() ([]byte, error){
		"another identity": func() ([]byte, error) { return OpenHandoff(pairs, wrapped, "guest@example.com") },
		"pair B replaced": func() ([]byte, error) {
			return OpenHandoff([]hpke.PrivateKey{pairs[0], newKey(t)}, wrapped, "owner@example.com")
		},
		"pairs swapped": func() ([]byte, error) {
			return OpenHandoff([]hpke.PrivateKey{pairs[1], pairs[0]}, wrapped, "owner@example.com")
		},
	} {
		if _, err := open(); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	single, _, _ := NewHandoff(pairs[0].PublicKey().Bytes(), "owner@example.com")
	if _, err := OpenHandoff(pairs, single, "owner@example.com"); err == nil {
		t.Error("a single-key handoff was taken by a two-key Gateway")
	}
	if _, _, err := NewHandoff(make([]byte, 100), "owner@example.com"); err != ErrKeys {
		t.Errorf("odd public keys = %v", err)
	}
}

func TestSingleKeyHandoffIsTheOldOne(t *testing.T) {
	key := newKey(t)
	wrapped, secret, err := NewHandoff(key.PublicKey().Bytes(), "owner@example.com")
	if err != nil || len(secret) != SecretSize {
		t.Fatal(err)
	}
	if got, err := Unwrap(key, wrapped, "owner@example.com"); err != nil || !bytes.Equal(got, secret) {
		t.Errorf("Unwrap = %v", err)
	}
}

func TestTwoKeyTransitUsesBothHalves(t *testing.T) {
	secret := append(bytes.Repeat([]byte{1}, SecretSize), bytes.Repeat([]byte{2}, SecretSize)...)
	sealed, err := SealRequest(secret, "r1", "POST", "/x", []byte("body"))
	if err != nil || sealed[0] != 2 {
		t.Fatalf("sealed in format %d, %v", sealed[0], err)
	}
	if got, err := OpenRequest(secret, "r1", "POST", "/x", sealed); err != nil || string(got) != "body" {
		t.Errorf("OpenRequest = %q, %v", got, err)
	}
	for _, other := range [][]byte{
		append(bytes.Repeat([]byte{1}, SecretSize), bytes.Repeat([]byte{3}, SecretSize)...),
		append(bytes.Repeat([]byte{3}, SecretSize), bytes.Repeat([]byte{2}, SecretSize)...),
	} {
		if _, err := OpenRequest(other, "r1", "POST", "/x", sealed); err == nil {
			t.Error("opened with one half changed")
		}
	}
}

func TestTwoKeyRecoveryPhrases(t *testing.T) {
	keys := []hpke.PrivateKey{newKey(t), newKey(t)}
	wrapped, err := WrapRecoveryPhrases(PublicKeys(keys), "phrase a\nphrase b", "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := UnwrapRecoveryPhrases(keys, wrapped, "owner@example.com"); err != nil || string(got) != "phrase a\nphrase b" {
		t.Fatalf("Unwrap = %q, %v", got, err)
	}
	if _, err := UnwrapRecoveryPhrases(keys, wrapped, "guest@example.com"); err == nil {
		t.Error("opened for another identity")
	}
	if _, err := UnwrapRecoveryPhrases([]hpke.PrivateKey{keys[0], newKey(t)}, wrapped, "owner@example.com"); err == nil {
		t.Error("opened without Unlock Key B")
	}
	if _, _, err := NewHandoff(PublicKeys(keys), "owner@example.com"); err != nil {
		t.Fatal(err)
	}
	old, _ := WrapRecoveryPhrase(keys[0].PublicKey().Bytes(), "phrase a", "owner@example.com")
	if _, err := UnwrapRecoveryPhrases(keys, old, "owner@example.com"); err == nil {
		t.Error("a single-key phrase was taken with two Unlock Keys")
	}
}

func TestTwoKeyKeysKnownAnswer(t *testing.T) {
	secret := make([]byte, 2*SecretSize)
	for i := range secret {
		secret[i] = byte(i)
	}
	keys := keysFor(secret, Upload, []byte("object-1"))
	// Cross-checked with an independent HKDF-SHA3-512 in Python (#309).
	if got, want := hex.EncodeToString(keys.AES), "ce572dd7bc9aff76a1632ccaf536c5f677de0e8f5cb4d0a961a72ce25a6cba77"; got != want {
		t.Errorf("AES key = %s, want %s", got, want)
	}
	if got, want := hex.EncodeToString(keys.XChaCha), "b6387292f9f11762e31067c3565d2497d2383c2528e3ec79a9e5c360a534d3b9"; got != want {
		t.Errorf("XChaCha key = %s, want %s", got, want)
	}
}
