package keys

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"

	"golang.org/x/crypto/chacha20poly1305"
)

// MasterKeys are a drive's roots (#246): A roots every AES-256-GCM layer
// and B every XChaCha20-Poly1305 layer, so breaking one cipher (and HKDF)
// reveals nothing sealed under the other. Roots says how many are set: 2, or
// 1 on a drive not yet migrated (#257), which has only A, its old single
// Master Key. It is explicit, never inferred from a length, so a third root
// (#250) can't be mistaken for another.
type MasterKeys struct {
	A, B  MasterKey
	Roots int
}

// Two says the drive has both A and B.
func (keys MasterKeys) Two() bool { return keys.Roots >= 2 }

// NewMasterKeys generates both roots for a brand-new drive.
func NewMasterKeys() MasterKeys {
	return MasterKeys{A: NewMasterKey(), B: NewMasterKey(), Roots: 2}
}

// Clear zeroes both keys.
func (keys *MasterKeys) Clear() {
	clear(keys.A[:])
	clear(keys.B[:])
}

// ParseRecoveryPhrases reads Recovery Phrase A, then B if there is one: 24
// or 48 words, with case and whitespace as ParseRecoveryPhrase allows.
func ParseRecoveryPhrases(phrases []byte) (MasterKeys, error) {
	lower := bytes.ToLower(phrases)
	defer clear(lower)
	words := bytes.Fields(lower)
	if len(words) != phraseLength && len(words) != 2*phraseLength {
		return MasterKeys{}, fmt.Errorf("keys: Recovery Phrases have %d or %d words, got %d", phraseLength, 2*phraseLength, len(words))
	}
	a, err := parseWords(words[:phraseLength])
	if err != nil || len(words) == phraseLength {
		return MasterKeys{A: a, Roots: 1}, err
	}
	b, err := parseWords(words[phraseLength:])
	if err != nil {
		clear(a[:])
		return MasterKeys{}, fmt.Errorf("phrase B: %w", err)
	}
	return MasterKeys{A: a, B: b, Roots: 2}, nil
}

// KeyChecks let Unlock tell right Recovery Phrases from wrong ones before
// doing anything else. A two-root drive has A and B, each sealed with its own
// cipher only, so neither check involves the other root. A drive not yet
// migrated has V1, the check SealKeyCheck made. C, on a drive with secure
// Compartments, is checked on its own when they are opened (#299).
type KeyChecks struct{ V1, A, B, C []byte }

var (
	// ErrWrongKeyA and ErrWrongKeyB say which of two phrases is wrong.
	ErrWrongKeyA = fmt.Errorf("%w A", ErrWrongKey)
	ErrWrongKeyB = fmt.Errorf("%w B", ErrWrongKey)
	// ErrPhraseCount means one phrase for a two-root drive, or two for one
	// not yet migrated.
	ErrPhraseCount = errors.New("keys: wrong number of Recovery Phrases for this drive")
)

const (
	checkKeyALabel = "keepsafe/v2/key-check-a"
	checkKeyBLabel = "keepsafe/v2/key-check-b"
)

// SealKeyChecks makes the checks `keepsafe init` writes for a two-root drive:
// A's with AES-256-GCM only, B's with XChaCha20-Poly1305 only, each a random
// nonce then the sealed keyCheckPlaintext.
func SealKeyChecks(keys MasterKeys) KeyChecks {
	return KeyChecks{A: sealCheck(aesGCM(keys.A)), B: sealCheck(xChaCha(keys.B))}
}

// Empty says `keepsafe init` has not run.
func (checks KeyChecks) Empty() bool { return checks.V1 == nil && checks.A == nil }

// Phrases is how many Recovery Phrases the drive has.
func (checks KeyChecks) Phrases() int {
	if checks.B != nil {
		return 2
	}
	return 1
}

// Verify reports whether keys are this drive's, naming the wrong phrase on a
// two-root drive.
func (checks KeyChecks) Verify(keys MasterKeys) error {
	switch {
	case keys.Two() != (checks.B != nil):
		return ErrPhraseCount
	case !keys.Two():
		return VerifyKeyCheck(keys.A, checks.V1)
	case !openCheck(aesGCM(keys.A), checks.A):
		return ErrWrongKeyA
	case !openCheck(xChaCha(keys.B), checks.B):
		return ErrWrongKeyB
	}
	return nil
}

func aesGCM(a MasterKey) cipher.AEAD {
	block, err := aes.NewCipher(a.derive(checkKeyALabel))
	if err != nil {
		panic(err) // a 32-byte key always makes a cipher
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return aead
}

func xChaCha(b MasterKey) cipher.AEAD {
	aead, err := chacha20poly1305.NewX(b.derive(checkKeyBLabel))
	if err != nil {
		panic(err)
	}
	return aead
}

func sealCheck(aead cipher.AEAD) []byte {
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	return aead.Seal(nonce, nonce, keyCheckPlaintext, nil)
}

func openCheck(aead cipher.AEAD, sealed []byte) bool {
	if len(sealed) < aead.NonceSize() {
		return false
	}
	plaintext, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], nil)
	return err == nil && bytes.Equal(plaintext, keyCheckPlaintext)
}

// Bytes is the root count in one byte, then A, then B on a two-root drive,
// for guarded memory. Clear it after.
func (keys MasterKeys) Bytes() []byte {
	stored := append(make([]byte, 0, 1+2*len(keys.A)), byte(keys.Roots))
	stored = append(stored, keys.A[:]...)
	if keys.Two() {
		stored = append(stored, keys.B[:]...)
	}
	return stored
}

// MasterKeysFrom reads back what Bytes gave. Anything else is a programming
// error, since Bytes' output never leaves the process.
func MasterKeysFrom(stored []byte) MasterKeys {
	keys := MasterKeys{Roots: int(stored[0])}
	if keys.Roots < 1 || keys.Roots > 2 || len(stored) != 1+keys.Roots*len(keys.A) {
		panic("keys: not the Bytes of MasterKeys")
	}
	copy(keys.A[:], stored[1:])
	if keys.Two() {
		copy(keys.B[:], stored[1+len(keys.A):])
	}
	return keys
}

// RecoveryPhrases writes A, then B on a two-root drive, one per line: what
// Unlock takes.
func (keys MasterKeys) RecoveryPhrases() string {
	if !keys.Two() {
		return keys.A.RecoveryPhrase()
	}
	return keys.A.RecoveryPhrase() + "\n" + keys.B.RecoveryPhrase()
}

const (
	transportSeedALabel = "keepsafe/v2/transport-seed-a"
	transportSeedBLabel = "keepsafe/v2/transport-seed-b"
)

var transportSeedContext = []byte("keepsafe transport seed")

// NewTransportSeeds makes the seeds of a two-root drive's transport key
// pairs A and B (#247): random, so nothing used for connections from outside
// descends from a Master Key.
func NewTransportSeeds() (a, b []byte) { return random32(), random32() }

// SealTransportSeeds seals pair A's seed with AES-256-GCM alone under a key
// from Master Key A, and B's with XChaCha20-Poly1305 alone under a key from
// B, as each is kept on disk.
func SealTransportSeeds(keys MasterKeys, a, b []byte) (sealedA, sealedB []byte) {
	return sealWith(transportAEAD(aes256(keys.A.derive(transportSeedALabel))), a), sealWith(transportAEAD(chacha(keys.B.derive(transportSeedBLabel))), b)
}

// OpenTransportSeeds reverses SealTransportSeeds, giving A's seed then B's.
// Clear them when done.
func OpenTransportSeeds(keys MasterKeys, sealedA, sealedB []byte) ([]byte, error) {
	a, errA := openWith(transportAEAD(aes256(keys.A.derive(transportSeedALabel))), sealedA)
	b, errB := openWith(transportAEAD(chacha(keys.B.derive(transportSeedBLabel))), sealedB)
	if err := errors.Join(errA, errB); err != nil || len(a) != 32 || len(b) != 32 {
		clear(a)
		clear(b)
		return nil, errors.Join(errors.New("keys: transport seeds don't open"), err)
	}
	return append(a, b...), nil
}

func transportAEAD(aead cipher.AEAD, err error) cipher.AEAD {
	if err != nil {
		panic(err) // a 32-byte key always makes a cipher
	}
	return aead
}

func aes256(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func chacha(key []byte) (cipher.AEAD, error) { return chacha20poly1305.NewX(key) }

func sealWith(aead cipher.AEAD, plaintext []byte) []byte {
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	return aead.Seal(nonce, nonce, plaintext, transportSeedContext)
}

func openWith(aead cipher.AEAD, sealed []byte) ([]byte, error) {
	if len(sealed) < aead.NonceSize() {
		return nil, errors.New("keys: too short")
	}
	return aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], transportSeedContext)
}
