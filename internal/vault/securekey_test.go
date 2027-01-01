package vault

import (
	"errors"
	"obsignet/internal/keys/keystest"
	"strings"
	"testing"

	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/transport"
)

// newKeyC asks for phrase C as the browser does, and opens it.
func (b browser) newKeyC(t *testing.T) (string, error) {
	t.Helper()
	public, err := b.v.TransportPublicKey()
	if err != nil {
		t.Fatal(err)
	}
	encs, handoff, err := transport.NewPhraseCHandoff(public, b.as)
	if err != nil {
		t.Fatal(err)
	}
	var answer keyCBody
	if err := b.call(t, "POST", "/key-c", keyCBody{Handoff: encs}, func(r Request) ([]byte, error) { return b.v.NewKeyC(r) }, &answer); err != nil {
		return "", err
	}
	phrase, err := transport.OpenPhraseC(handoff, b.as, transport.Download, answer.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	return string(phrase), nil
}

func (b browser) confirmKeyC(t *testing.T, words map[int]string) error {
	return b.call(t, "POST", "/key-c/confirm", confirmKeyBBody{words}, func(r Request) ([]byte, error) { return b.v.ConfirmKeyC(r) }, nil)
}

// secured runs the secure handoff (#310) and returns the same session
// sealing with its secure transport secret.
func (b browser) secured(t *testing.T) (browser, error) {
	t.Helper()
	public, _ := b.v.TransportPublicKey()
	sent, secret, err := transport.NewSecureHandoff(public, b.as)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.call(t, "POST", "/secure/keys", keyCBody{Handoff: sent}, func(r Request) ([]byte, error) { return b.v.SecureKeys(r) }, nil); err != nil {
		return b, err
	}
	b.secret, b.secure = secret, true
	return b, nil
}

func (b browser) openSecure(t *testing.T, phrase string) error {
	public, _ := b.v.TransportPublicKey()
	wrapped, err := transport.WrapPhraseC(public, []byte(phrase), b.as)
	if err != nil {
		t.Fatal(err)
	}
	return b.call(t, "POST", "/secure/open", keyCBody{Phrase: wrapped}, func(r Request) ([]byte, error) { return b.v.OpenSecure(r) }, nil)
}

func TestKeyCOpensAndClosesSecureCompartments(t *testing.T) {
	v, _ := unlockWithDrive(t)
	var written []byte
	v.writeKeyCheckC = func(check []byte) error { written = check; return nil }
	b := v.browser(t)

	if status := v.Status(); status.Secure != "" {
		t.Fatalf("Secure = %q before Master Key C", status.Secure)
	}
	if err := b.openSecure(t, keys.NewMasterKeyC().RecoveryPhrases()); !errors.Is(err, ErrNoKeyC) {
		t.Errorf("opened before there is a Master Key C: %v", err)
	}
	if _, err := v.browserAs(t, "guest@example.com").newKeyC(t); !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest made Master Key C: %v", err)
	}
	if err := b.confirmKeyC(t, map[int]string{1: "abandon", 2: "abandon", 3: "abandon"}); !errors.Is(err, ErrNoKeyC) {
		t.Errorf("confirm before asking = %v", err)
	}
	phrase, err := b.newKeyC(t)
	if err != nil {
		t.Fatal(err)
	}
	keyC, err := keys.ParseRecoveryPhraseC([]byte(phrase))
	if err != nil {
		t.Fatalf("not two phrases: %v", err)
	}
	words := keyC.Words()
	if err := b.confirmKeyC(t, map[int]string{1: words[0], 30: words[29], 48: "notaword"}); !errors.Is(err, ErrWrongPhrase) {
		t.Errorf("wrong words = %v", err)
	}
	if written != nil || v.Status().Secure != "" {
		t.Fatal("took effect before it was confirmed")
	}
	if err := b.confirmKeyC(t, map[int]string{2: words[1], 25: strings.ToUpper(words[24]), 48: words[47]}); err != nil {
		t.Fatal(err)
	}
	if keys.VerifyKeyCheckC(keyC, written) != nil || v.Status().Secure != "open" {
		t.Fatalf("key-check-c not written, or Secure = %q", v.Status().Secure)
	}
	if _, err := b.newKeyC(t); !errors.Is(err, ErrNoKeyC) {
		t.Errorf("a second Master Key C: %v", err)
	}

	if err := b.call(t, "POST", "/secure/close", nil, func(r Request) ([]byte, error) { return v.CloseSecure(r) }, nil); err != nil || v.Status().Secure != "closed" {
		t.Fatalf("close: %v, Secure %q", err, v.Status().Secure)
	}
	if err := b.openSecure(t, keys.NewMasterKeyC().RecoveryPhrases()); !errors.Is(err, keys.ErrWrongKeyC) {
		t.Errorf("another drive's phrase C = %v", err)
	}
	var tooMany *TooManyAttempts
	if err := b.openSecure(t, phrase); !errors.As(err, &tooMany) {
		t.Errorf("right phrase straight after a wrong one = %v, want a wait", err)
	}
	v.mu.Lock()
	clear(v.failures) // the wait is over (moving v.clock would race with the drive's Tidy)
	v.mu.Unlock()
	if err := b.openSecure(t, phrase); err != nil || v.Status().Secure != "open" {
		t.Fatalf("open: %v, Secure %q", err, v.Status().Secure)
	}

	// Lock closes them; the next Unlock leaves them closed until C is typed.
	v.Lock()
	again := newFakeBackend()
	v.newBackend = func(keys.MasterKeys) storage.Backend { return again }
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	<-again.connected
	if v.keyC != nil || v.Status().Secure != "closed" {
		t.Fatalf("Master Key C outlived the Lock: Secure %q", v.Status().Secure)
	}
	if err := v.OpenSecureLocal([]byte(strings.ReplaceAll(phrase, "\n", " ")), "host"); err != nil || v.Status().Secure != "open" {
		t.Fatalf("open on the host: %v", err)
	}
	v.CloseSecureLocal()
	if v.Status().Secure != "closed" {
		t.Fatal("CloseSecureLocal left them open")
	}
}

func TestKeyCNeedsTwoRoots(t *testing.T) {
	v := newVault(t)
	v.master = keys.MasterKeys{A: v.master.A, Roots: 1}
	v1, _ := keystest.SealKeyCheckV1(v.master.A)
	v.keyChecks = keys.KeyChecks{V1: v1}
	if err := v.unlock(v.master.A.RecoveryPhrase(), "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.NewKeyCLocal(); !errors.Is(err, ErrNeedsKeyB) {
		t.Errorf("one-root drive got Master Key C: %v", err)
	}
}
