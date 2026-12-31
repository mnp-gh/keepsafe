package transport

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/sha3"

	"obsignet/internal/seal"
)

// A secure transport secret (#310) seals what a session sends or receives
// about a secure Compartment, in seal suite 2. It comes from its own two
// export-only HPKE exchanges with transport key pairs A and B, under the
// SHAKE256 KDF, run while the secure Compartments are open: AES from A's
// exchange, XChaCha from B's, and half of the Keccak key from each. Nothing
// of it comes from the Session Secret, so a recording of secure traffic
// stays sealed after a break of AES and ChaCha, as long as the key exchange
// holds.
const (
	// Labels say keepsafe, the name before #185, on purpose: they are stored formats.
	secureLabel = "keepsafe/v3/secure-transport"
	// SecureSecretSize is a secure transport secret's length: AES, XChaCha,
	// then the two Keccak halves.
	SecureSecretSize = 4 * SecretSize
)

// NewSecureHandoff starts a secure transport secret in the browser, with the
// two public keys GET /transport-key serves. It returns what to send and the
// secret, kept in memory only and used where a Session Secret would be.
func NewSecureHandoff(publicKeys []byte, identity string) (sent, secret []byte, err error) {
	if len(publicKeys) != 2*publicKeySize {
		return nil, nil, ErrKeys
	}
	encs, ends, err := senders(publicKeys, secureLabel, identity)
	if err != nil {
		return nil, nil, err
	}
	secret, confirm := secureExports(ends)
	defer clear(confirm)
	check, err := seal.Seal(seal.Keys{AES: confirm[:SecretSize], XChaCha: confirm[SecretSize:]}, transportEpoch, seal.Context(secureLabel+confirmSuffix, []byte(identity)), confirmPlaintext)
	return append(encs, check...), secret, err
}

// OpenSecureHandoff reverses NewSecureHandoff on the Gateway, with transport
// key pairs A and B. Clear the secret when done with it.
func OpenSecureHandoff(privateKeys []hpke.PrivateKey, sent []byte, identity string) ([]byte, error) {
	if len(privateKeys) != 2 {
		return nil, ErrKeys
	}
	if len(sent) != 2*encSize+confirmSize {
		return nil, ErrMalformed
	}
	ends, err := recipients(privateKeys, sent[:2*encSize], secureLabel, identity)
	if err != nil {
		return nil, err
	}
	secret, confirm := secureExports(ends)
	defer clear(confirm)
	if opened, err := seal.OpenBytes(seal.Keys{AES: confirm[:SecretSize], XChaCha: confirm[SecretSize:]}, seal.Context(secureLabel+confirmSuffix, []byte(identity)), sent[2*encSize:]); err != nil || !bytes.Equal(opened, confirmPlaintext) {
		clear(secret)
		return nil, ErrMalformed
	}
	return secret, nil
}

// secureExports takes the secret (AES from A's exchange, XChaCha from B's,
// a Keccak half from each) and a confirmation key from each.
func secureExports(ends []exporter) (secret, confirm []byte) {
	export := func(end exporter, suffix string) []byte {
		exported, err := end.Export(secureLabel+suffix, SecretSize)
		if err != nil {
			panic(err) // exporting 32 bytes can't fail
		}
		return exported
	}
	secret = append(export(ends[0], aesSuffix), export(ends[1], xChaChaSuffix)...)
	secret = append(secret, export(ends[0], keccakSuffix)...)
	secret = append(secret, export(ends[1], keccakSuffix)...)
	confirm = append(export(ends[0], aesSuffix+confirmSuffix), export(ends[1], xChaChaSuffix+confirmSuffix)...)
	return secret, confirm
}

// secureKeys derives suite 2 keys for one object from a secure transport
// secret, each layer from its own part, with HKDF-SHA3-512.
func secureKeys(secret []byte, direction Direction, objectID []byte) seal.Keys {
	label := secureLabel + "/" + string(direction)
	derive := func(part []byte, suffix string, size int) []byte {
		key, err := hkdf.Key(sha3.New512, part, nil, string(seal.Context(label+suffix, objectID)), size)
		if err != nil {
			panic(err) // HKDF-Expand can't fail for these sizes
		}
		return key
	}
	return seal.Keys{
		AES:     derive(secret[:SecretSize], aesSuffix, seal.KeySize),
		XChaCha: derive(secret[SecretSize:2*SecretSize], xChaChaSuffix, seal.KeySize),
		Keccak:  derive(secret[2*SecretSize:], keccakSuffix, seal.KeccakKeySize),
	}
}
