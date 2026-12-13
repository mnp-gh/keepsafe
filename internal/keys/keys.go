// Package keys holds the drive's key hierarchy (ADR-0002, ADR-0004):
//
//	Recovery Phrase ── 24 words ──► Master Key
//	  ├─► Journal key ──► seals Journal records and Snapshots
//	  └─► wrap key    ──► seals each Version's random Data Key
//
// The Master Key is never written anywhere; its only lasting form is the
// Owner's Recovery Phrase.
package keys

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"

	"github.com/mnp-gh/keepsafe/internal/seal"
)

// Epoch is the Master Key generation. v1 drives only ever use epoch 1; a later
// Rekey would introduce epoch 2 and re-wrap Data Keys under it.
const Epoch uint32 = 1

const (
	journalKeyLabel = "keepsafe/v1/journal"
	wrapKeyLabel    = "keepsafe/v1/data-key-wrap"

	purposeDataKey = "data-key"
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
	return seal.Seal(masterKey.derive(wrapKeyLabel), Epoch, seal.Context(purposeDataKey, versionID), dataKey[:])
}

// UnwrapDataKey reverses WrapDataKey.
func UnwrapDataKey(masterKey MasterKey, versionID, wrapped []byte) (DataKey, error) {
	plaintext, _, err := seal.OpenBytes(masterKey.derive(wrapKeyLabel), seal.Context(purposeDataKey, versionID), wrapped)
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
