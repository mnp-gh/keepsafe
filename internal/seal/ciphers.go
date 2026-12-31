package seal

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"hash"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	// KeySize is the length of the AES, XChaCha and V1 keys.
	KeySize = 32
	// KeccakKeySize is the length of the Keccak key (#250): 512 bits, so the
	// layer keeps 256-bit security against a quantum computer.
	KeccakKeySize = 64

	// SegmentSize is the most plaintext one segment holds.
	SegmentSize = 64 << 10
	// SegmentOverhead is what suite 1 adds to each segment: one 16-byte
	// authentication tag per layer. Suite 2 adds a 64-byte Keccak tag too;
	// see Overhead.
	SegmentOverhead = 16 + 16
	keccakTagSize   = 64

	sealedSegmentSize = SegmentSize + SegmentOverhead

	// Labels say keepsafe, the name before #185, on purpose: they are stored formats.
	aesKeyLabel     = "keepsafe/v1/layer/aes-256-gcm"
	xChaChaKeyLabel = "keepsafe/v1/layer/xchacha20-poly1305"

	aesKeyLabelV2     = "keepsafe/v2/layer/aes-256-gcm"
	xChaChaKeyLabelV2 = "keepsafe/v2/layer/xchacha20-poly1305"

	keccakStreamLabel = "keepsafe/v2/layer/keccak-stream"
	keccakMACLabel    = "keepsafe/v2/layer/keccak-mac"
)

// Overhead is what suite adds to each segment.
func Overhead(suite uint8) int64 {
	if suite == SuiteKeccak {
		return SegmentOverhead + keccakTagSize
	}
	return SegmentOverhead
}

// Keys are what an object is sealed under. A format 2 object takes AES and
// XChaCha, one per layer, from independent roots (#246), so breaking one
// cipher reveals nothing about the other layer's key. A format 1 object
// takes V1 alone and splits it into both layer keys. Writers write format 2
// when AES or XChaCha is set, and format 1 from V1 otherwise.
//
// Keccak, from a third root (#250), adds suite 2's Keccak layer. Keys with
// Keccak write and open suite 2 only, and keys without it never open suite
// 2, so an object can't be passed off as one with fewer layers.
type Keys struct {
	AES, XChaCha []byte
	Keccak       []byte
	V1           []byte
}

func (keys Keys) format() uint8 {
	if keys.AES != nil || keys.XChaCha != nil || keys.Keccak != nil {
		return FormatV2
	}
	return FormatV1
}

func (keys Keys) suite() uint8 {
	if keys.Keccak != nil {
		return SuiteKeccak
	}
	return SuiteAESGCMXChaCha
}

// Outdated says whether sealed was written in an older format than keys
// write, so it should be sealed again (#266).
func (keys Keys) Outdated(sealed []byte) bool {
	return len(sealed) > 0 && sealed[0] < keys.format()
}

func (keys Keys) clone() Keys {
	return Keys{AES: bytes.Clone(keys.AES), XChaCha: bytes.Clone(keys.XChaCha), Keccak: bytes.Clone(keys.Keccak), V1: bytes.Clone(keys.V1)}
}

// Clear zeroes every key.
func (keys Keys) Clear() {
	clear(keys.AES)
	clear(keys.XChaCha)
	clear(keys.Keccak)
	clear(keys.V1)
}

// segmentCiphers encrypts and decrypts the segments of one object.
type segmentCiphers struct {
	aesGCM  cipher.AEAD  // suite 1: inner layer; suite 2: outer
	xChaCha cipher.AEAD  // suite 1: outer layer; suite 2: middle
	keccak  *keccakLayer // suite 2's inner layer, nil in suite 1
	header  []byte
	context []byte
}

// newSegmentCiphers derives this object's layer keys from the caller's keys
// and the object's salt, and sets up the ciphers.
func newSegmentCiphers(keys Keys, header Header, context []byte) (*segmentCiphers, error) {
	if (keys.Keccak != nil) != (header.Suite == SuiteKeccak) {
		return nil, ErrUnsupported // a suite these keys don't open
	}
	aesRoot, xChaChaRoot, aesLabel, xChaChaLabel := keys.V1, keys.V1, aesKeyLabel, xChaChaKeyLabel
	if header.Format == FormatV2 {
		aesRoot, xChaChaRoot, aesLabel, xChaChaLabel = keys.AES, keys.XChaCha, aesKeyLabelV2, xChaChaKeyLabelV2
	}
	aesKey, err := layerKey(aesRoot, header, aesLabel)
	if err != nil {
		return nil, err
	}
	xChaChaKey, err := layerKey(xChaChaRoot, header, xChaChaLabel)
	if err != nil {
		return nil, err
	}

	aesBlock, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	aesGCM, err := cipher.NewGCM(aesBlock)
	if err != nil {
		return nil, err
	}
	xChaCha, err := chacha20poly1305.NewX(xChaChaKey)
	if err != nil {
		return nil, err
	}

	ciphers := &segmentCiphers{aesGCM: aesGCM, xChaCha: xChaCha, header: header.bytes(), context: context}
	if header.Suite == SuiteKeccak {
		if ciphers.keccak, err = newKeccakLayer(keys.Keccak, header); err != nil {
			return nil, err
		}
	}
	return ciphers, nil
}

// overhead is what this object's suite adds to each segment.
func (ciphers *segmentCiphers) overhead() int64 {
	if ciphers.keccak != nil {
		return Overhead(SuiteKeccak)
	}
	return SegmentOverhead
}

// layerKey derives one layer's key for this object from the caller's key.
func layerKey(key []byte, header Header, label string) ([]byte, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("seal: format %d key must be %d bytes, got %d", header.Format, KeySize, len(key))
	}
	return hkdf.Key(sha256.New, key, header.Salt[:], label, KeySize)
}

// encrypt seals one segment: in suite 1 AES-256-GCM first, then
// XChaCha20-Poly1305 over the result; in suite 2 Keccak, then
// XChaCha20-Poly1305, then AES-256-GCM.
func (ciphers *segmentCiphers) encrypt(plaintext []byte, segmentNumber uint64, isFinal bool) []byte {
	associatedData := ciphers.associatedData(isFinal)

	if ciphers.keccak != nil {
		innerLayer := ciphers.keccak.seal(plaintext, segmentNumber, associatedData)
		middleLayer := ciphers.xChaCha.Seal(nil, nonceFor(ciphers.xChaCha, segmentNumber), innerLayer, associatedData)
		return ciphers.aesGCM.Seal(nil, nonceFor(ciphers.aesGCM, segmentNumber), middleLayer, associatedData)
	}
	innerLayer := ciphers.aesGCM.Seal(nil, nonceFor(ciphers.aesGCM, segmentNumber), plaintext, associatedData)
	return ciphers.xChaCha.Seal(nil, nonceFor(ciphers.xChaCha, segmentNumber), innerLayer, associatedData)
}

// decrypt reverses encrypt, peeling the outer layer and then the inner one.
// Any mismatch (key, Context, position, final flag or content) returns ErrAuth.
func (ciphers *segmentCiphers) decrypt(sealedSegment []byte, segmentNumber uint64, isFinal bool) ([]byte, error) {
	associatedData := ciphers.associatedData(isFinal)

	if ciphers.keccak != nil {
		middleLayer, err := ciphers.aesGCM.Open(nil, nonceFor(ciphers.aesGCM, segmentNumber), sealedSegment, associatedData)
		if err != nil {
			return nil, ErrAuth
		}
		innerLayer, err := ciphers.xChaCha.Open(nil, nonceFor(ciphers.xChaCha, segmentNumber), middleLayer, associatedData)
		if err != nil {
			return nil, ErrAuth
		}
		return ciphers.keccak.open(innerLayer, segmentNumber, associatedData)
	}
	innerLayer, err := ciphers.xChaCha.Open(nil, nonceFor(ciphers.xChaCha, segmentNumber), sealedSegment, associatedData)
	if err != nil {
		return nil, ErrAuth
	}
	plaintext, err := ciphers.aesGCM.Open(nil, nonceFor(ciphers.aesGCM, segmentNumber), innerLayer, associatedData)
	if err != nil {
		return nil, ErrAuth
	}
	return plaintext, nil
}

// associatedData is what each segment is bound to besides its key and
// position: the header, whether it's the last segment, and the Context.
func (ciphers *segmentCiphers) associatedData(isFinal bool) []byte {
	finalFlag := byte(0)
	if isFinal {
		finalFlag = 1
	}

	data := append([]byte{}, ciphers.header...)
	data = append(data, finalFlag)
	return append(data, ciphers.context...)
}

// nonceFor builds a nonce holding the segment number in its last 8 bytes.
// Counter nonces are safe here only because every object has its own keys.
func nonceFor(aead cipher.AEAD, segmentNumber uint64) []byte {
	nonce := make([]byte, aead.NonceSize())
	binary.BigEndian.PutUint64(nonce[len(nonce)-8:], segmentNumber)
	return nonce
}

// keccakLayer is suite 2's inner layer (#250), built from the SHA-3 family
// alone so that it shares nothing with AES or ChaCha: a cSHAKE256 keystream
// XORed with the plaintext, then an HMAC-SHA3-512 tag over the ciphertext
// (encrypt-then-MAC). Its two 512-bit keys come from the caller's Keccak key
// and the object's salt, so the segment number is a safe nonce, as in the
// other layers.
type keccakLayer struct {
	streamKey, macKey []byte
}

func newKeccakLayer(key []byte, header Header) (*keccakLayer, error) {
	if len(key) != KeccakKeySize {
		return nil, fmt.Errorf("seal: Keccak key must be %d bytes, got %d", KeccakKeySize, len(key))
	}
	streamKey, err := hkdf.Key(sha3.New512, key, header.Salt[:], keccakStreamLabel, KeccakKeySize)
	if err != nil {
		return nil, err
	}
	macKey, err := hkdf.Key(sha3.New512, key, header.Salt[:], keccakMACLabel, KeccakKeySize)
	if err != nil {
		return nil, err
	}
	return &keccakLayer{streamKey: streamKey, macKey: macKey}, nil
}

// xorKeystream XORs data in place with the segment's cSHAKE256 keystream,
// customised with the stream label and absorbing the stream key, then the
// segment number (8 bytes, big-endian).
func (layer *keccakLayer) xorKeystream(data []byte, segmentNumber uint64) {
	stream := sha3.NewCSHAKE256(nil, []byte(keccakStreamLabel))
	stream.Write(layer.streamKey)
	stream.Write(binary.BigEndian.AppendUint64(nil, segmentNumber))
	keystream := make([]byte, len(data))
	stream.Read(keystream)
	subtle.XORBytes(data, data, keystream)
}

// tag is HMAC-SHA3-512 over the segment number and the length of the
// associated data (8 bytes each, big-endian), the associated data, then the
// ciphertext.
func (layer *keccakLayer) tag(ciphertext []byte, segmentNumber uint64, associatedData []byte) []byte {
	mac := hmac.New(func() hash.Hash { return sha3.New512() }, layer.macKey)
	mac.Write(binary.BigEndian.AppendUint64(nil, segmentNumber))
	mac.Write(binary.BigEndian.AppendUint64(nil, uint64(len(associatedData))))
	mac.Write(associatedData)
	mac.Write(ciphertext)
	return mac.Sum(nil)
}

func (layer *keccakLayer) seal(plaintext []byte, segmentNumber uint64, associatedData []byte) []byte {
	sealed := append(make([]byte, 0, len(plaintext)+keccakTagSize), plaintext...)
	layer.xorKeystream(sealed, segmentNumber)
	return append(sealed, layer.tag(sealed, segmentNumber, associatedData)...)
}

func (layer *keccakLayer) open(sealed []byte, segmentNumber uint64, associatedData []byte) ([]byte, error) {
	if len(sealed) < keccakTagSize {
		return nil, ErrAuth
	}
	ciphertext, tag := sealed[:len(sealed)-keccakTagSize], sealed[len(sealed)-keccakTagSize:]
	if !hmac.Equal(tag, layer.tag(ciphertext, segmentNumber, associatedData)) {
		return nil, ErrAuth
	}
	layer.xorKeystream(ciphertext, segmentNumber)
	return ciphertext, nil
}

// KeccakWrapSize is what SealKeccak adds to a plaintext: a 16-byte salt and
// the 64-byte tag.
const KeccakWrapSize = saltSize + keccakTagSize

// SealKeccak seals a small plaintext with the Keccak layer alone, under a
// KeccakKeySize key, bound to context: a random salt, then the layer as
// segment 0. It is for what a third root (#250) protects on its own, such
// as its key check, so nothing about it rests on AES or ChaCha.
func SealKeccak(key, context, plaintext []byte) ([]byte, error) {
	var header Header
	rand.Read(header.Salt[:])
	layer, err := newKeccakLayer(key, header)
	if err != nil {
		return nil, err
	}
	return append(header.Salt[:], layer.seal(plaintext, 0, context)...), nil
}

// OpenKeccak reverses SealKeccak.
func OpenKeccak(key, context, sealed []byte) ([]byte, error) {
	if len(sealed) < KeccakWrapSize {
		return nil, ErrMalformed
	}
	var header Header
	copy(header.Salt[:], sealed)
	layer, err := newKeccakLayer(key, header)
	if err != nil {
		return nil, err
	}
	return layer.open(bytes.Clone(sealed[saltSize:]), 0, context)
}
