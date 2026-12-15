// Package protect is the File Password layer (ADR-0006, #21): the browser
// seals a file under a key derived from the Owner's File Password before it
// is uploaded, so the Gateway stores what it cannot read. It runs in the
// browser's WebAssembly; the Gateway never calls it.
//
// A protected file is laid out like this:
//
//	"KSFP" │ format (1) │ Argon2id memory KiB (4) │ passes (4) │ lanes (1) │ salt (16)
//	a seal object (its header, then segments) under the Argon2id key
//
// The browser seals and opens it a segment run at a time (seal.Segments), so
// uploads resume from any part and media reads any range.
package protect

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"keepsafe/internal/seal"
)

const (
	// MinPassword is the shortest File Password, in characters.
	MinPassword = 10

	format     = 1
	saltSize   = 16
	prefixSize = 4 + 1 + 4 + 4 + 1 + saltSize

	// HeaderSize is the File Password header and the seal header after it.
	HeaderSize = prefixSize + seal.HeaderSize

	// The Argon2id cost: 19 MiB and 2 passes fit a phone browser's memory
	// and take well under a second there.
	memoryKiB = 19 * 1024
	passes    = 2
	lanes     = 1

	// Headers asking for more than this are refused, so a forged one can't
	// make the browser run out of memory.
	maxMemoryKiB = 256 * 1024
	maxPasses    = 16
)

var (
	magic   = []byte("KSFP")
	context = seal.Context("file-password")

	ErrShortPassword = errors.New("protect: a File Password needs at least 10 characters")
	ErrNotProtected  = errors.New("protect: not a password-protected file")
)

// NewHeader returns a fresh header: today's Argon2id cost, a random salt
// and a new seal header.
func NewHeader() []byte {
	header := append([]byte(nil), magic...)
	header = append(header, format)
	header = binary.BigEndian.AppendUint32(header, memoryKiB)
	header = binary.BigEndian.AppendUint32(header, passes)
	header = append(header, lanes)
	salt := make([]byte, saltSize)
	rand.Read(salt)
	header = append(header, salt...)
	return append(header, seal.NewHeader(0)...)
}

// Key derives the key a protected file is sealed under from the File
// Password and the cost and salt in its header.
func Key(password string, header []byte) ([]byte, error) {
	if utf8.RuneCountInString(password) < MinPassword {
		return nil, ErrShortPassword
	}
	if len(header) < HeaderSize || !bytes.Equal(header[:4], magic) || header[4] != format {
		return nil, ErrNotProtected
	}
	memory, time, threads := binary.BigEndian.Uint32(header[5:9]), binary.BigEndian.Uint32(header[9:13]), header[13]
	if memory == 0 || memory > maxMemoryKiB || time == 0 || time > maxPasses || threads == 0 {
		return nil, ErrNotProtected
	}
	return argon2.IDKey([]byte(password), header[14:prefixSize], time, memory, threads, seal.KeySize), nil
}

// Segments seals or opens the file's segments under key.
func Segments(key, header []byte) (*seal.Segments, error) {
	if len(header) < HeaderSize {
		return nil, ErrNotProtected
	}
	return seal.NewSegments(key, header[prefixSize:HeaderSize], context)
}

// Size is how long a protected file of plaintext bytes is.
func Size(plaintext int64) int64 { return prefixSize + seal.SealedSize(plaintext) }
