package transport

import (
	"bytes"
	"crypto/hpke"
	"testing"

	"keepsafe/internal/seal"
)

func TestPhraseCHandoff(t *testing.T) {
	pairs := []hpke.PrivateKey{newKey(t), newKey(t)}
	public := PublicKeys(pairs)
	phrase := []byte("c1 words\nc2 words")

	// Typed in the browser, opened on the Gateway.
	wrapped, err := WrapPhraseC(public, phrase, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := UnwrapPhraseC(pairs, wrapped, "owner@example.com"); err != nil || !bytes.Equal(got, phrase) {
		t.Fatalf("UnwrapPhraseC = %q, %v", got, err)
	}
	if header := wrapped[2*encSize : 2*encSize+2]; header[0] != seal.FormatV2 || header[1] != seal.SuiteKeccak {
		t.Fatalf("phrase C travels in format %d suite %d", header[0], header[1])
	}

	// Shown: the browser sends the encapsulations, the Gateway seals.
	encs, browserKeys, err := NewPhraseCHandoff(public, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	gatewayKeys, err := ReceivePhraseCHandoff(pairs, encs, "owner@example.com")
	if err != nil || len(gatewayKeys.Keccak) != seal.KeccakKeySize {
		t.Fatalf("ReceivePhraseCHandoff: %v", err)
	}
	shown, err := SealPhraseC(gatewayKeys, "owner@example.com", Download, phrase)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenPhraseC(browserKeys, "owner@example.com", Download, shown); err != nil || !bytes.Equal(got, phrase) {
		t.Fatalf("OpenPhraseC = %q, %v", got, err)
	}
	if _, err := OpenPhraseC(browserKeys, "owner@example.com", Upload, shown); err == nil {
		t.Error("a shown phrase opened as a typed one")
	}

	for name, attempt := range map[string]func() ([]byte, error){
		"another identity": func() ([]byte, error) { return UnwrapPhraseC(pairs, wrapped, "guest@example.com") },
		"other key pairs": func() ([]byte, error) {
			return UnwrapPhraseC([]hpke.PrivateKey{newKey(t), pairs[1]}, wrapped, "owner@example.com")
		},
		"pairs swapped": func() ([]byte, error) {
			return UnwrapPhraseC([]hpke.PrivateKey{pairs[1], pairs[0]}, wrapped, "owner@example.com")
		},
		"one pair":  func() ([]byte, error) { return UnwrapPhraseC(pairs[:1], wrapped, "owner@example.com") },
		"cut short": func() ([]byte, error) { return UnwrapPhraseC(pairs, wrapped[:2*encSize-1], "owner@example.com") },
	} {
		if _, err := attempt(); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if _, err := WrapPhraseC(public[:publicKeySize], phrase, "owner@example.com"); err == nil {
		t.Error("wrapped phrase C to a single key")
	}
}
