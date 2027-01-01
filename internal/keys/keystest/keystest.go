// Package keystest makes key material in older formats for tests.
package keystest

import (
	"obsignet/internal/keys"
	"obsignet/internal/seal"
)

// SealKeyCheckV1 makes a key check as a drive from before the two roots
// (ADR-0016) kept it.
func SealKeyCheckV1(key keys.MasterKey) ([]byte, error) {
	return seal.Seal(key.CheckKeys(), keys.Epoch, seal.Context("key-check"), []byte("keepsafe key check"))
}
