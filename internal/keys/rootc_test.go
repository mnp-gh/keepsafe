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
	if half, err := ParseRecoveryPhrase([]byte(lines[1])); err != nil || [32]byte(key[32:]) != half {
		t.Fatalf("C2 is not a standard phrase: %v", err)
	}

	words := key.Words()
	swap := func(i, j int) string {
		w := append([]string(nil), words...)
		w[i], w[j] = w[j], w[i]
		return strings.Join(w, " ")
	}
	for name, test := range map[string]struct {
		phrase string
		half   string
	}{
		"C1 words swapped": {swap(0, 1), "phrase C1"},
		"C2 words swapped": {swap(30, 31), "phrase C2"},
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
