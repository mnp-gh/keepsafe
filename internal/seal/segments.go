package seal

import (
	"crypto/rand"
	"fmt"
)

// Segments seals or opens chosen segments of one object, for a caller that
// produces or reads it out of order: the browser seals a large file a part at
// a time and resumes from any part, and reads any range of it back. The
// bytes are exactly what a Writer would have written.
type Segments struct {
	ciphers *segmentCiphers
}

// NewHeader returns a fresh header in format and suite for an object
// Segments will seal.
func NewHeader(format, suite uint8, epoch uint32) []byte {
	var salt [saltSize]byte
	rand.Read(salt[:])
	return newHeader(format, suite, epoch, salt).bytes()
}

// NewSegments prepares to seal or open the segments of the object that
// header starts.
func NewSegments(keys Keys, header, context []byte) (*Segments, error) {
	parsed, err := parseHeader(header)
	if err != nil {
		return nil, err
	}
	ciphers, err := newSegmentCiphers(keys, parsed, context)
	if err != nil {
		return nil, err
	}
	return &Segments{ciphers}, nil
}

// Seal seals plaintext as the segments from number first on, SegmentSize
// bytes each. Only the last segment may be short, and only if final says it
// ends the object.
func (segments *Segments) Seal(first uint64, plaintext []byte, final bool) ([]byte, error) {
	if !final && (len(plaintext) == 0 || len(plaintext)%SegmentSize != 0) {
		return nil, fmt.Errorf("seal: %d bytes are not whole segments", len(plaintext))
	}
	var sealed []byte
	for number := first; ; number++ {
		take := min(SegmentSize, len(plaintext))
		last := final && take == len(plaintext)
		sealed = append(sealed, segments.ciphers.encrypt(plaintext[:take], number, last)...)
		plaintext = plaintext[take:]
		if len(plaintext) == 0 {
			return sealed, nil
		}
	}
}

// Open opens sealed segments that start at number first. final says the
// last of them ends the object.
func (segments *Segments) Open(first uint64, sealed []byte, final bool) ([]byte, error) {
	var plaintext []byte
	for number := first; len(sealed) > 0; number++ {
		take := min(int(SegmentSize+segments.ciphers.overhead()), len(sealed))
		opened, err := segments.ciphers.decrypt(sealed[:take], number, final && take == len(sealed))
		if err != nil {
			return nil, err
		}
		plaintext = append(plaintext, opened...)
		sealed = sealed[take:]
	}
	return plaintext, nil
}
