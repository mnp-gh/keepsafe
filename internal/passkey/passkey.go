// Package passkey seals the Recovery Phrases for Passkey Unlock (ADR-0013,
// #248) in the browser, through the WebAssembly build. The Gateway keeps the
// sealed record and never opens it.
//
// The key comes from the passkey's user ID, a random 32 bytes the browser
// gave it at setup and every passkey manager returns at sign-in, and from
// its PRF secret when the manager gives one: HKDF over both, split into an
// AES-256-GCM key and an XChaCha20-Poly1305 key for seal format 2. The
// record is bound to the credential, identity and drive it was made for.
package passkey

import (
	"crypto/hkdf"
	"crypto/sha256"
	"errors"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
)

const (
	// Labels say keepsafe, the name before #185, on purpose: they are stored formats.
	aesLabel     = "keepsafe/v2/passkey-unlock/aes"
	xChaChaLabel = "keepsafe/v2/passkey-unlock/xchacha"
	// UserIDSize is the passkey user ID's length; WebAuthn allows up to 64.
	UserIDSize = 32
)

// ErrUserID means the user ID isn't one Obsignet made.
var ErrUserID = errors.New("passkey: the user ID is not 32 bytes")

// Seal seals phrases under the passkey's user ID and, if it gave one, PRF
// secret, bound to bound.
func Seal(userID, prf, bound, phrases []byte) ([]byte, error) {
	sealKeys, err := derive(userID, prf)
	if err != nil {
		return nil, err
	}
	defer sealKeys.Clear()
	return seal.Seal(sealKeys, keys.Epoch, seal.Context("passkey-unlock", bound), phrases)
}

// Open reverses Seal.
func Open(userID, prf, bound, sealed []byte) ([]byte, error) {
	sealKeys, err := derive(userID, prf)
	if err != nil {
		return nil, err
	}
	defer sealKeys.Clear()
	return seal.OpenBytes(sealKeys, seal.Context("passkey-unlock", bound), sealed)
}

func derive(userID, prf []byte) (seal.Keys, error) {
	if len(userID) != UserIDSize {
		return seal.Keys{}, ErrUserID
	}
	secret := append(append([]byte(nil), userID...), prf...)
	defer clear(secret)
	aesKey, err := hkdf.Key(sha256.New, secret, nil, aesLabel, seal.KeySize)
	if err != nil {
		return seal.Keys{}, err
	}
	xChaChaKey, err := hkdf.Key(sha256.New, secret, nil, xChaChaLabel, seal.KeySize)
	if err != nil {
		return seal.Keys{}, err
	}
	return seal.Keys{AES: aesKey, XChaCha: xChaChaKey}, nil
}
