// Package keys holds the drive's key hierarchy (ADR-0002, ADR-0004):
//
//	Recovery Phrase ── 24 words ──► Master Key
//	  ├─► Journal key ──► seals Journal records and Snapshots
//	  ├─► Compartment keys ──► seal each Compartment's header and Journal (ADR-0010)
//	  ├─► wrap key    ──► seals each Version's random Data Key
//	  ├─► Store names ──► find the Content and Journal Stores (ADR-0009)
//	  ├─► backend keys ──► seal each Storage Backend's credentials (ADR-0005)
//	  └─► transport key pair ──► receives browsers' Session Secrets (ADR-0006)
//
// The Master Key is never written anywhere; its only lasting form is the
// Owner's Recovery Phrase.
package keys

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"keepsafe/internal/seal"
)

// Epoch is the Master Key generation. v1 drives only ever use epoch 1; a later
// Rekey would introduce epoch 2 and re-wrap Data Keys under it.
const Epoch uint32 = 1

const (
	journalKeyLabel = "keepsafe/v1/journal"
	wrapKeyLabel    = "keepsafe/v1/data-key-wrap"
	backendKeyLabel = "keepsafe/v1/backend/"
	checkKeyLabel   = "keepsafe/v1/key-check"
	transportLabel  = "keepsafe/v1/transport-kem"
	contentLabel    = "keepsafe/v1/store-name/content"
	journalLabel    = "keepsafe/v1/store-name/journal"
	stagingLabel    = "keepsafe/v1/staging"
	dedupLabel      = "keepsafe/v1/dedup"

	compartmentHeaderLabel  = "keepsafe/v1/compartment-header"
	compartmentJournalLabel = "keepsafe/v1/compartment-journal/"

	purposeDataKey  = "data-key"
	purposeKeyCheck = "key-check"
)

// MasterKey is the 256-bit key everything else derives from.
type MasterKey [32]byte

// NewMasterKey generates a Master Key for a brand-new drive.
func NewMasterKey() MasterKey {
	var key MasterKey
	rand.Read(key[:])
	return key
}

func (key MasterKey) derive(label string) []byte {
	// HKDF-Expand cannot fail for a 32-byte output from SHA-256.
	derived, err := hkdf.Key(sha256.New, key[:], nil, label, seal.KeySize)
	if err != nil {
		panic(err)
	}
	return derived
}

// JournalKey seals Journal records and Snapshots.
func (key MasterKey) JournalKey() []byte { return key.derive(journalKeyLabel) }

// CompartmentHeaderKey seals every Compartment's header, which is how a
// rebuild recognises a Compartment's Journal Store.
func (key MasterKey) CompartmentHeaderKey() []byte { return key.derive(compartmentHeaderLabel) }

// CompartmentJournalKey seals one Compartment's Journal, so its records open
// in no other Journal.
func (key MasterKey) CompartmentJournalKey(id string) []byte {
	return key.derive(compartmentJournalLabel + id)
}

// BackendKey seals the credentials a Storage Backend keeps on the Gateway's
// disk, such as Telegram's session (ADR-0005). Each backend, by its config
// name, gets a key of its own.
func (key MasterKey) BackendKey(backend string) []byte { return key.derive(backendKeyLabel + backend) }

// StagingKey seals the Staging Manifest on the Gateway's disk.
func (key MasterKey) StagingKey() []byte { return key.derive(stagingLabel) }

// DedupKey keys the hash of each Version's plaintext, so identical saves
// can share Chunks while the Storage Backend can't test guesses of content.
func (key MasterKey) DedupKey() []byte { return key.derive(dedupLabel) }

// ContentStoreName and JournalStoreName name the drive's two Stores
// (ADR-0007). They look random to the Storage Backend, but a Gateway
// starting from an empty disk can work them out again from the Recovery
// Phrase.
func (key MasterKey) ContentStoreName() string { return key.storeName(contentLabel) }
func (key MasterKey) JournalStoreName() string { return key.storeName(journalLabel) }

func (key MasterKey) storeName(label string) string {
	return hex.EncodeToString(key.derive(label)[:8])
}

// TransportKey is the Gateway's HPKE key pair (MLKEM768X25519). Browsers wrap
// their Session Secret to its public half.
func (key MasterKey) TransportKey() (hpke.PrivateKey, error) {
	return TransportKeyFrom(key.TransportSeed())
}

// TransportSeed is what the transport key pair is derived from, for a
// caller that keeps it in guarded memory rather than the Master Key (#204).
// Clear it when done with it.
func (key MasterKey) TransportSeed() []byte { return key.derive(transportLabel) }

// TransportKeyFrom derives the transport key pair from its seed.
func TransportKeyFrom(seed []byte) (hpke.PrivateKey, error) {
	return hpke.MLKEM768X25519().DeriveKeyPair(seed)
}

// NewUnlockKey makes a random Unlock Key (ADR-0008). Unlike every other key
// it is not derived from the Master Key, so a Locked Gateway can use it.
func NewUnlockKey() (hpke.PrivateKey, error) {
	return hpke.MLKEM768X25519().GenerateKey()
}

// ParseUnlockKey reads an Unlock Key back from its Bytes, as stored in the
// data directory.
func ParseUnlockKey(stored []byte) (hpke.PrivateKey, error) {
	return hpke.MLKEM768X25519().NewPrivateKey(stored)
}

// Fingerprint is the short form of a public key (the transport key's or the
// Unlock Key's) that the Owner compares by eye: the first 128 bits of its
// SHA-256, in groups of four.
func Fingerprint(publicKey []byte) string {
	sum := sha256.Sum256(publicKey)
	digits := hex.EncodeToString(sum[:16])
	var groups []string
	for i := 0; i < len(digits); i += 4 {
		groups = append(groups, digits[i:i+4])
	}
	return strings.Join(groups, "-")
}

// keyCheckPlaintext is public on purpose: the check proves the key, not a secret.
var keyCheckPlaintext = []byte("keepsafe key check")

// SealKeyCheck makes the small file `keepsafe init` writes so that Unlock can
// tell a wrong Recovery Phrase from a right one before doing anything else.
func SealKeyCheck(key MasterKey) ([]byte, error) {
	return seal.Seal(seal.Keys{V1: key.derive(checkKeyLabel)}, Epoch, seal.Context(purposeKeyCheck), keyCheckPlaintext)
}

// ErrWrongKey means the key does not open the key check.
var ErrWrongKey = errors.New("keys: wrong recovery phrase")

// VerifyKeyCheck reports whether key is the Master Key that sealed sealed.
func VerifyKeyCheck(key MasterKey, sealed []byte) error {
	plaintext, err := seal.OpenBytes(seal.Keys{V1: key.derive(checkKeyLabel)}, seal.Context(purposeKeyCheck), sealed)
	if err != nil || !bytes.Equal(plaintext, keyCheckPlaintext) {
		return ErrWrongKey
	}
	return nil
}

// DataKey is the random key that seals one Version's Chunks.
type DataKey [32]byte

// NewDataKey generates the Data Key for a new Version. A Data Key must never
// seal content for more than one Version.
func NewDataKey() DataKey {
	var key DataKey
	rand.Read(key[:])
	return key
}

// WrapDataKey seals dataKey under the Master Key for storage in the Version's
// Journal record. The result names the Master Key Epoch in its header and only
// unwraps for the same versionID.
func WrapDataKey(masterKey MasterKey, versionID []byte, dataKey DataKey) ([]byte, error) {
	return seal.Seal(seal.Keys{V1: masterKey.derive(wrapKeyLabel)}, Epoch, seal.Context(purposeDataKey, versionID), dataKey[:])
}

// UnwrapDataKey reverses WrapDataKey.
func UnwrapDataKey(masterKey MasterKey, versionID, wrapped []byte) (DataKey, error) {
	plaintext, err := seal.OpenBytes(seal.Keys{V1: masterKey.derive(wrapKeyLabel)}, seal.Context(purposeDataKey, versionID), wrapped)
	if err != nil {
		return DataKey{}, err
	}
	var dataKey DataKey
	if len(plaintext) != len(dataKey) {
		return DataKey{}, seal.ErrMalformed
	}
	copy(dataKey[:], plaintext)
	return dataKey, nil
}
