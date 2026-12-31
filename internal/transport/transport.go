// Package transport carries a browser's Session Secret to the Gateway and
// derives the keys that seal uploads and downloads in transit (ADR-0006). It
// also carries the Recovery Phrases to a Locked Gateway (ADR-0008).
// Nothing here is ever stored: HPKE appears only in transport.
//
// A two-root drive (#246) has two Gateway key pairs for each purpose, A and
// B, served one after the other. The browser runs one export-only HPKE
// exchange with each (#247): the AES-256-GCM layer's keys come from A's, the
// XChaCha20-Poly1305 layer's from B's, so breaking one cipher, or one stolen
// private key, opens nothing. Its Session Secret is the two exports, 64
// bytes. A drive not yet migrated serves one key and keeps the single
// exchange, under AES-256-GCM, with a random 32-byte Session Secret.
package transport

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha3"
	"errors"

	"obsignet/internal/seal"
)

// SecretSize is the length of a single Session Secret; a two-key one is
// twice that.
const SecretSize = 32

// The sizes of an MLKEM768X25519 public key and encapsulation.
const (
	publicKeySize = 1216
	encSize       = 1120
)

// Direction says which way a derived key's data travels. Each has its own
// label, so an upload key can never equal a download key.
type Direction string

const (
	Upload   Direction = "upload"
	Download Direction = "download"
)

const (
	// Labels say keepsafe, the name before #185, on purpose: they are stored formats.
	wrapLabel   = "keepsafe/v1/session-secret"
	phraseLabel = "keepsafe/v1/recovery-phrase"
	deriveLabel = "keepsafe/v1/transport/"

	// Two-key handoffs: the HPKE info, then what each exchange exports.
	sessionLabelV2 = "keepsafe/v3/session-secret"
	phrasesLabelV2 = "keepsafe/v3/recovery-phrases"
	aesSuffix      = "/aes"
	xChaChaSuffix  = "/xchacha"
	confirmSuffix  = "/confirm"
	deriveLabelV2  = "keepsafe/v3/transport/"
)

// ErrMalformed means a wrapped Session Secret did not unwrap to a secret.
var ErrMalformed = errors.New("transport: malformed Session Secret")

// ErrKeys means the Gateway public keys are neither one nor two
// MLKEM768X25519 keys, or a handoff doesn't match how many there are.
var ErrKeys = errors.New("transport: expected one or two Gateway public keys")

// A single-key handoff's suite is fixed: hybrid post-quantum KEM,
// HKDF-SHA256, AES-256-GCM. Two-key exchanges use the SHAKE256 KDF.
var (
	kdf   = hpke.HKDFSHA256()
	aead  = hpke.AES256GCM()
	shake = hpke.SHAKE256()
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
// Clear the phrase when done with it.
func UnwrapRecoveryPhrase(unlockKey hpke.PrivateKey, wrapped []byte, identity string) ([]byte, error) {
	return unwrap(unlockKey, phraseLabel, identity, wrapped)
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

// Key derives the key that seals one object travelling in one direction
// under a single Session Secret.
func Key(sessionSecret []byte, direction Direction, objectID []byte) []byte {
	return derive(sessionSecret, deriveLabel+string(direction), objectID)
}

// keysFor derives the seal keys for one object travelling in one direction:
// one per layer, each from its own half, for a two-key Session Secret.
func keysFor(sessionSecret []byte, direction Direction, objectID []byte) seal.Keys {
	switch len(sessionSecret) {
	case SecureSecretSize:
		return secureKeys(sessionSecret, direction, objectID)
	case 2 * SecretSize:
	default:
		return seal.Keys{V1: Key(sessionSecret, direction, objectID)}
	}
	return seal.Keys{
		AES:     deriveSHA3(sessionSecret[:SecretSize], deriveLabelV2+string(direction)+aesSuffix, objectID),
		XChaCha: deriveSHA3(sessionSecret[SecretSize:], deriveLabelV2+string(direction)+xChaChaSuffix, objectID),
	}
}

func derive(secret []byte, label string, objectID []byte) []byte {
	// HKDF-Expand cannot fail for a 32-byte output from SHA-256.
	key, err := hkdf.Key(sha256.New, secret, nil, string(seal.Context(label, objectID)), seal.KeySize)
	if err != nil {
		panic(err)
	}
	return key
}

func deriveSHA3(secret []byte, label string, objectID []byte) []byte {
	// HKDF-Expand cannot fail for a 32-byte output from SHA3-512.
	key, err := hkdf.Key(sha3.New512, secret, nil, string(seal.Context(label, objectID)), seal.KeySize)
	if err != nil {
		panic(err)
	}
	return key
}

// NewHandoff starts a session with the Gateway, as the browser does:
// publicKeys is what GET /transport-key serves. It returns what to send and
// the Session Secret, kept in memory only.
func NewHandoff(publicKeys []byte, identity string) (wrapped, sessionSecret []byte, err error) {
	switch len(publicKeys) {
	case publicKeySize:
		sessionSecret = make([]byte, SecretSize)
		rand.Read(sessionSecret)
		wrapped, err = Wrap(publicKeys, sessionSecret, identity)
		return wrapped, sessionSecret, err
	case 2 * publicKeySize:
		encs, secret, confirm, err := exchange(publicKeys, sessionLabelV2, identity)
		if err != nil {
			return nil, nil, err
		}
		defer clear(confirm)
		// An export-only exchange can't fail on its own, so the Gateway
		// opens this to know both took place with its keys, for identity.
		check, err := seal.Seal(seal.Keys{AES: confirm[:SecretSize], XChaCha: confirm[SecretSize:]}, transportEpoch, seal.Context(sessionLabelV2+confirmSuffix, []byte(identity)), confirmPlaintext)
		return append(encs, check...), secret, err
	}
	return nil, nil, ErrKeys
}

// confirmPlaintext is what a two-key handoff's confirmation seals, and
// confirmSize its sealed length after the encapsulations.
var confirmPlaintext = []byte("keepsafe handoff")

var confirmSize = int(seal.SealedSize(int64(len(confirmPlaintext))))

// OpenHandoff reverses NewHandoff on the Gateway, with its transport key
// pairs: one, or A then B. With two, a single-key handoff is refused.
func OpenHandoff(privateKeys []hpke.PrivateKey, wrapped []byte, identity string) ([]byte, error) {
	switch len(privateKeys) {
	case 1:
		return Unwrap(privateKeys[0], wrapped, identity)
	case 2:
		if len(wrapped) != 2*encSize+confirmSize {
			return nil, ErrMalformed
		}
		secret, confirm, err := receive(privateKeys, wrapped[:2*encSize], sessionLabelV2, identity)
		if err != nil {
			return nil, err
		}
		defer clear(confirm)
		if opened, err := seal.OpenBytes(seal.Keys{AES: confirm[:SecretSize], XChaCha: confirm[SecretSize:]}, seal.Context(sessionLabelV2+confirmSuffix, []byte(identity)), wrapped[2*encSize:]); err != nil || !bytes.Equal(opened, confirmPlaintext) {
			clear(secret)
			return nil, ErrMalformed
		}
		return secret, nil
	}
	return nil, ErrKeys
}

// WrapRecoveryPhrases seals the Recovery Phrases to the Unlock Keys GET
// /unlock-key serves, as the browser does: under one, as WrapRecoveryPhrase
// does, or under two exchanges and both ciphers.
func WrapRecoveryPhrases(unlockPublicKeys []byte, phrases, identity string) ([]byte, error) {
	switch len(unlockPublicKeys) {
	case publicKeySize:
		return WrapRecoveryPhrase(unlockPublicKeys, phrases, identity)
	case 2 * publicKeySize:
		encs, secret, confirm, err := exchange(unlockPublicKeys, phrasesLabelV2, identity)
		clear(confirm) // the sealed phrases confirm the exchange themselves
		if err != nil {
			return nil, err
		}
		defer clear(secret)
		sealed, err := seal.Seal(seal.Keys{AES: secret[:SecretSize], XChaCha: secret[SecretSize:]}, transportEpoch, seal.Context(phrasesLabelV2, []byte(identity)), []byte(phrases))
		return append(encs, sealed...), err
	}
	return nil, ErrKeys
}

// UnwrapRecoveryPhrases reverses WrapRecoveryPhrases on the Gateway, with
// its Unlock Keys: one, or A then B. Clear the phrases when done.
func UnwrapRecoveryPhrases(unlockKeys []hpke.PrivateKey, wrapped []byte, identity string) ([]byte, error) {
	switch len(unlockKeys) {
	case 1:
		return UnwrapRecoveryPhrase(unlockKeys[0], wrapped, identity)
	case 2:
		if len(wrapped) < 2*encSize {
			return nil, ErrMalformed
		}
		secret, confirm, err := receive(unlockKeys, wrapped[:2*encSize], phrasesLabelV2, identity)
		clear(confirm)
		if err != nil {
			return nil, err
		}
		defer clear(secret)
		return seal.OpenBytes(seal.Keys{AES: secret[:SecretSize], XChaCha: secret[SecretSize:]}, seal.Context(phrasesLabelV2, []byte(identity)), wrapped[2*encSize:])
	}
	return nil, ErrKeys
}

// exporter is either end of an export-only HPKE exchange.
type exporter interface {
	Export(exporterContext string, length int) ([]byte, error)
}

// exchange runs an export-only HPKE exchange with each of two public keys
// and returns both encapsulations, the AES side's export then the XChaCha
// side's, and the same again for a confirmation key.
func exchange(publicKeys []byte, label, identity string) (encs, secret, confirm []byte, err error) {
	encs, ends, err := senders(publicKeys, label, identity)
	if err != nil {
		return nil, nil, nil, err
	}
	secret, confirm, err = exports(ends, label)
	return encs, secret, confirm, err
}

// senders starts an export-only HPKE exchange with each of two public keys.
func senders(publicKeys []byte, label, identity string) (encs []byte, ends []exporter, err error) {
	for i := range 2 {
		pub, err := hpke.MLKEM768X25519().NewPublicKey(publicKeys[i*publicKeySize : (i+1)*publicKeySize])
		if err != nil {
			return nil, nil, err
		}
		enc, sender, err := hpke.NewSender(pub, shake, hpke.ExportOnly(), seal.Context(label, []byte(identity)))
		if err != nil {
			return nil, nil, err
		}
		encs, ends = append(encs, enc...), append(ends, sender)
	}
	return encs, ends, nil
}

// receive is exchange's other end.
func receive(privateKeys []hpke.PrivateKey, encs []byte, label, identity string) (secret, confirm []byte, err error) {
	ends, err := recipients(privateKeys, encs, label, identity)
	if err != nil {
		return nil, nil, err
	}
	return exports(ends, label)
}

// recipients is senders' other end.
func recipients(privateKeys []hpke.PrivateKey, encs []byte, label, identity string) ([]exporter, error) {
	var ends []exporter
	for i := range 2 {
		if privateKeys[i].KEM().ID() != hpke.MLKEM768X25519().ID() {
			return nil, errors.New("transport: not an MLKEM768X25519 key")
		}
		recipient, err := hpke.NewRecipient(encs[i*encSize:(i+1)*encSize], privateKeys[i], shake, hpke.ExportOnly(), seal.Context(label, []byte(identity)))
		if err != nil {
			return nil, err
		}
		ends = append(ends, recipient)
	}
	return ends, nil
}

// exports takes each exchange's half of the secret and of the confirmation
// key: the AES side's from the first, the XChaCha side's from the second.
func exports(ends []exporter, label string) (secret, confirm []byte, err error) {
	for i, suffix := range []string{aesSuffix, xChaChaSuffix} {
		exported, err := ends[i].Export(label+suffix, SecretSize)
		if err != nil {
			return nil, nil, err
		}
		confirming, err := ends[i].Export(label+suffix+confirmSuffix, SecretSize)
		if err != nil {
			return nil, nil, err
		}
		secret, confirm = append(secret, exported...), append(confirm, confirming...)
	}
	return secret, confirm, nil
}

// PublicKeys is what the Gateway serves for its key pairs: their public
// keys, one after the other.
func PublicKeys(privateKeys []hpke.PrivateKey) []byte {
	var public []byte
	for _, key := range privateKeys {
		public = append(public, key.PublicKey().Bytes()...)
	}
	return public
}
