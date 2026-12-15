package protect

import (
	"bytes"
	"testing"

	"keepsafe/internal/seal"
)

func TestProtectedRoundTrip(t *testing.T) {
	header := NewHeader()
	key, err := Key("correct horse battery", header)
	if err != nil {
		t.Fatal(err)
	}
	segments, err := Segments(key, header)
	if err != nil {
		t.Fatal(err)
	}
	plaintext := bytes.Repeat([]byte("protected "), seal.SegmentSize/5)
	sealed, err := segments.Seal(0, plaintext, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := int64(len(header) + len(sealed)); got != Size(int64(len(plaintext))) {
		t.Errorf("protected file is %d bytes, Size says %d", got, Size(int64(len(plaintext))))
	}

	again, _ := Key("correct horse battery", header)
	opened, err := mustSegments(t, again, header).Open(0, sealed, true)
	if err != nil || !bytes.Equal(opened, plaintext) {
		t.Fatalf("reopening: %v", err)
	}
	wrong, _ := Key("wrong horse battery", header)
	if _, err := mustSegments(t, wrong, header).Open(0, sealed, true); err == nil {
		t.Error("opened with the wrong File Password")
	}
}

func TestKeyRefuses(t *testing.T) {
	header := NewHeader()
	if _, err := Key("short", header); err != ErrShortPassword {
		t.Errorf("short password: %v", err)
	}
	forged := bytes.Clone(header)
	forged[5] = 0xff // 4 GiB of memory
	if _, err := Key("long enough password", forged); err != ErrNotProtected {
		t.Errorf("forged cost: %v", err)
	}
	if _, err := Key("long enough password", []byte("not a header")); err != ErrNotProtected {
		t.Errorf("not a header: %v", err)
	}
}

func mustSegments(t *testing.T, key, header []byte) *seal.Segments {
	segments, err := Segments(key, header)
	if err != nil {
		t.Fatal(err)
	}
	return segments
}
