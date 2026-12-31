package transport

import (
	"crypto/hpke"
	"errors"

	"obsignet/internal/seal"
)

// Phrase C (#250) travels sealed with seal suite 2, inside the session's own
// sealing. Its keys come from two fresh export-only HPKE exchanges, one with
// each transport key pair, using the SHAKE256 KDF: AES from A's, XChaCha from
// B's, and the 512-bit Keccak key half from each. So a recording of the
// handoff stays sealed after a break of AES and ChaCha, and of SHA-256, as
// long as the key exchange holds.
// Labels say keepsafe, the name before #185, on purpose: they are stored formats.
const phraseCLabel = "keepsafe/v2/phrase-c"

// NewPhraseCHandoff starts a phrase C handoff in the browser, with the two
// public keys GET /transport-key serves. It returns the encapsulations to
// send and the keys to seal or open phrase C with; clear them when done.
func NewPhraseCHandoff(publicKeys []byte, identity string) (encs []byte, keys seal.Keys, err error) {
	if len(publicKeys) != 2*publicKeySize {
		return nil, seal.Keys{}, ErrKeys
	}
	var ends []exporter
	for i := range 2 {
		pub, err := hpke.MLKEM768X25519().NewPublicKey(publicKeys[i*publicKeySize : (i+1)*publicKeySize])
		if err != nil {
			return nil, seal.Keys{}, err
		}
		enc, sender, err := hpke.NewSender(pub, shake, hpke.ExportOnly(), seal.Context(phraseCLabel, []byte(identity)))
		if err != nil {
			return nil, seal.Keys{}, err
		}
		encs, ends = append(encs, enc...), append(ends, sender)
	}
	return encs, phraseCKeys(ends), nil
}

// ReceivePhraseCHandoff is NewPhraseCHandoff's other end, on the Gateway
// with transport key pairs A and B.
func ReceivePhraseCHandoff(privateKeys []hpke.PrivateKey, encs []byte, identity string) (seal.Keys, error) {
	if len(privateKeys) != 2 {
		return seal.Keys{}, ErrKeys
	}
	if len(encs) != 2*encSize {
		return seal.Keys{}, ErrMalformed
	}
	var ends []exporter
	for i := range 2 {
		if privateKeys[i].KEM().ID() != hpke.MLKEM768X25519().ID() {
			return seal.Keys{}, errors.New("transport: not an MLKEM768X25519 key")
		}
		recipient, err := hpke.NewRecipient(encs[i*encSize:(i+1)*encSize], privateKeys[i], shake, hpke.ExportOnly(), seal.Context(phraseCLabel, []byte(identity)))
		if err != nil {
			return seal.Keys{}, err
		}
		ends = append(ends, recipient)
	}
	return phraseCKeys(ends), nil
}

// phraseCKeys takes AES from A's exchange, XChaCha from B's, and half of
// the Keccak key from each.
func phraseCKeys(ends []exporter) seal.Keys {
	export := func(end exporter, suffix string) []byte {
		exported, err := end.Export(phraseCLabel+suffix, SecretSize)
		if err != nil {
			panic(err) // exporting 32 bytes can't fail
		}
		return exported
	}
	return seal.Keys{
		AES:     export(ends[0], aesSuffix),
		XChaCha: export(ends[1], xChaChaSuffix),
		Keccak:  append(export(ends[0], keccakSuffix), export(ends[1], keccakSuffix)...),
	}
}

const keccakSuffix = "/keccak"

// SealPhraseC seals phrase C under a handoff's keys, travelling in
// direction: Upload when the Owner types it, Download when the Gateway
// shows a new one.
func SealPhraseC(keys seal.Keys, identity string, direction Direction, phrase []byte) ([]byte, error) {
	return seal.Seal(keys, transportEpoch, phraseCContext(identity, direction), phrase)
}

// OpenPhraseC reverses SealPhraseC. Clear the phrase when done with it.
func OpenPhraseC(keys seal.Keys, identity string, direction Direction, sealed []byte) ([]byte, error) {
	return seal.OpenBytes(keys, phraseCContext(identity, direction), sealed)
}

func phraseCContext(identity string, direction Direction) []byte {
	return seal.Context(phraseCLabel, []byte(direction), []byte(identity))
}

// WrapPhraseC is the browser's side of typing phrase C: a new handoff's
// encapsulations, then the phrase sealed under it.
func WrapPhraseC(publicKeys, phrase []byte, identity string) ([]byte, error) {
	encs, keys, err := NewPhraseCHandoff(publicKeys, identity)
	if err != nil {
		return nil, err
	}
	defer keys.Clear()
	sealed, err := SealPhraseC(keys, identity, Upload, phrase)
	return append(encs, sealed...), err
}

// UnwrapPhraseC reverses WrapPhraseC on the Gateway.
func UnwrapPhraseC(privateKeys []hpke.PrivateKey, wrapped []byte, identity string) ([]byte, error) {
	if len(wrapped) < 2*encSize {
		return nil, ErrMalformed
	}
	keys, err := ReceivePhraseCHandoff(privateKeys, wrapped[:2*encSize], identity)
	if err != nil {
		return nil, err
	}
	defer keys.Clear()
	return OpenPhraseC(keys, identity, Upload, wrapped[2*encSize:])
}
