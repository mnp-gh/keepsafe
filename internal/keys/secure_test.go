package keys

import (
	"bytes"
	"testing"

	"obsignet/internal/seal"
)

func TestSecureCompartmentKeys(t *testing.T) {
	drive := NewMasterKeys()
	secure := drive.WithC(NewMasterKeyC())
	if secure.Suite() != seal.SuiteKeccak || drive.Suite() != seal.SuiteAESGCMXChaCha {
		t.Fatal("suites")
	}
	if got := MasterKeysFrom(secure.Bytes()); got != secure {
		t.Fatal("Bytes round trip with C")
	}
	if journal := secure.CompartmentJournalKeys("c"); len(journal.Keccak) != seal.KeccakKeySize || !bytes.Equal(journal.AES, drive.CompartmentJournalKeys("c").AES) {
		t.Fatal("a secure Compartment's Journal keys don't add a Keccak key to the drive's")
	}
	if secure.StagingKeys().Keccak == nil || secure.CompartmentNameKeys().Keccak == nil {
		t.Fatal("Staging and name keys without C")
	}
	if header := secure.CompartmentHeaderKeys(); header.Keccak != nil || !bytes.Equal(header.AES, drive.CompartmentHeaderKeys().AES) {
		t.Fatal("the header must stay under A and B, so it is found without C")
	}
	other := drive.WithC(NewMasterKeyC())
	if bytes.Equal(other.CompartmentJournalKeys("c").Keccak, secure.CompartmentJournalKeys("c").Keccak) {
		t.Fatal("the Keccak key doesn't depend on C")
	}
	defer func() {
		if recover() == nil {
			t.Error("WithC on a one-root drive")
		}
	}()
	MasterKeys{A: drive.A, Roots: 1}.WithC(NewMasterKeyC())
}

func TestSecureDataKeys(t *testing.T) {
	drive := NewMasterKeys()
	secure := drive.WithC(NewMasterKeyC())
	dataKeys := NewDataKeys(secure)
	if len(dataKeys.Keccak) != seal.KeccakKeySize {
		t.Fatal("no Keccak Data Key")
	}
	wrapped, err := WrapDataKeys(secure, []byte("v1"), dataKeys)
	if err != nil || wrapped[0] != wrappedSecureFormat {
		t.Fatalf("wrap: %v", err)
	}
	got, err := UnwrapDataKeys(secure, []byte("v1"), wrapped)
	if err != nil || !bytes.Equal(got.AES, dataKeys.AES) || !bytes.Equal(got.XChaCha, dataKeys.XChaCha) || !bytes.Equal(got.Keccak, dataKeys.Keccak) {
		t.Fatalf("unwrap: %v", err)
	}
	tampered := bytes.Clone(wrapped)
	tampered[len(tampered)-1] ^= 1
	ordinary, _ := WrapDataKeys(drive, []byte("v1"), NewDataKeys(drive))
	for name, attempt := range map[string]func() (seal.Keys, error){
		"without C":                  func() (seal.Keys, error) { return UnwrapDataKeys(drive, []byte("v1"), wrapped) },
		"another C":                  func() (seal.Keys, error) { return UnwrapDataKeys(drive.WithC(NewMasterKeyC()), []byte("v1"), wrapped) },
		"another Version":            func() (seal.Keys, error) { return UnwrapDataKeys(secure, []byte("v2"), wrapped) },
		"a changed Keccak wrap":      func() (seal.Keys, error) { return UnwrapDataKeys(secure, []byte("v1"), tampered) },
		"cut short":                  func() (seal.Keys, error) { return UnwrapDataKeys(secure, []byte("v1"), wrapped[:len(wrapped)-1]) },
		"an ordinary Version with C": func() (seal.Keys, error) { return UnwrapDataKeys(secure, []byte("v1"), ordinary) },
	} {
		if _, err := attempt(); err == nil {
			t.Errorf("%s: unwrapped", name)
		}
	}
	if _, err := WrapDataKeys(drive, []byte("v1"), dataKeys); err == nil {
		t.Error("wrapped a Keccak Data Key without C")
	}
}
