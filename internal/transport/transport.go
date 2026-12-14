// Package transport carries a browser's Session Secret to the Gateway and
// derives the keys that seal uploads and downloads in transit (ADR-0006). It
// also carries the Recovery Phrase to a Locked Gateway (ADR-0008).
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
	phraseLabel = "keepsafe/v1/recovery-phrase"
	deriveLabel = "keepsafe/v1/transport/"
)

// ErrMalformed means a wrapped Session Secret did not unwrap to a secret.
var ErrMalformed = errors.New("transport: malformed Session Secret")

// The suite is fixed: hybrid post-quantum KEM, HKDF-SHA256, AES-256-GCM.
var (
	kdf  = hpke.HKDFSHA256()
	aead = hpke.AES256GCM()
)

// Wrap seals sessionSecret to the Gateway's transport public key, as the
// browser does. Only the Gateway can unwrap it, and only for identity.
func Wrap(publicKey, sessionSecret []byte, identity string) ([]byte, error) {
	if len(sessionSecret) != SecretSize {
		return nil, ErrMalformed
	}
	return wrap(publicKey, wrapLabel, identity, sessionSecret)
}

// Unwrap reverses Wrap on the Gateway. It fails if the key, the identity or
// any byte of wrapped is wrong.
func Unwrap(privateKey hpke.PrivateKey, wrapped []byte, identity string) ([]byte, error) {
	secret, err := unwrap(privateKey, wrapLabel, identity, wrapped)
	if err != nil {
		return nil, err
	}
	if len(secret) != SecretSize {
		return nil, ErrMalformed
	}
	return secret, nil
}

// WrapRecoveryPhrase seals the Recovery Phrase to the Gateway's Unlock Key,
// as the browser does (ADR-0008). Its own label keeps a wrapped phrase from
// ever being taken for a wrapped Session Secret.
func WrapRecoveryPhrase(unlockPublicKey []byte, phrase, identity string) ([]byte, error) {
	return wrap(unlockPublicKey, phraseLabel, identity, []byte(phrase))
}

// UnwrapRecoveryPhrase reverses WrapRecoveryPhrase on the Gateway.
func UnwrapRecoveryPhrase(unlockKey hpke.PrivateKey, wrapped []byte, identity string) (string, error) {
	phrase, err := unwrap(unlockKey, phraseLabel, identity, wrapped)
	return string(phrase), err
}

// wrap seals plaintext to publicKey, binding label and the Owner's Access
// identity in the HPKE info.
func wrap(publicKey []byte, label, identity string, plaintext []byte) ([]byte, error) {
	pub, err := hpke.MLKEM768X25519().NewPublicKey(publicKey)
	if err != nil {
		return nil, err
	}
	return hpke.Seal(pub, kdf, aead, seal.Context(label, []byte(identity)), plaintext)
}

func unwrap(privateKey hpke.PrivateKey, label, identity string, wrapped []byte) ([]byte, error) {
	if privateKey.KEM().ID() != hpke.MLKEM768X25519().ID() {
		return nil, errors.New("transport: not an MLKEM768X25519 key")
	}
	return hpke.Open(privateKey, kdf, aead, seal.Context(label, []byte(identity)), wrapped)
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
