package keys

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// bip39Vectors are the 256-bit-entropy cases from the published BIP39 test
// vectors (trezor/python-mnemonic vectors.json).
var bip39Vectors = []struct{ entropy, phrase string }{
	{
		"0000000000000000000000000000000000000000000000000000000000000000",
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon art",
	},
	{
		"7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f",
		"legal winner thank year wave sausage worth useful legal winner thank year wave sausage worth useful legal winner thank year wave sausage worth title",
	},
	{
		"8080808080808080808080808080808080808080808080808080808080808080",
		"letter advice cage absurd amount doctor acoustic avoid letter advice cage absurd amount doctor acoustic avoid letter advice cage absurd amount doctor acoustic bless",
	},
	{
		"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		"zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo vote",
	},
}

func TestRecoveryPhraseMatchesBIP39Vectors(t *testing.T) {
	for _, v := range bip39Vectors {
		var k MasterKey
		hex.Decode(k[:], []byte(v.entropy))
		if got := k.RecoveryPhrase(); got != v.phrase {
			t.Errorf("entropy %s:\n got %s\nwant %s", v.entropy, got, v.phrase)
		}
		parsed, err := ParseRecoveryPhrase([]byte(v.phrase))
		if err != nil || parsed != k {
			t.Errorf("parsing phrase for %s: %v", v.entropy, err)
		}
	}
}

func TestRecoveryPhraseRoundTrip(t *testing.T) {
	k := NewMasterKey()
	messy := "  " + strings.ToUpper(strings.ReplaceAll(k.RecoveryPhrase(), " ", "\n  ")) + "\t"
	got, err := ParseRecoveryPhrase([]byte(messy))
	if err != nil || got != k {
		t.Fatalf("round trip through messy input failed: %v", err)
	}
}

func TestRecoveryPhraseRejectsMistakes(t *testing.T) {
	words := strings.Fields(bip39Vectors[1].phrase)
	swapped := append([]string(nil), words...)
	swapped[0], swapped[1] = swapped[1], swapped[0]

	if _, err := ParseRecoveryPhrase([]byte(strings.Join(swapped, " "))); !errors.Is(err, ErrPhraseChecksum) {
		t.Errorf("swapped words: got %v, want ErrPhraseChecksum", err)
	}
	if _, err := ParseRecoveryPhrase([]byte(strings.Join(words[:23], " "))); err == nil {
		t.Error("23 words accepted")
	}
	typo := append([]string(nil), words...)
	typo[5] = "sausages"
	if _, err := ParseRecoveryPhrase([]byte(strings.Join(typo, " "))); err == nil || !strings.Contains(err.Error(), "word 6") {
		t.Errorf("unknown word: got %v, want an error naming word 6", err)
	}
}

func TestDerivedKeysAreDistinct(t *testing.T) {
	k := NewMasterKey()
	if bytes.Equal(k.JournalKey(), k.derive(wrapKeyLabel)) || bytes.Equal(k.JournalKey(), k[:]) {
		t.Fatal("derived keys must differ from each other and from the Master Key")
	}
	if !bytes.Equal(k.JournalKey(), k.JournalKey()) {
		t.Fatal("derivation must be deterministic")
	}
}

func TestWrapDataKey(t *testing.T) {
	mk := NewMasterKey()
	dk := NewDataKey()
	wrapped, err := WrapDataKey(mk, []byte("version-1"), dk)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(wrapped, dk[:]) {
		t.Fatal("wrapped key contains the Data Key in the clear")
	}
	got, err := UnwrapDataKey(mk, []byte("version-1"), wrapped)
	if err != nil || got != dk {
		t.Fatalf("unwrap failed: %v", err)
	}
	if _, err := UnwrapDataKey(mk, []byte("version-2"), wrapped); err == nil {
		t.Error("wrapped key opened for a different Version")
	}
	if _, err := UnwrapDataKey(NewMasterKey(), []byte("version-1"), wrapped); err == nil {
		t.Error("wrapped key opened with a different Master Key")
	}
}

func TestKeyCheck(t *testing.T) {
	key := NewMasterKey()
	sealed, err := SealKeyCheck(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyKeyCheck(key, sealed); err != nil {
		t.Errorf("right key: %v", err)
	}
	if err := VerifyKeyCheck(NewMasterKey(), sealed); !errors.Is(err, ErrWrongKey) {
		t.Errorf("wrong key: %v", err)
	}
	if err := VerifyKeyCheck(key, sealed[:len(sealed)-1]); !errors.Is(err, ErrWrongKey) {
		t.Errorf("truncated: %v", err)
	}
}

// The transport key pair is derived, not stored, so its derivation must never
// change: browsers have pinned its fingerprint.
func TestTransportKeyKnownAnswer(t *testing.T) {
	fingerprint := func(key MasterKey) string {
		private, err := key.TransportKey()
		if err != nil {
			t.Fatal(err)
		}
		return Fingerprint(private.PublicKey().Bytes())
	}
	if got, want := fingerprint(MasterKey{}), "a814-1ce1-7cd0-1afd-6e83-fd4a-01f9-fb09"; got != want {
		t.Errorf("zero Master Key fingerprint = %s, want %s", got, want)
	}
	if fingerprint(MasterKey{1}) == fingerprint(MasterKey{}) {
		t.Error("different Master Keys gave the same transport key")
	}
}

func TestStoreNames(t *testing.T) {
	key := NewMasterKey()
	content, journal := key.ContentStoreName(), key.JournalStoreName()
	if content == journal || len(content) != 16 {
		t.Errorf("names %q and %q", content, journal)
	}
	if content != key.ContentStoreName() {
		t.Error("name is not stable")
	}
	if NewMasterKey().ContentStoreName() == content {
		t.Error("another drive has the same name")
	}
}

func TestBackendKeysDiffer(t *testing.T) {
	key := NewMasterKey()
	if bytes.Equal(key.BackendKey("telegram"), key.BackendKey("b2")) || bytes.Equal(key.BackendKey("telegram"), key.JournalKey()) {
		t.Error("backend keys are not separate")
	}
}

func TestUnlockKeyRoundTrips(t *testing.T) {
	key, err := NewUnlockKey()
	if err != nil {
		t.Fatal(err)
	}
	stored, err := key.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseUnlockKey(stored)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(parsed.PublicKey().Bytes(), key.PublicKey().Bytes()) {
		t.Error("parsed Unlock Key has a different public key")
	}
}

func TestRecoveryPhrases(t *testing.T) {
	roots := NewMasterKeys()
	a, b := roots.A.RecoveryPhrase(), roots.B.RecoveryPhrase()
	got, err := ParseRecoveryPhrases([]byte(a + "\n" + b))
	if err != nil || got != roots {
		t.Fatalf("A and B: %v", err)
	}
	if got, err := ParseRecoveryPhrases([]byte(" " + strings.ToUpper(a) + " ")); err != nil || got != (MasterKeys{A: roots.A}) {
		t.Fatalf("A alone: %v", err)
	}
	if _, err := ParseRecoveryPhrases([]byte(a + " abandon")); err == nil {
		t.Error("25 words parsed")
	}
	swapped := strings.Fields(b)
	swapped[0], swapped[1] = swapped[1], swapped[0]
	if _, err := ParseRecoveryPhrases([]byte(a + " " + strings.Join(swapped, " "))); !errors.Is(err, ErrPhraseChecksum) || !strings.Contains(err.Error(), "phrase B") {
		t.Errorf("mistyped B: %v", err)
	}
}

func TestKeyChecks(t *testing.T) {
	roots := NewMasterKeys()
	checks := SealKeyChecks(roots)
	// Each is one AEAD's nonce, the constant and one tag: single-cipher.
	if len(checks.A) != 12+len(keyCheckPlaintext)+16 || len(checks.B) != 24+len(keyCheckPlaintext)+16 || checks.Phrases() != 2 {
		t.Fatalf("checks are %d and %d bytes", len(checks.A), len(checks.B))
	}
	other := NewMasterKeys()
	for name, test := range map[string]struct {
		roots MasterKeys
		want  error
	}{
		"right":   {roots, nil},
		"wrong A": {MasterKeys{A: other.A, B: roots.B, Two: true}, ErrWrongKeyA},
		"wrong B": {MasterKeys{A: roots.A, B: other.B, Two: true}, ErrWrongKeyB},
		"swapped": {MasterKeys{A: roots.B, B: roots.A, Two: true}, ErrWrongKeyA},
		"A alone": {MasterKeys{A: roots.A}, ErrPhraseCount},
	} {
		if err := checks.Verify(test.roots); err != test.want {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
	if ErrWrongKeyB.Error() != "keys: wrong recovery phrase B" || !errors.Is(ErrWrongKeyB, ErrWrongKey) {
		t.Errorf("ErrWrongKeyB = %q", ErrWrongKeyB)
	}

	// A drive not yet migrated checks A alone against its old check.
	v1, _ := SealKeyCheck(roots.A)
	old := KeyChecks{V1: v1}
	if err := old.Verify(MasterKeys{A: roots.A}); err != nil || old.Phrases() != 1 || old.Empty() {
		t.Errorf("old drive: %v", err)
	}
	if err := old.Verify(roots); err != ErrPhraseCount {
		t.Errorf("two phrases for an old drive: %v", err)
	}
	if !(KeyChecks{}).Empty() {
		t.Error("no checks is not Empty")
	}
}
