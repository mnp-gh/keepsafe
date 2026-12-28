package seal

import (
	"encoding/binary"
	"errors"
)

const (
	// FormatV1 objects split one caller key into both layer keys. They are
	// still read, and written only for callers not yet on two roots.
	FormatV1 = 1
	// FormatV2 objects take one caller key per layer (#246).
	FormatV2 = 2
	// SuiteAESGCMXChaCha means AES-256-GCM inside XChaCha20-Poly1305.
	SuiteAESGCMXChaCha = 1
	// SuiteKeccak means a Keccak layer inside XChaCha20-Poly1305 inside
	// AES-256-GCM, for secure Compartments (#250). Format 2 only.
	SuiteKeccak = 2

	// HeaderSize is the length of the readable header at the start of every object.
	HeaderSize = 1 + 1 + 4 + saltSize

	saltSize = 16
)

var (
	// ErrAuth means an object failed authentication: the wrong key or Context
	// was used, or its bytes were changed, reordered or truncated.
	ErrAuth = errors.New("seal: authentication failed")
	// ErrMalformed means the bytes are not shaped like a sealed object at all.
	ErrMalformed = errors.New("seal: malformed object")
	// ErrUnsupported means the header names a format or cipher suite this
	// build doesn't know, for example data written by a newer version.
	ErrUnsupported = errors.New("seal: unsupported format or cipher suite")
)

// Header is the readable prefix of every sealed object.
type Header struct {
	Format uint8
	Suite  uint8
	// Epoch says which Master Key generation sealed the object, so that a
	// future Rekey can tell old objects from new ones.
	Epoch uint32
	// Salt is random per object and makes its layer keys unique.
	Salt [saltSize]byte
}

func newHeader(format, suite uint8, epoch uint32, salt [saltSize]byte) Header {
	return Header{Format: format, Suite: suite, Epoch: epoch, Salt: salt}
}

func (header Header) bytes() []byte {
	out := []byte{header.Format, header.Suite}
	out = binary.BigEndian.AppendUint32(out, header.Epoch)
	return append(out, header.Salt[:]...)
}

// parseHeader reads and checks the header at the start of a sealed object.
func parseHeader(data []byte) (Header, error) {
	if len(data) < HeaderSize {
		return Header{}, ErrMalformed
	}
	header := Header{
		Format: data[0],
		Suite:  data[1],
		Epoch:  binary.BigEndian.Uint32(data[2:6]),
	}
	copy(header.Salt[:], data[6:HeaderSize])

	switch {
	case header.Format == FormatV1 && header.Suite == SuiteAESGCMXChaCha:
	case header.Format == FormatV2 && (header.Suite == SuiteAESGCMXChaCha || header.Suite == SuiteKeccak):
	default:
		return Header{}, ErrUnsupported
	}
	return header, nil
}

// Context describes what an object is, for example
// Context("chunk", versionID, chunkNumber). An object only opens with the
// exact Context it was sealed with, which stops one object being passed off
// as another. Each part is length-prefixed so that ("ab", "c") and ("a", "bc")
// can never collide.
func Context(purpose string, identifiers ...[]byte) []byte {
	parts := append([][]byte{[]byte(purpose)}, identifiers...)

	var context []byte
	for _, part := range parts {
		context = binary.BigEndian.AppendUint32(context, uint32(len(part)))
		context = append(context, part...)
	}
	return context
}
