// Package protect is the File Password layer (ADR-0006, #21): the browser
// seals a file under a key derived from the Owner's File Password before it
// is uploaded, so the Gateway stores what it cannot read. It runs in the
// browser's WebAssembly; the Gateway never calls it.
//
// A protected file is laid out like this (format 3, #256):
//
//	"KSFP" │ 3 │ Argon2id memory KiB (4) │ passes (1) │ lanes (1) │ scrypt log2 N (1) │ r (1) │ p (1) │ salt (16)
//	a seal format 2 object (its header, then segments) under two keys split
//	from scrypt(Argon2id(password, salt), salt) by HKDF, one per layer
//
// In a secure Compartment (#250) the seal header says suite 2, and HKDF-
// SHA3-512 also takes a 512-bit Keccak key from the same password key.
//
// The File Password stays one root (#246): splitting the password itself
// would let each part be guessed alone. Format 2 files, still opened, are
// the same but sealed in seal format 1 under the key itself. Format 1 files
// have only Argon2id: memory KiB (4), passes (4) and lanes (1) before the
// same salt, so every prefix is 30 bytes.
//
// The browser seals and opens it a segment run at a time (seal.Segments), so
// uploads resume from any part and media reads any range.
package protect

import (
	"bytes"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/binary"
	"errors"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/scrypt"

	"obsignet/internal/seal"
)

const (
	// MinPassword is the shortest File Password, in characters.
	MinPassword = 8

	format     = 3
	saltSize   = 16
	prefixSize = 4 + 1 + 4 + 1 + 1 + 3 + saltSize

	// HeaderSize is the File Password header and the seal header after it.
	HeaderSize = prefixSize + seal.HeaderSize

	// The cost: Argon2id with 19 MiB and 2 passes, then scrypt with N=2^14,
	// r=8 (16 MiB). Together about 2 s on an iPhone 16 (#175).
	memoryKiB  = 19 * 1024
	passes     = 2
	lanes      = 1
	scryptLogN = 14
	scryptR    = 8
	scryptP    = 1

	// Headers asking for more than this are refused, so a forged one can't
	// make the browser run out of memory.
	maxMemoryKiB    = 256 * 1024
	maxPasses       = 16
	maxScryptMemory = 256 << 20 // 128·N·r bytes
	maxScryptP      = 16
)

var (
	magic = []byte("KSFP")

	// Labels say keepsafe, the name before #185, on purpose: they are stored formats.
	aesLabel     = "keepsafe/v2/file-password/aes"
	xChaChaLabel = "keepsafe/v2/file-password/xchacha"
	keccakLabel  = "keepsafe/v2/file-password/keccak"
	context      = seal.Context("file-password")

	ErrShortPassword = errors.New("protect: a File Password needs at least 8 characters")
	ErrNotProtected  = errors.New("protect: not a password-protected file")
)

// NewHeader returns a fresh header: today's cost, a random salt and a new
// seal header in suite: seal.SuiteKeccak for a file in a secure
// Compartment, else seal.SuiteAESGCMXChaCha.
func NewHeader(suite uint8) []byte {
	header := append([]byte(nil), magic...)
	header = append(header, format)
	header = binary.BigEndian.AppendUint32(header, memoryKiB)
	header = append(header, passes, lanes, scryptLogN, scryptR, scryptP)
	salt := make([]byte, saltSize)
	rand.Read(salt)
	header = append(header, salt...)
	return append(header, seal.NewHeader(seal.FormatV2, suite, 0)...)
}

// Key derives the key a protected file is sealed under from the File
// Password and the cost and salt in its header.
func Key(password string, header []byte) ([]byte, error) {
	if utf8.RuneCountInString(password) < MinPassword {
		return nil, ErrShortPassword
	}
	if len(header) < HeaderSize || !bytes.Equal(header[:4], magic) {
		return nil, ErrNotProtected
	}
	salt := header[14:prefixSize]
	memory := binary.BigEndian.Uint32(header[5:9])
	switch header[4] {
	case 1:
		time, threads := binary.BigEndian.Uint32(header[9:13]), header[13]
		if !argon2OK(memory, time, threads) {
			return nil, ErrNotProtected
		}
		return argon2.IDKey([]byte(password), salt, time, memory, threads, seal.KeySize), nil
	case 2, 3:
		time, threads, logN, r, p := uint32(header[9]), header[10], header[11], int(header[12]), int(header[13])
		// logN ≤ 21 first, so 1<<logN can't overflow; 128·2^21 is already the limit.
		if !argon2OK(memory, time, threads) || logN == 0 || logN > 21 || r == 0 || 128<<logN*r > maxScryptMemory || p == 0 || p > maxScryptP {
			return nil, ErrNotProtected
		}
		inner := argon2.IDKey([]byte(password), salt, time, memory, threads, seal.KeySize)
		return scrypt.Key(inner, salt, 1<<logN, r, p, seal.KeySize)
	}
	return nil, ErrNotProtected
}

func argon2OK(memory, time uint32, threads uint8) bool {
	return memory != 0 && memory <= maxMemoryKiB && time != 0 && time <= maxPasses && threads != 0
}

// Segments seals or opens the file's segments under key.
func Segments(key, header []byte) (*seal.Segments, error) {
	if len(header) < HeaderSize {
		return nil, ErrNotProtected
	}
	keys := seal.Keys{V1: key}
	if header[4] == 3 {
		aesKey, err := hkdf.Key(sha256.New, key, nil, aesLabel, seal.KeySize)
		if err != nil {
			return nil, err
		}
		xChaChaKey, err := hkdf.Key(sha256.New, key, nil, xChaChaLabel, seal.KeySize)
		if err != nil {
			return nil, err
		}
		keys = seal.Keys{AES: aesKey, XChaCha: xChaChaKey}
		if header[prefixSize+1] == seal.SuiteKeccak {
			if keys.Keccak, err = hkdf.Key(sha3.New512, key, nil, keccakLabel, seal.KeccakKeySize); err != nil {
				return nil, err
			}
		}
	}
	return seal.NewSegments(keys, header[prefixSize:HeaderSize], context)
}

// Size is how long a protected file of plaintext bytes is, in suite.
func Size(suite uint8, plaintext int64) int64 {
	return prefixSize + seal.SealedSizeIn(suite, plaintext)
}
