package seal

import (
	"bytes"
	"testing"
)

// Segments sealed out of order make the same object a Writer would, and
// any run of them opens on its own.
func TestSegmentsMatchWriter(t *testing.T) {
	key := Keys{AES: bytes.Repeat([]byte{7}, KeySize), XChaCha: bytes.Repeat([]byte{8}, KeySize)}
	context := Context("test")
	plaintext := bytes.Repeat([]byte("segments "), 3*SegmentSize/9+100)

	header := NewHeader(FormatV2, SuiteAESGCMXChaCha, 0)
	var written bytes.Buffer
	writer, err := newWriter(&written, key, 0, context, bytes.NewReader(header[HeaderSize-saltSize:]))
	if err != nil {
		t.Fatal(err)
	}
	writer.Write(plaintext)
	writer.Close()

	segments, err := NewSegments(key, header, context)
	if err != nil {
		t.Fatal(err)
	}
	tail, err := segments.Seal(2, plaintext[2*SegmentSize:], true)
	if err != nil {
		t.Fatal(err)
	}
	head, err := segments.Seal(0, plaintext[:2*SegmentSize], false)
	if err != nil {
		t.Fatal(err)
	}
	if got := append(append(header, head...), tail...); !bytes.Equal(got, written.Bytes()) {
		t.Fatal("Segments and Writer sealed different bytes")
	}

	middle := head[sealedSegmentSize:]
	opened, err := segments.Open(1, middle, false)
	if err != nil || !bytes.Equal(opened, plaintext[SegmentSize:2*SegmentSize]) {
		t.Fatalf("opening segment 1: %v", err)
	}
	if _, err := segments.Open(1, middle, true); err == nil {
		t.Error("a middle segment opened as the final one")
	}
	if _, err := segments.Open(0, middle, false); err == nil {
		t.Error("a segment opened at the wrong position")
	}
	if _, err := segments.Seal(0, plaintext[:100], false); err == nil {
		t.Error("sealed a short segment that isn't final")
	}
}
