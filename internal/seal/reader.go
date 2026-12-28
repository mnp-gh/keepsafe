package seal

import (
	"errors"
	"io"
)

// Reader opens a sealed object as it streams in, one segment at a time, so
// only a segment is ever held in memory. Each segment's plaintext is handed
// out only once it has authenticated; a stream that ends early or holds a
// bad segment fails there, after the segments before it.
type Reader struct {
	source        io.Reader
	keys          Keys // until the header is read
	context       []byte
	ciphers       *segmentCiphers
	segmentCount  uint64
	segmentNumber uint64
	plaintextSize int64
	sealed        []byte
	opened        []byte // the current segment's plaintext
	pending       []byte // what of it is not yet read
}

// NewReader prepares to open the sealedSize-byte object in source. Nothing
// is read from source until the first Read. The suite is the one keys open,
// so its size can be measured before the header arrives.
func NewReader(source io.Reader, sealedSize int64, keys Keys, context []byte) (*Reader, error) {
	segmentCount, plaintextSize, err := measureSegments(sealedSize-HeaderSize, Overhead(keys.suite()))
	if err != nil {
		return nil, err
	}
	return &Reader{
		source:        source,
		keys:          keys.clone(),
		context:       context,
		segmentCount:  segmentCount,
		plaintextSize: plaintextSize,
	}, nil
}

// start reads the header and clears the keys once the ciphers hold them.
func (reader *Reader) start() error {
	headerBytes := make([]byte, HeaderSize)
	if _, err := io.ReadFull(reader.source, headerBytes); err != nil {
		return ErrMalformed
	}
	header, err := parseHeader(headerBytes)
	if err != nil {
		return err
	}
	reader.ciphers, err = newSegmentCiphers(reader.keys, header, reader.context)
	reader.keys.Clear()
	if err != nil {
		return err
	}
	reader.sealed = make([]byte, SegmentSize+reader.ciphers.overhead())
	return err
}

// Size returns the length of the plaintext.
func (reader *Reader) Size() int64 { return reader.plaintextSize }

// Read implements io.Reader. It clears each segment's plaintext once read.
func (reader *Reader) Read(buffer []byte) (int, error) {
	if reader.ciphers == nil {
		if err := reader.start(); err != nil {
			return 0, err
		}
	}
	for len(reader.pending) == 0 {
		clear(reader.opened)
		if reader.segmentNumber == reader.segmentCount {
			return 0, io.EOF
		}
		isFinal := reader.segmentNumber == reader.segmentCount-1
		sealedLength := int64(len(reader.sealed))
		if isFinal {
			sealedLength = reader.plaintextSize - int64(reader.segmentNumber)*SegmentSize + reader.ciphers.overhead()
		}
		sealedSegment := reader.sealed[:sealedLength]
		if _, err := io.ReadFull(reader.source, sealedSegment); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return 0, err
		}
		opened, err := reader.ciphers.decrypt(sealedSegment, reader.segmentNumber, isFinal)
		if err != nil {
			return 0, err
		}
		reader.segmentNumber++
		reader.opened, reader.pending = opened, opened
	}
	copied := copy(buffer, reader.pending)
	reader.pending = reader.pending[copied:]
	return copied, nil
}
