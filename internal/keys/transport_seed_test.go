package keys

import (
	"bytes"
	"testing"
)

func TestTransportSeeds(t *testing.T) {
	roots := NewMasterKeys()
	a, b := NewTransportSeeds()
	sealedA, sealedB := SealTransportSeeds(roots, a, b)
	seeds, err := OpenTransportSeeds(roots, sealedA, sealedB)
	if err != nil || !bytes.Equal(seeds, append(append([]byte(nil), a...), b...)) {
		t.Fatalf("OpenTransportSeeds = %v", err)
	}
	if bytes.Contains(sealedA, a) || bytes.Contains(sealedB, b) {
		t.Error("a seed is stored in the clear")
	}
	other := NewMasterKeys()
	for name, keys := range map[string]MasterKeys{"another A": {A: other.A, B: roots.B, Two: true}, "another B": {A: roots.A, B: other.B, Two: true}} {
		if _, err := OpenTransportSeeds(keys, sealedA, sealedB); err == nil {
			t.Errorf("%s opened the seeds", name)
		}
	}
	if _, err := OpenTransportSeeds(roots, sealedB, sealedA); err == nil {
		t.Error("swapped files opened")
	}
}
