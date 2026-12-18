package seal

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	// KeySize is the length of every key this package accepts.
	KeySize = 32

	// SegmentSize is the most plaintext one segment holds.
	SegmentSize = 64 << 10
	// SegmentOverhead is what encryption adds to each segment: one 16-byte
	// authentication tag per layer.
	SegmentOverhead = 16 + 16

	sealedSegmentSize = SegmentSize + SegmentOverhead

	aesKeyLabel     = "keepsafe/v1/layer/aes-256-gcm"
	xChaChaKeyLabel = "keepsafe/v1/layer/xchacha20-poly1305"

	aesKeyLabelV2     = "keepsafe/v2/layer/aes-256-gcm"
	xChaChaKeyLabelV2 = "keepsafe/v2/layer/xchacha20-poly1305"
)

// Keys are what an object is sealed under. A format 2 object takes AES and
// XChaCha, one per layer, from independent roots (#246), so breaking one
// cipher reveals nothing about the other layer's key. A format 1 object
// takes V1 alone and splits it into both layer keys. Writers write format 2
// when AES or XChaCha is set, and format 1 from V1 otherwise.
type Keys struct {
	AES, XChaCha []byte
	V1           []byte
}

func (keys Keys) format() uint8 {
	if keys.AES != nil || keys.XChaCha != nil {
		return FormatV2
	}
	return FormatV1
}

// Outdated says whether sealed was written in an older format than keys
// write, so it should be sealed again (#266).
func (keys Keys) Outdated(sealed []byte) bool {
	return len(sealed) > 0 && sealed[0] < keys.format()
}

func (keys Keys) clone() Keys {
	return Keys{AES: bytes.Clone(keys.AES), XChaCha: bytes.Clone(keys.XChaCha), V1: bytes.Clone(keys.V1)}
}

// Clear zeroes every key.
func (keys Keys) Clear() {
	clear(keys.AES)
	clear(keys.XChaCha)
	clear(keys.V1)
}

// segmentCiphers encrypts and decrypts the segments of one object.
type segmentCiphers struct {
	aesGCM  cipher.AEAD // inner layer
	xChaCha cipher.AEAD // outer layer
	header  []byte
	context []byte
}

// newSegmentCiphers derives this object's two layer keys from the caller's
// keys and the object's salt, and sets up both ciphers.
func newSegmentCiphers(keys Keys, header Header, context []byte) (*segmentCiphers, error) {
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

	return &segmentCiphers{aesGCM: aesGCM, xChaCha: xChaCha, header: header.bytes(), context: context}, nil
}

// layerKey derives one layer's key for this object from the caller's key.
func layerKey(key []byte, header Header, label string) ([]byte, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("seal: format %d key must be %d bytes, got %d", header.Format, KeySize, len(key))
	}
	return hkdf.Key(sha256.New, key, header.Salt[:], label, KeySize)
}

// encrypt seals one segment: AES-256-GCM first, then XChaCha20-Poly1305 over the result.
func (ciphers *segmentCiphers) encrypt(plaintext []byte, segmentNumber uint64, isFinal bool) []byte {
	associatedData := ciphers.associatedData(isFinal)

	innerLayer := ciphers.aesGCM.Seal(nil, nonceFor(ciphers.aesGCM, segmentNumber), plaintext, associatedData)
	return ciphers.xChaCha.Seal(nil, nonceFor(ciphers.xChaCha, segmentNumber), innerLayer, associatedData)
}

// decrypt reverses encrypt, peeling the outer layer and then the inner one.
// Any mismatch (key, Context, position, final flag or content) returns ErrAuth.
func (ciphers *segmentCiphers) decrypt(sealedSegment []byte, segmentNumber uint64, isFinal bool) ([]byte, error) {
	associatedData := ciphers.associatedData(isFinal)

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
