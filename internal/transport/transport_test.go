package transport

import (
	"bytes"
	"crypto/hpke"
	"encoding/hex"
	"testing"
)

func newKey(t *testing.T) hpke.PrivateKey {
	t.Helper()
	key, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestWrapRoundTrip(t *testing.T) {
	key := newKey(t)
	secret := bytes.Repeat([]byte{7}, SecretSize)

	wrapped, err := Wrap(key.PublicKey().Bytes(), secret, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Unwrap(key, wrapped, "owner@example.com")
	if err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("Unwrap = %x, %v", got, err)
	}
}

func TestUnwrapFailsClosed(t *testing.T) {
	key := newKey(t)
	wrapped, err := Wrap(key.PublicKey().Bytes(), make([]byte, SecretSize), "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Unwrap(newKey(t), wrapped, "owner@example.com"); err == nil {
		t.Error("unwrapped with the wrong key")
	}
	if _, err := Unwrap(key, wrapped, "someone@example.com"); err == nil {
		t.Error("unwrapped for the wrong identity")
	}
	for i := range wrapped {
		tampered := bytes.Clone(wrapped)
		tampered[i] ^= 1
		if _, err := Unwrap(key, tampered, "owner@example.com"); err == nil {
			t.Fatalf("unwrapped with byte %d flipped", i)
		}
	}
	if _, err := Unwrap(key, wrapped[:len(wrapped)-1], "owner@example.com"); err == nil {
		t.Error("unwrapped a truncated blob")
	}
}

func TestWrapRejectsBadInput(t *testing.T) {
	key := newKey(t)
	if _, err := Wrap(key.PublicKey().Bytes(), make([]byte, 16), "owner@example.com"); err == nil {
		t.Error("wrapped a short secret")
	}
	if _, err := Wrap([]byte("not a key"), make([]byte, SecretSize), "owner@example.com"); err == nil {
		t.Error("wrapped to a bad public key")
	}
}

func TestKeyKnownAnswer(t *testing.T) {
	secret := make([]byte, SecretSize)
	up := Key(secret, Upload, []byte("object-1"))
	if bytes.Equal(up, Key(secret, Download, []byte("object-1"))) {
		t.Error("upload and download keys collide")
	}
	if bytes.Equal(up, Key(secret, Upload, []byte("object-2"))) {
		t.Error("keys for different objects collide")
	}
	// Cross-checked with an independent HKDF-SHA256 in Python.
	if got, want := hex.EncodeToString(up), "868eafa992acbb7d9fbcb4abf4b1192271052f1b7957b00cc8a696a10af238d1"; got != want {
		t.Errorf("upload key = %s, want %s", got, want)
	}
}

func TestRecoveryPhraseRoundTripAndLabels(t *testing.T) {
	key := newKey(t)
	phrase := "abandon ability able about above absent absorb abstract absurd abuse access accident"
	wrapped, err := WrapRecoveryPhrase(key.PublicKey().Bytes(), phrase, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := UnwrapRecoveryPhrase(key, wrapped, "owner@example.com"); err != nil || string(got) != phrase {
		t.Fatalf("UnwrapRecoveryPhrase = %q, %v", got, err)
	}
	if _, err := UnwrapRecoveryPhrase(key, wrapped, "someone@example.com"); err == nil {
		t.Error("unwrapped the phrase for the wrong identity")
	}

	secret, _ := Wrap(key.PublicKey().Bytes(), make([]byte, SecretSize), "owner@example.com")
	if _, err := UnwrapRecoveryPhrase(key, secret, "owner@example.com"); err == nil {
		t.Error("a wrapped Session Secret opened as a Recovery Phrase")
	}
	phraseSized, _ := WrapRecoveryPhrase(key.PublicKey().Bytes(), string(make([]byte, SecretSize)), "owner@example.com")
	if _, err := Unwrap(key, phraseSized, "owner@example.com"); err == nil {
		t.Error("a wrapped Recovery Phrase opened as a Session Secret")
	}
}
