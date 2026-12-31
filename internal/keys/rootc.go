package keys

import (
	"bytes"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha3"
	"fmt"
	"strings"

	"obsignet/internal/seal"
)

// MasterKeyC is the third root (#250): 512 random bits that root every
// Keccak layer of the drive's secure Compartments, and nothing else. Its
// tree uses SHA-3 alone, so no break of AES, ChaCha or SHA-256 reaches it.
// It is written as two standard 24-word phrases, C1 then C2, each with its
// own checksum. A + B Unlock the drive; C is typed only to open the secure
// Compartments, and never kept in a passkey record.
type MasterKeyC [2 * len(MasterKey{})]byte

// NewMasterKeyC generates Master Key C, made with the drive's first secure
// Compartment.
func NewMasterKeyC() MasterKeyC {
	var key MasterKeyC
	rand.Read(key[:])
	return key
}

// Clear zeroes the key.
func (key *MasterKeyC) Clear() { clear(key[:]) }

// RecoveryPhrases writes C1, then C2, one per line.
func (key MasterKeyC) RecoveryPhrases() string {
	return MasterKey(key[:32]).RecoveryPhrase() + "\n" + MasterKey(key[32:]).RecoveryPhrase()
}

// Words is phrase C as 48 words, C1's then C2's, for checking the ones the
// Owner types back.
func (key MasterKeyC) Words() []string {
	return strings.Fields(key.RecoveryPhrases())
}

// ParseRecoveryPhraseC reads phrases C1 and C2, 48 words, with case and
// whitespace as ParseRecoveryPhrase allows. A typo is reported in its half.
func ParseRecoveryPhraseC(phrase []byte) (MasterKeyC, error) {
	lower := bytes.ToLower(phrase)
	defer clear(lower)
	words := bytes.Fields(lower)
	if len(words) != 2*phraseLength {
		return MasterKeyC{}, fmt.Errorf("keys: Recovery Phrase C has %d words, got %d", 2*phraseLength, len(words))
	}
	c1, err := parseWords(words[:phraseLength])
	if err != nil {
		return MasterKeyC{}, fmt.Errorf("phrase C1: %w", err)
	}
	defer clear(c1[:])
	c2, err := parseWords(words[phraseLength:])
	if err != nil {
		return MasterKeyC{}, fmt.Errorf("phrase C2: %w", err)
	}
	defer clear(c2[:])
	var key MasterKeyC
	copy(key[:], c1[:])
	copy(key[32:], c2[:])
	return key, nil
}

// derive is HKDF-SHA3-512 of C for label: a 512-bit Keccak key.
func (key MasterKeyC) derive(label string) []byte {
	derived, err := hkdf.Key(sha3.New512, key[:], nil, label, seal.KeccakKeySize)
	if err != nil {
		panic(err) // HKDF-Expand can't fail for 64 bytes of SHA3-512
	}
	return derived
}

// Labels say keepsafe, the name before #185, on purpose: they are stored formats.
const checkKeyCLabel = "keepsafe/v2/key-check-c"

// ErrWrongKeyC means phrase C is well-formed but not this drive's.
var ErrWrongKeyC = fmt.Errorf("%w C", ErrWrongKey)

// SealKeyCheckC makes key-check-c: the known constant sealed with the Keccak
// layer alone under a key from C, so checking C involves neither A nor B.
func SealKeyCheckC(key MasterKeyC) ([]byte, error) {
	return seal.SealKeccak(key.derive(checkKeyCLabel), seal.Context(purposeKeyCheck), keyCheckPlaintext)
}

// VerifyKeyCheckC reports whether key is the Master Key C that sealed check.
func VerifyKeyCheckC(key MasterKeyC, check []byte) error {
	opened, err := seal.OpenKeccak(key.derive(checkKeyCLabel), seal.Context(purposeKeyCheck), check)
	if err != nil || !bytes.Equal(opened, keyCheckPlaintext) {
		return ErrWrongKeyC
	}
	return nil
}
