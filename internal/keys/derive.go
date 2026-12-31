package keys

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hpke"
	"crypto/rand"

	"golang.org/x/crypto/chacha20poly1305"

	"obsignet/internal/seal"
)

// Each purpose's keys on a two-root drive: its label with "/aes" under A for
// the AES-256-GCM layer, and with "/xchacha" under B for the XChaCha20-Poly1305
// layer. V1, today's derivation from A, opens what was sealed before (#246).
const (
	// Labels say keepsafe, the name before #185, on purpose: they are stored formats.
	journalKeyLabelV2     = "keepsafe/v2/journal"
	wrapKeyLabelV2        = "keepsafe/v2/data-key-wrap"
	backendKeyLabelV2     = "keepsafe/v2/backend/"
	stagingLabelV2        = "keepsafe/v2/staging"
	compartmentHeaderV2   = "keepsafe/v2/compartment-header"
	compartmentJournalV2  = "keepsafe/v2/compartment-journal/"
	wrappedDataKeysFormat = 2
	// wrappedSecureFormat adds a Keccak wrap under C for a secure
	// Compartment's Version (#300).
	wrappedSecureFormat = 3
)

// sealKeys derives one purpose's seal keys: both layers on a two-root drive,
// which then writes format 2, and V1 for reading what came before. With C,
// for a secure Compartment, the label with "/keccak" under C adds the Keccak
// layer, so it writes suite 2.
func (roots MasterKeys) sealKeys(v1Label, v2Label string) seal.Keys {
	keys := seal.Keys{V1: roots.A.derive(v1Label)}
	if roots.Two() {
		keys.AES, keys.XChaCha = roots.A.derive(v2Label+"/aes"), roots.B.derive(v2Label+"/xchacha")
	}
	if roots.Three() {
		keys.Keccak = roots.C.derive(v2Label + "/keccak")
	}
	return keys
}

// JournalKeys seal Journal records and Snapshots.
func (roots MasterKeys) JournalKeys() seal.Keys {
	return roots.sealKeys(journalKeyLabel, journalKeyLabelV2)
}

// CompartmentHeaderKeys seal every Compartment's header and note, under A
// and B even for a secure Compartment, so it is found without C, and the
// name of an ordinary one.
func (roots MasterKeys) CompartmentHeaderKeys() seal.Keys {
	return roots.drive().sealKeys(compartmentHeaderLabel, compartmentHeaderV2)
}

// CompartmentNameKeys seal a Compartment's name: as its header for an
// ordinary one, and under C too for a secure one.
func (roots MasterKeys) CompartmentNameKeys() seal.Keys {
	return roots.sealKeys(compartmentHeaderLabel, compartmentHeaderV2)
}

// CompartmentJournalKeys seal one Compartment's Journal.
func (roots MasterKeys) CompartmentJournalKeys(id string) seal.Keys {
	return roots.sealKeys(compartmentJournalLabel+id, compartmentJournalV2+id)
}

// BackendKeys seal a Storage Backend's credentials on the Gateway's disk.
func (roots MasterKeys) BackendKeys(backend string) seal.Keys {
	return roots.sealKeys(backendKeyLabel+backend, backendKeyLabelV2+backend)
}

// StagingKeys seal the Staging Manifest.
func (roots MasterKeys) StagingKeys() seal.Keys { return roots.sealKeys(stagingLabel, stagingLabelV2) }

// DedupKey, the Store names and the transport key pair stay derived from A,
// so hashes, channels and pinned fingerprints don't change (#246, #247).
func (roots MasterKeys) DedupKey() []byte         { return roots.A.DedupKey() }
func (roots MasterKeys) ContentStoreName() string { return roots.A.ContentStoreName() }
func (roots MasterKeys) JournalStoreName() string { return roots.A.JournalStoreName() }
func (roots MasterKeys) TransportSeed() []byte    { return roots.A.TransportSeed() }
func (roots MasterKeys) TransportKey() (hpke.PrivateKey, error) {
	return roots.A.TransportKey()
}

// NewDataKeys generates the keys for a new Version's Chunks: one per layer on
// a two-root drive, or one split by seal (V1) on a drive not yet migrated.
// They must never seal content for more than one Version.
func NewDataKeys(roots MasterKeys) seal.Keys {
	switch {
	case !roots.Two():
		return seal.Keys{V1: random32()}
	case roots.Three():
		keccak := make([]byte, seal.KeccakKeySize)
		rand.Read(keccak)
		return seal.Keys{AES: random32(), XChaCha: random32(), Keccak: keccak}
	}
	return seal.Keys{AES: random32(), XChaCha: random32()}
}

func random32() []byte {
	key := make([]byte, 32)
	rand.Read(key)
	return key
}

// WrapDataKeys seals a Version's Data Keys for its Journal record, bound to
// versionID. Two-root keys wrap as [2][AES-GCM wrap under A][XChaCha wrap
// under B], each wrap a nonce then the sealed key: single-cipher, so neither
// links the roots. A V1 key wraps as a format 1 seal object. A secure
// Compartment's keys wrap as [3], the same two wraps, then the Keccak Data
// Key sealed with the Keccak layer alone under C (seal.SealKeccak).
func WrapDataKeys(roots MasterKeys, versionID []byte, dataKeys seal.Keys) ([]byte, error) {
	if dataKeys.V1 != nil {
		return seal.Seal(seal.Keys{V1: roots.A.derive(wrapKeyLabel)}, Epoch, seal.Context(purposeDataKey, versionID), dataKeys.V1)
	}
	if (dataKeys.Keccak != nil) != roots.Three() {
		return nil, seal.ErrUnsupported
	}
	aesWrap, xChaChaWrap := wrapCiphers(roots)
	context := seal.Context(purposeDataKey, versionID)
	wrapped := []byte{wrappedDataKeysFormat}
	if roots.Three() {
		wrapped[0] = wrappedSecureFormat
	}
	wrapped = sealWrap(aesWrap, wrapped, dataKeys.AES, context)
	wrapped = sealWrap(xChaChaWrap, wrapped, dataKeys.XChaCha, context)
	if !roots.Three() {
		return wrapped, nil
	}
	keccakWrap, err := seal.SealKeccak(roots.C.derive(wrapKeyLabelV2+"/keccak"), context, dataKeys.Keccak)
	return append(wrapped, keccakWrap...), err
}

// UnwrapDataKeys reverses WrapDataKeys. Clear the keys when done.
func UnwrapDataKeys(roots MasterKeys, versionID, wrapped []byte) (seal.Keys, error) {
	context := seal.Context(purposeDataKey, versionID)
	if len(wrapped) == 0 || wrapped[0] != wrappedDataKeysFormat && wrapped[0] != wrappedSecureFormat {
		v1, err := seal.OpenBytes(seal.Keys{V1: roots.A.derive(wrapKeyLabel)}, context, wrapped)
		if err == nil && len(v1) != 32 {
			err = seal.ErrMalformed
		}
		return seal.Keys{V1: v1}, err
	}
	secure := wrapped[0] == wrappedSecureFormat
	if !roots.Two() || secure != roots.Three() {
		return seal.Keys{}, seal.ErrUnsupported // a secure Version opens only with C, and only it does
	}
	aesWrap, xChaChaWrap := wrapCiphers(roots)
	aesSize := aesWrap.NonceSize() + 32 + aesWrap.Overhead()
	twoWraps := 1 + aesSize + xChaChaWrap.NonceSize() + 32 + xChaChaWrap.Overhead()
	keccakSize := 0
	if secure {
		keccakSize = seal.KeccakWrapSize + seal.KeccakKeySize
	}
	if len(wrapped) != twoWraps+keccakSize {
		return seal.Keys{}, seal.ErrMalformed
	}
	aesKey, err := openSized(aesWrap, wrapped[1:1+aesSize], context)
	if err != nil {
		return seal.Keys{}, err
	}
	xChaChaKey, err := openSized(xChaChaWrap, wrapped[1+aesSize:twoWraps], context)
	if err != nil {
		clear(aesKey)
		return seal.Keys{}, err
	}
	keys := seal.Keys{AES: aesKey, XChaCha: xChaChaKey}
	if secure {
		if keys.Keccak, err = seal.OpenKeccak(roots.C.derive(wrapKeyLabelV2+"/keccak"), context, wrapped[twoWraps:]); err != nil {
			keys.Clear()
			return seal.Keys{}, err
		}
	}
	return keys, nil
}

func wrapCiphers(roots MasterKeys) (cipher.AEAD, cipher.AEAD) {
	block, err := aes.NewCipher(roots.A.derive(wrapKeyLabelV2 + "/aes"))
	if err != nil {
		panic(err) // a 32-byte key always makes a cipher
	}
	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	xChaCha, err := chacha20poly1305.NewX(roots.B.derive(wrapKeyLabelV2 + "/xchacha"))
	if err != nil {
		panic(err)
	}
	return aesGCM, xChaCha
}

// sealWrap appends a random nonce and key sealed under aead to out.
func sealWrap(aead cipher.AEAD, out, key, context []byte) []byte {
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	return aead.Seal(append(out, nonce...), nonce, key, context)
}

func openSized(aead cipher.AEAD, sealed, context []byte) ([]byte, error) {
	key, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], context)
	if err != nil {
		return nil, seal.ErrAuth
	}
	return key, nil
}
