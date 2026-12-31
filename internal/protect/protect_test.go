package protect

import (
	"bytes"
	"encoding/binary"
	"testing"

	"golang.org/x/crypto/argon2"

	"obsignet/internal/seal"
)

func TestProtectedRoundTrip(t *testing.T) {
	for _, suite := range []uint8{seal.SuiteAESGCMXChaCha, seal.SuiteKeccak} {
		t.Run(string('0'+suite), func(t *testing.T) { roundTrip(t, suite) })
	}
}

func roundTrip(t *testing.T, suite uint8) {
	header := NewHeader(suite)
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
	if got := int64(len(header) + len(sealed)); got != Size(suite, int64(len(plaintext))) {
		t.Errorf("protected file is %d bytes, Size says %d", got, Size(suite, int64(len(plaintext))))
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
	header := NewHeader(seal.SuiteAESGCMXChaCha)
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
	for _, forge := range []struct {
		at    int
		value byte
	}{{11, 0}, {11, 22}, {11, 19}, {12, 0}, {13, 0}, {13, 17}} { // log2 N, r, p; N=2^19 with r=8 is 512 MiB
		forged := bytes.Clone(header)
		forged[forge.at] = forge.value
		if _, err := Key("long enough password", forged); err != ErrNotProtected {
			t.Errorf("header[%d] = %d: %v", forge.at, forge.value, err)
		}
	}
}

func TestKeyOpensFormat1(t *testing.T) {
	header := bytes.Clone(NewHeader(seal.SuiteAESGCMXChaCha))
	header[4] = 1
	copy(header[9:14], binary.BigEndian.AppendUint32(nil, passes))
	header[13] = lanes
	want := argon2.IDKey([]byte("correct horse battery"), header[14:prefixSize], passes, memoryKiB, lanes, seal.KeySize)
	if got, err := Key("correct horse battery", header); err != nil || !bytes.Equal(got, want) {
		t.Errorf("format 1 key: %v", err)
	}
}

// Format 2 files, sealed in seal format 1 under the key itself, still open;
// format 3 seals in seal format 2, and its prefix can't be passed off as 2.
func TestFormat2StillOpens(t *testing.T) {
	header := NewHeader(seal.SuiteAESGCMXChaCha)
	if header[4] != 3 || header[prefixSize] != seal.FormatV2 {
		t.Fatalf("new header is format %d over seal format %d", header[4], header[prefixSize])
	}
	key, _ := Key("correct horse battery", header)
	sealed, _ := mustSegments(t, key, header).Seal(0, []byte("new"), true)
	downgraded := bytes.Clone(header)
	downgraded[4] = 2
	if segments, err := Segments(key, downgraded); err == nil {
		if _, err := segments.Open(0, sealed, true); err == nil {
			t.Error("format 3 opened as format 2")
		}
	}

	old := append(bytes.Clone(header[:prefixSize]), seal.NewHeader(seal.FormatV1, seal.SuiteAESGCMXChaCha, 0)...)
	old[4] = 2
	oldKey, _ := Key("correct horse battery", old)
	segments, err := seal.NewSegments(seal.Keys{V1: oldKey}, old[prefixSize:], context)
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ = segments.Seal(0, []byte("old"), true)
	if opened, err := mustSegments(t, oldKey, old).Open(0, sealed, true); err != nil || string(opened) != "old" {
		t.Errorf("format 2 file: %v", err)
	}
}

func mustSegments(t *testing.T, key, header []byte) *seal.Segments {
	segments, err := Segments(key, header)
	if err != nil {
		t.Fatal(err)
	}
	return segments
}

func TestSuite2NeedsItsKeccakKey(t *testing.T) {
	header := NewHeader(seal.SuiteKeccak)
	key, _ := Key("correct horse battery", header)
	sealed, err := mustSegments(t, key, header).Seal(0, []byte("secure"), true)
	if err != nil {
		t.Fatal(err)
	}
	// The same bytes under a suite 1 header are refused, not opened by two layers.
	downgraded := bytes.Clone(header)
	downgraded[prefixSize+1] = seal.SuiteAESGCMXChaCha
	if segments, err := Segments(key, downgraded); err == nil {
		if _, err := segments.Open(0, sealed, true); err == nil {
			t.Error("a suite 2 file opened as suite 1")
		}
	}
}
