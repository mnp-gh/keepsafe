package keys

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"obsignet/internal/seal"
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
		parsed, err := parseRecoveryPhrase([]byte(v.phrase))
		if err != nil || parsed != k {
			t.Errorf("parsing phrase for %s: %v", v.entropy, err)
		}
	}
}

func TestRecoveryPhraseRoundTrip(t *testing.T) {
	k := NewMasterKey()
	messy := "  " + strings.ToUpper(strings.ReplaceAll(k.RecoveryPhrase(), " ", "\n  ")) + "\t"
	got, err := parseRecoveryPhrase([]byte(messy))
	if err != nil || got != k {
		t.Fatalf("round trip through messy input failed: %v", err)
	}
}

func TestRecoveryPhraseRejectsMistakes(t *testing.T) {
	words := strings.Fields(bip39Vectors[1].phrase)
	swapped := append([]string(nil), words...)
	swapped[0], swapped[1] = swapped[1], swapped[0]

	if _, err := parseRecoveryPhrase([]byte(strings.Join(swapped, " "))); !errors.Is(err, ErrPhraseChecksum) {
		t.Errorf("swapped words: got %v, want ErrPhraseChecksum", err)
	}
	if _, err := parseRecoveryPhrase([]byte(strings.Join(words[:23], " "))); err == nil {
		t.Error("23 words accepted")
	}
	typo := append([]string(nil), words...)
	typo[5] = "sausages"
	if _, err := parseRecoveryPhrase([]byte(strings.Join(typo, " "))); err == nil || !strings.Contains(err.Error(), "word 6") {
		t.Errorf("unknown word: got %v, want an error naming word 6", err)
	}
}

func TestDerivedKeysAreDistinct(t *testing.T) {
	roots := NewMasterKeys()
	journal := roots.JournalKeys()
	if bytes.Equal(journal.AES, journal.XChaCha) || bytes.Equal(journal.AES, journal.V1) || bytes.Equal(journal.AES, roots.A[:]) {
		t.Fatal("derived keys must differ from each other and from the Master Keys")
	}
	if !bytes.Equal(journal.XChaCha, roots.JournalKeys().XChaCha) {
		t.Fatal("derivation must be deterministic")
	}
	// Each layer's key comes from its own root alone.
	other := MasterKeys{A: roots.A, B: NewMasterKey(), Roots: 2}
	if !bytes.Equal(other.JournalKeys().AES, journal.AES) || bytes.Equal(other.JournalKeys().XChaCha, journal.XChaCha) {
		t.Fatal("the AES key depends on B, or the XChaCha key doesn't")
	}
	if old := (MasterKeys{A: roots.A, Roots: 1}).JournalKeys(); old.AES != nil || !bytes.Equal(old.V1, journal.V1) {
		t.Fatal("a drive not yet migrated must seal format 1 under today's key")
	}
	if bytes.Equal(roots.BackendKeys("telegram").AES, roots.BackendKeys("b2").AES) || bytes.Equal(roots.BackendKeys("telegram").AES, journal.AES) {
		t.Error("backend keys must differ from each other and from the Journal's")
	}
}

func TestWrapDataKeys(t *testing.T) {
	roots := NewMasterKeys()
	dk := NewDataKeys(roots)
	wrapped, err := WrapDataKeys(roots, []byte("version-1"), dk)
	if err != nil {
		t.Fatal(err)
	}
	if len(wrapped) != 133 || wrapped[0] != 2 || bytes.Contains(wrapped, dk.AES) || bytes.Contains(wrapped, dk.XChaCha) {
		t.Fatalf("wrapped is %d bytes: %x", len(wrapped), wrapped)
	}
	got, err := UnwrapDataKeys(roots, []byte("version-1"), wrapped)
	if err != nil || !bytes.Equal(got.AES, dk.AES) || !bytes.Equal(got.XChaCha, dk.XChaCha) || got.V1 != nil {
		t.Fatalf("unwrap failed: %v", err)
	}
	for name, attempt := range map[string]struct {
		roots   MasterKeys
		version string
		wrapped []byte
	}{
		"another Version": {roots, "version-2", wrapped},
		"another A":       {MasterKeys{A: NewMasterKey(), B: roots.B, Roots: 2}, "version-1", wrapped},
		"another B":       {MasterKeys{A: roots.A, B: NewMasterKey(), Roots: 2}, "version-1", wrapped},
		"A alone":         {MasterKeys{A: roots.A, Roots: 1}, "version-1", wrapped},
		"truncated":       {roots, "version-1", wrapped[:132]},
	} {
		if _, err := UnwrapDataKeys(attempt.roots, []byte(attempt.version), attempt.wrapped); err == nil {
			t.Errorf("%s: unwrapped", name)
		}
	}

	// A drive not yet migrated wraps one key as before, and still unwraps
	// once it has B.
	old := MasterKeys{A: roots.A, Roots: 1}
	dk = NewDataKeys(old)
	wrapped, err = WrapDataKeys(old, []byte("version-1"), dk)
	if err != nil || dk.AES != nil || wrapped[0] != seal.FormatV1 {
		t.Fatalf("old drive wrapped %x: %v", wrapped[:1], err)
	}
	if got, err := UnwrapDataKeys(roots, []byte("version-1"), wrapped); err != nil || !bytes.Equal(got.V1, dk.V1) {
		t.Errorf("old wrap after migration: %v", err)
	}
}

func TestMasterKeysBytes(t *testing.T) {
	for _, roots := range []MasterKeys{NewMasterKeys(), {A: NewMasterKey(), Roots: 1}} {
		if got := MasterKeysFrom(roots.Bytes()); got != roots {
			t.Errorf("round trip of a %d-byte form", len(roots.Bytes()))
		}
		if stored := roots.Bytes(); int(stored[0]) != roots.Roots {
			t.Errorf("Bytes starts with %d, want the root count %d", stored[0], roots.Roots)
		}
	}
	// A length that doesn't match the root count is refused, not guessed at.
	for _, stored := range [][]byte{append([]byte{1}, make([]byte, 64)...), append([]byte{2}, make([]byte, 32)...), append([]byte{3}, make([]byte, 96)...)} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("MasterKeysFrom took %d bytes with count %d", len(stored), stored[0])
				}
			}()
			MasterKeysFrom(stored)
		}()
	}
}

func TestKeyCheck(t *testing.T) {
	key := NewMasterKey()
	sealed, err := sealKeyCheckV1(key)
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
	if got, err := ParseRecoveryPhrases([]byte(" " + strings.ToUpper(a) + " ")); err != nil || got != (MasterKeys{A: roots.A, Roots: 1}) {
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
		"wrong A": {MasterKeys{A: other.A, B: roots.B, Roots: 2}, ErrWrongKeyA},
		"wrong B": {MasterKeys{A: roots.A, B: other.B, Roots: 2}, ErrWrongKeyB},
		"swapped": {MasterKeys{A: roots.B, B: roots.A, Roots: 2}, ErrWrongKeyA},
		"A alone": {MasterKeys{A: roots.A, Roots: 1}, ErrPhraseCount},
	} {
		if err := checks.Verify(test.roots); err != test.want {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
	if ErrWrongKeyB.Error() != "keys: wrong recovery phrase B" || !errors.Is(ErrWrongKeyB, ErrWrongKey) {
		t.Errorf("ErrWrongKeyB = %q", ErrWrongKeyB)
	}

	// A drive not yet migrated checks A alone against its old check.
	v1, _ := sealKeyCheckV1(roots.A)
	old := KeyChecks{V1: v1}
	if err := old.Verify(MasterKeys{A: roots.A, Roots: 1}); err != nil || old.Phrases() != 1 || old.Empty() {
		t.Errorf("old drive: %v", err)
	}
	if err := old.Verify(roots); err != ErrPhraseCount {
		t.Errorf("two phrases for an old drive: %v", err)
	}
	if !(KeyChecks{}).Empty() {
		t.Error("no checks is not Empty")
	}
}

func sealKeyCheckV1(key MasterKey) ([]byte, error) {
	return seal.Seal(key.CheckKeys(), Epoch, seal.Context(purposeKeyCheck), keyCheckPlaintext)
}

func parseRecoveryPhrase(phrase []byte) (MasterKey, error) {
	words := bytes.Fields(bytes.ToLower(phrase))
	if len(words) != phraseLength {
		return MasterKey{}, fmt.Errorf("keys: a recovery phrase has %d words, got %d", phraseLength, len(words))
	}
	return parseWords(words)
}
