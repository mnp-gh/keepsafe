package transport

import (
	"bytes"
	"crypto/hpke"
	"testing"

	"keepsafe/internal/seal"
)

func TestSecureHandoff(t *testing.T) {
	pairs := []hpke.PrivateKey{newKey(t), newKey(t)}
	sent, secret, err := NewSecureHandoff(PublicKeys(pairs), "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) != SecureSecretSize {
		t.Fatalf("secret %d bytes", len(secret))
	}
	if got, err := OpenSecureHandoff(pairs, sent, "owner@example.com"); err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("OpenSecureHandoff = %v", err)
	}
	for name, open := range map[string]func() ([]byte, error){
		"another identity": func() ([]byte, error) { return OpenSecureHandoff(pairs, sent, "guest@example.com") },
		"pairs swapped": func() ([]byte, error) {
			return OpenSecureHandoff([]hpke.PrivateKey{pairs[1], pairs[0]}, sent, "owner@example.com")
		},
		"a Session Secret handoff": func() ([]byte, error) {
			wrapped, _, _ := NewHandoff(PublicKeys(pairs), "owner@example.com")
			return OpenSecureHandoff(pairs, wrapped, "owner@example.com")
		},
	} {
		if _, err := open(); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if _, _, err := NewSecureHandoff(pairs[0].PublicKey().Bytes(), "owner@example.com"); err != ErrKeys {
		t.Errorf("one public key = %v", err)
	}
}

// A secure transport secret seals in suite 2, and its sealed requests don't
// open under a Session Secret, nor the other way round.
func TestSecureSecretSealsSuite2(t *testing.T) {
	pairs := []hpke.PrivateKey{newKey(t), newKey(t)}
	_, secure, _ := NewSecureHandoff(PublicKeys(pairs), "owner@example.com")
	_, session, _ := NewHandoff(PublicKeys(pairs), "owner@example.com")

	sealed, err := SealRequest(secure, "req-1", "POST", "/compartments/x/entries/root/children", []byte(`{"name":"secret"}`))
	if err != nil {
		t.Fatal(err)
	}
	if suite := sealed[1]; suite != seal.SuiteKeccak {
		t.Errorf("suite %d, want %d", suite, seal.SuiteKeccak)
	}
	if got := int64(len(sealed)); got != seal.SealedSizeIn(seal.SuiteKeccak, 17) {
		t.Errorf("sealed %d bytes", got)
	}
	if _, err := OpenRequest(secure, "req-1", "POST", "/compartments/x/entries/root/children", sealed); err != nil {
		t.Errorf("OpenRequest = %v", err)
	}
	if _, err := OpenRequest(session, "req-1", "POST", "/compartments/x/entries/root/children", sealed); err == nil {
		t.Error("a Session Secret opened a secure request")
	}
	ordinary, _ := SealRequest(session, "req-1", "POST", "/entries/root/children", []byte("{}"))
	if _, err := OpenRequest(secure, "req-1", "POST", "/entries/root/children", ordinary); err == nil {
		t.Error("a secure transport secret opened an ordinary request")
	}
}
