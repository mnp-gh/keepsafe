package keys

import (
	"errors"
	"strings"
	"testing"
)

func TestMasterKeyCPhrases(t *testing.T) {
	key := NewMasterKeyC()
	phrases := key.RecoveryPhrases()
	lines := strings.Split(phrases, "\n")
	if len(lines) != 2 || len(strings.Fields(lines[0])) != 24 || len(strings.Fields(lines[1])) != 24 || len(key.Words()) != 48 {
		t.Fatalf("not two 24-word phrases: %q", phrases)
	}
	if got, err := ParseRecoveryPhraseC([]byte(" " + strings.ToUpper(phrases) + "\n")); err != nil || got != key {
		t.Fatalf("round trip: %v", err)
	}
	// Each half is an ordinary phrase with its own checksum.
	if half, err := parseRecoveryPhrase([]byte(lines[1])); err != nil || [32]byte(key[32:]) != half {
		t.Fatalf("C2 is not a standard phrase: %v", err)
	}

	words := key.Words()
	// swapIn swaps two neighbouring words of one half, the first pair from
	// `from` that its checksum refuses: an 8-bit checksum lets about 1 swap
	// in 256 through, and equal words swap to the same phrase.
	swapIn := func(from int) string {
		for i := from; i < from+23; i++ {
			w := append([]string(nil), words...)
			w[i], w[i+1] = w[i+1], w[i]
			if _, err := parseRecoveryPhrase([]byte(strings.Join(w[from:from+24], " "))); err != nil {
				return strings.Join(w, " ")
			}
		}
		t.Fatal("no swap the checksum refuses")
		return ""
	}
	for name, test := range map[string]struct {
		phrase string
		half   string
	}{
		"C1 words swapped": {swapIn(0), "phrase C1"},
		"C2 words swapped": {swapIn(24), "phrase C2"},
		"24 words":         {lines[0], "48 words"},
	} {
		if _, err := ParseRecoveryPhraseC([]byte(test.phrase)); err == nil || !strings.Contains(err.Error(), test.half) {
			t.Errorf("%s: %v, want it to name %q", name, err, test.half)
		}
	}
}

func TestKeyCheckC(t *testing.T) {
	key := NewMasterKeyC()
	check, err := SealKeyCheckC(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyKeyCheckC(key, check); err != nil {
		t.Fatalf("right key: %v", err)
	}
	other := key
	other[63] ^= 1
	if err := VerifyKeyCheckC(other, check); !errors.Is(err, ErrWrongKeyC) || !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong key: %v", err)
	}
	if err := VerifyKeyCheckC(key, check[:10]); !errors.Is(err, ErrWrongKeyC) {
		t.Fatalf("short check: %v", err)
	}
}
