package seal

import (
	"bytes"
	"errors"
	"io"
)

// Object is an opened sealed object. It reads plaintext from any offset and
// fetches and authenticates only the segments that cover the requested range,
// so seeking within a large video never downloads or decrypts the whole Chunk.
type Object struct {
	source        io.ReaderAt
	ciphers       *segmentCiphers
	segmentCount  uint64
	plaintextSize int64
}

// Open checks that the sealed object in source (sealedSize bytes long) is
// well-formed and prepares it for reading. Each segment is authenticated when
// it's read, not here.
func Open(source io.ReaderAt, sealedSize int64, keys Keys, context []byte) (*Object, error) {
	headerBytes := make([]byte, HeaderSize)
	if err := readExactly(source, headerBytes, 0); err != nil {
		return nil, err
	}
	header, err := parseHeader(headerBytes)
	if err != nil {
		return nil, err
	}

	segmentCount, plaintextSize, err := measureSegments(sealedSize-HeaderSize, Overhead(header.Suite))
	if err != nil {
		return nil, err
	}

	ciphers, err := newSegmentCiphers(keys, header, context)
	if err != nil {
		return nil, err
	}
	return &Object{
		source:        source,
		ciphers:       ciphers,
		segmentCount:  segmentCount,
		plaintextSize: plaintextSize,
	}, nil
}

// measureSegments works out how many segments follow the header and how much
// plaintext they hold. Every segment is full except the last, which holds
// 1 to SegmentSize bytes (or 0 bytes, but only when the whole object is
// empty). overhead is what the object's suite adds to each segment. Lengths
// a Writer could never produce are rejected.
func measureSegments(bodySize, overhead int64) (segmentCount uint64, plaintextSize int64, err error) {
	sealedSegment := SegmentSize + overhead
	fullSegments := bodySize / sealedSegment
	leftover := bodySize % sealedSegment

	switch {
	case bodySize < overhead:
		return 0, 0, ErrMalformed // too short for even one segment's tags
	case leftover == 0:
		// The last segment happens to be exactly full.
		return uint64(fullSegments), fullSegments * SegmentSize, nil
	case leftover < overhead:
		return 0, 0, ErrMalformed // a last segment too short to hold its tags
	case leftover == overhead && fullSegments > 0:
		return 0, 0, ErrMalformed // an empty last segment only exists in an empty object
	}

	lastSegmentPlaintext := leftover - overhead
	return uint64(fullSegments) + 1, fullSegments*SegmentSize + lastSegmentPlaintext, nil
}

// SealedSize is how long the suite 1 sealed object for plaintextSize bytes
// will be.
func SealedSize(plaintextSize int64) int64 {
	return SealedSizeIn(SuiteAESGCMXChaCha, plaintextSize)
}

// SealedSizeIn is how long the sealed object for plaintextSize bytes will be
// in suite.
func SealedSizeIn(suite uint8, plaintextSize int64) int64 {
	segmentCount := max(1, (plaintextSize+SegmentSize-1)/SegmentSize)
	return HeaderSize + plaintextSize + segmentCount*Overhead(suite)
}

// Size returns the length of the plaintext.
func (object *Object) Size() int64 { return object.plaintextSize }

// segment returns the authenticated plaintext of one segment.
func (object *Object) segment(segmentNumber uint64) ([]byte, error) {
	if segmentNumber >= object.segmentCount {
		return nil, ErrMalformed
	}

	isFinal := segmentNumber == object.segmentCount-1
	overhead := object.ciphers.overhead()
	sealedLength := SegmentSize + overhead
	if isFinal {
		plaintextBefore := int64(segmentNumber) * SegmentSize
		sealedLength = object.plaintextSize - plaintextBefore + overhead
	}

	sealedSegment := make([]byte, sealedLength)
	offset := HeaderSize + int64(segmentNumber)*(SegmentSize+overhead)
	if err := readExactly(object.source, sealedSegment, offset); err != nil {
		return nil, err
	}
	return object.ciphers.decrypt(sealedSegment, segmentNumber, isFinal)
}

// ReadAt reads plaintext starting at offset. Like any io.ReaderAt, it returns
// io.EOF when it reaches the end before filling buffer.
func (object *Object) ReadAt(buffer []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, errors.New("seal: negative offset")
	}

	filled := 0
	for filled < len(buffer) && offset < object.plaintextSize {
		segmentNumber := uint64(offset / SegmentSize)
		plaintext, err := object.segment(segmentNumber)
		if err != nil {
			return filled, err
		}

		offsetInSegment := offset % SegmentSize
		copied := copy(buffer[filled:], plaintext[offsetInSegment:])
		filled += copied
		offset += int64(copied)
	}

	if filled < len(buffer) {
		return filled, io.EOF
	}
	return filled, nil
}

// OpenBytes opens a whole sealed object held in memory and returns its plaintext.
func OpenBytes(keys Keys, context, sealed []byte) ([]byte, error) {
	object, err := Open(bytes.NewReader(sealed), int64(len(sealed)), keys, context)
	if err != nil {
		return nil, err
	}

	if object.Size() == 0 {
		// Reading nothing would decrypt nothing: open the one empty final
		// segment, so the key, the Context and the tags are still checked.
		if _, err := object.segment(0); err != nil {
			return nil, err
		}
		return []byte{}, nil
	}
	plaintext := make([]byte, object.Size())
	if _, err := object.ReadAt(plaintext, 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return plaintext, nil
}

// readExactly fills buffer from offset, treating a short read as a malformed
// object rather than a plain end of file.
func readExactly(source io.ReaderAt, buffer []byte, offset int64) error {
	_, err := source.ReadAt(buffer, offset)
	if errors.Is(err, io.EOF) {
		return ErrMalformed
	}
	return err
}
