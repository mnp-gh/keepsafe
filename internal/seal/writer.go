package seal

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
)

// Writer seals a stream of plaintext. Call Close to write the final segment;
// an object without its final segment never opens.
type Writer struct {
	destination   io.Writer
	ciphers       *segmentCiphers
	pending       []byte // plaintext not yet sealed, at most SegmentSize bytes
	segmentNumber uint64
	closed        bool
}

// NewWriter starts a sealed object in destination by writing its header.
func NewWriter(destination io.Writer, keys Keys, epoch uint32, context []byte) (*Writer, error) {
	return newWriter(destination, keys, epoch, context, rand.Reader)
}

// newWriter takes the salt source as a parameter so tests can make output repeatable.
func newWriter(destination io.Writer, keys Keys, epoch uint32, context []byte, saltSource io.Reader) (*Writer, error) {
	var salt [saltSize]byte
	if _, err := io.ReadFull(saltSource, salt[:]); err != nil {
		return nil, err
	}
	header := newHeader(keys.format(), keys.suite(), epoch, salt)

	ciphers, err := newSegmentCiphers(keys, header, context)
	if err != nil {
		return nil, err
	}
	if _, err := destination.Write(header.bytes()); err != nil {
		return nil, err
	}
	return &Writer{
		destination: destination,
		ciphers:     ciphers,
		pending:     make([]byte, 0, SegmentSize),
	}, nil
}

// Write accepts plaintext and seals it one segment at a time.
//
// A full segment is only sealed once more plaintext arrives after it. Until
// then we can't know whether it's the last one, and the last segment has to
// be marked final.
func (writer *Writer) Write(plaintext []byte) (int, error) {
	if writer.closed {
		return 0, errors.New("seal: write after close")
	}

	written := 0
	for written < len(plaintext) {
		if len(writer.pending) == SegmentSize {
			if err := writer.sealPending(false); err != nil {
				return written, err
			}
		}
		room := SegmentSize - len(writer.pending)
		take := min(room, len(plaintext)-written)
		writer.pending = append(writer.pending, plaintext[written:written+take]...)
		written += take
	}
	return written, nil
}

// Close seals whatever is pending as the final segment. It does not close the
// destination.
func (writer *Writer) Close() error {
	if writer.closed {
		return nil
	}
	writer.closed = true
	return writer.sealPending(true)
}

func (writer *Writer) sealPending(isFinal bool) error {
	sealedSegment := writer.ciphers.encrypt(writer.pending, writer.segmentNumber, isFinal)
	writer.segmentNumber++
	writer.pending = writer.pending[:0]

	_, err := writer.destination.Write(sealedSegment)
	return err
}

// Seal seals a small plaintext in one call. It's meant for Journal records and
// wrapped keys; stream large content through NewWriter instead.
func Seal(keys Keys, epoch uint32, context, plaintext []byte) ([]byte, error) {
	var sealed bytes.Buffer
	writer, err := NewWriter(&sealed, keys, epoch, context)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(plaintext); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return sealed.Bytes(), nil
}
