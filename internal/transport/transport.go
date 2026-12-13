// Package transport carries a browser's Session Secret to the Gateway and
// derives the keys that seal uploads and downloads in transit (ADR-0006).
// Nothing here is ever stored: HPKE appears only in transport.
package transport

import (
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/sha256"
	"errors"

	"github.com/mnp-gh/keepsafe/internal/seal"
)

// SecretSize is the length of a Session Secret.
const SecretSize = 32

// Direction says which way a derived key's data travels. Each has its own
// label, so an upload key can never equal a download key.
type Direction string

const (
	Upload   Direction = "upload"
	Download Direction = "download"
)

const (
	wrapLabel   = "keepsafe/v1/session-secret"
	deriveLabel = "keepsafe/v1/transport/"
)

// ErrMalformed means a wrapped Session Secret did not unwrap to a secret.
var ErrMalformed = errors.New("transport: malformed Session Secret")

// The suite is fixed: hybrid post-quantum KEM, HKDF-SHA256, AES-256-GCM.
var (
	kdf  = hpke.HKDFSHA256()
	aead = hpke.AES256GCM()
)

// info binds a wrapped secret to the Owner's Access identity.
func info(identity string) []byte {
	return seal.Context(wrapLabel, []byte(identity))
}

// Wrap seals sessionSecret to the Gateway's transport public key, as the
// browser does. Only the Gateway can unwrap it, and only for identity.
func Wrap(publicKey, sessionSecret []byte, identity string) ([]byte, error) {
	if len(sessionSecret) != SecretSize {
		return nil, ErrMalformed
	}
	pub, err := hpke.MLKEM768X25519().NewPublicKey(publicKey)
	if err != nil {
		return nil, err
	}
	return hpke.Seal(pub, kdf, aead, info(identity), sessionSecret)
}

// Unwrap reverses Wrap on the Gateway. It fails if the key, the identity or
// any byte of wrapped is wrong.
func Unwrap(privateKey hpke.PrivateKey, wrapped []byte, identity string) ([]byte, error) {
	if privateKey.KEM().ID() != hpke.MLKEM768X25519().ID() {
		return nil, errors.New("transport: not an MLKEM768X25519 key")
	}
	secret, err := hpke.Open(privateKey, kdf, aead, info(identity), wrapped)
	if err != nil {
		return nil, err
	}
	if len(secret) != SecretSize {
		return nil, ErrMalformed
	}
	return secret, nil
}

// Key derives the key that seals one object travelling in one direction.
func Key(sessionSecret []byte, direction Direction, objectID []byte) []byte {
	// HKDF-Expand cannot fail for a 32-byte output from SHA-256.
	key, err := hkdf.Key(sha256.New, sessionSecret, nil, string(seal.Context(deriveLabel+string(direction), objectID)), seal.KeySize)
	if err != nil {
		panic(err)
	}
	return key
}
