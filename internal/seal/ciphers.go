package seal

import (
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
)

// segmentCiphers encrypts and decrypts the segments of one object.
type segmentCiphers struct {
	aesGCM  cipher.AEAD // inner layer
	xChaCha cipher.AEAD // outer layer
	header  []byte
	context []byte
}

// newSegmentCiphers derives this object's two layer keys from the caller's
// key and the object's salt, and sets up both ciphers.
func newSegmentCiphers(key []byte, header Header, context []byte) (*segmentCiphers, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("seal: key must be %d bytes, got %d", KeySize, len(key))
	}

	aesKey, err := hkdf.Key(sha256.New, key, header.Salt[:], aesKeyLabel, KeySize)
	if err != nil {
		return nil, err
	}
	xChaChaKey, err := hkdf.Key(sha256.New, key, header.Salt[:], xChaChaKeyLabel, KeySize)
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
