package seal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"testing"
)

var (
	testKey     = bytes.Repeat([]byte{0x42}, KeySize)
	testContext = Context("chunk", []byte("version-1"), []byte{0, 0, 0, 3})
)

func pattern(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i * 7)
	}
	return data
}

func mustSeal(tb testing.TB, key, context, plaintext []byte) []byte {
	tb.Helper()
	sealed, err := Seal(key, 1, context, plaintext)
	if err != nil {
		tb.Fatal(err)
	}
	return sealed
}

// sizes covers empty, partial, exact-segment and multi-segment objects.
var sizes = []int{0, 1, SegmentSize - 1, SegmentSize, SegmentSize + 1, 3 * SegmentSize, 3*SegmentSize + 5}

func TestRoundTrip(t *testing.T) {
	for _, size := range sizes {
		want := pattern(size)
		sealed := mustSeal(t, testKey, testContext, want)
		if SealedSize(int64(size)) != int64(len(sealed)) {
			t.Fatalf("size %d: SealedSize = %d, sealed %d", size, SealedSize(int64(size)), len(sealed))
		}
		got, err := OpenBytes(testKey, testContext, sealed)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("size %d: plaintext mismatch", size)
		}
	}
}

func TestStreamingWritesMatchLayout(t *testing.T) {
	// Write in odd-sized pieces; the object must still open to the same bytes.
	want := pattern(2*SegmentSize + 123)
	var out bytes.Buffer
	writer, err := NewWriter(&out, testKey, 1, testContext)
	if err != nil {
		t.Fatal(err)
	}
	for remaining := want; len(remaining) > 0; {
		piece := min(len(remaining), 1000)
		if _, err := writer.Write(remaining[:piece]); err != nil {
			t.Fatal(err)
		}
		remaining = remaining[piece:]
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := OpenBytes(testKey, testContext, out.Bytes())
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("streamed object did not round-trip: %v", err)
	}
}

func TestReadAtRanges(t *testing.T) {
	want := pattern(3*SegmentSize + 5)
	sealed := mustSeal(t, testKey, testContext, want)
	object, err := Open(bytes.NewReader(sealed), int64(len(sealed)), testKey, testContext)
	if err != nil {
		t.Fatal(err)
	}
	for _, read := range []struct{ offset, length int }{
		{0, 10}, {SegmentSize - 3, 6}, {2*SegmentSize + 1, SegmentSize}, {len(want) - 2, 2},
	} {
		got := make([]byte, read.length)
		if _, err := object.ReadAt(got, int64(read.offset)); err != nil {
			t.Fatalf("ReadAt(%d, %d): %v", read.offset, read.length, err)
		}
		if !bytes.Equal(got, want[read.offset:read.offset+read.length]) {
			t.Fatalf("ReadAt(%d, %d): wrong bytes", read.offset, read.length)
		}
	}

	pastEnd := make([]byte, 10)
	if n, err := object.ReadAt(pastEnd, int64(len(want)-4)); n != 4 || err != io.EOF {
		t.Fatalf("read past end: n=%d err=%v", n, err)
	}
}

func TestEveryByteIsAuthenticated(t *testing.T) {
	// 25x slower under -race, with nothing concurrent for it to check; CI
	// runs it without -race under WebAssembly.
	if raceDetector {
		t.Skip("slow under -race")
	}
	sealed := mustSeal(t, testKey, testContext, pattern(SegmentSize+10))
	for position := range sealed {
		tampered := bytes.Clone(sealed)
		tampered[position] ^= 0x01
		if _, err := OpenBytes(testKey, testContext, tampered); err == nil {
			t.Fatalf("flipping byte %d went unnoticed", position)
		}
	}
}

func TestAnEmptyObjectIsAuthenticated(t *testing.T) {
	sealed := mustSeal(t, testKey, testContext, nil)
	if got, err := OpenBytes(testKey, testContext, sealed); err != nil || len(got) != 0 {
		t.Fatalf("OpenBytes = %q, %v", got, err)
	}
	for name, open := range map[string]func() ([]byte, error){
		"another key":     func() ([]byte, error) { return OpenBytes(bytes.Repeat([]byte{1}, KeySize), testContext, sealed) },
		"another Context": func() ([]byte, error) { return OpenBytes(testKey, Context("other"), sealed) },
		"a flipped tag": func() ([]byte, error) {
			tampered := bytes.Clone(sealed)
			tampered[len(tampered)-1] ^= 1
			return OpenBytes(testKey, testContext, tampered)
		},
	} {
		if _, err := open(); !errors.Is(err, ErrAuth) {
			t.Errorf("%s = %v", name, err)
		}
	}
}

func TestStructuralAttacks(t *testing.T) {
	plaintext := pattern(3 * SegmentSize)
	sealed := mustSeal(t, testKey, testContext, plaintext)
	segment := func(number int) []byte {
		start := HeaderSize + number*sealedSegmentSize
		return sealed[start : start+sealedSegmentSize]
	}
	header := sealed[:HeaderSize]
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	other := mustSeal(t, testKey, Context("chunk", []byte("version-2"), []byte{0, 0, 0, 3}), plaintext)

	cases := map[string]struct {
		key, context, sealed []byte
	}{
		"wrong key":            {bytes.Repeat([]byte{0x43}, KeySize), testContext, sealed},
		"wrong context":        {testKey, Context("chunk", []byte("version-1"), []byte{0, 0, 0, 4}), sealed},
		"swapped object":       {testKey, testContext, other},
		"segments reordered":   {testKey, testContext, join(header, segment(1), segment(0), segment(2))},
		"last segment dropped": {testKey, testContext, join(header, segment(0), segment(1))},
		"segment duplicated":   {testKey, testContext, join(header, segment(0), segment(1), segment(2), segment(2))},
		"tail cut mid-segment": {testKey, testContext, sealed[:len(sealed)-100]},
		"header only":          {testKey, testContext, header},
		"empty":                {testKey, testContext, nil},
	}
	for name, attack := range cases {
		if _, err := OpenBytes(attack.key, attack.context, attack.sealed); err == nil {
			t.Errorf("%s: opened successfully", name)
		}
	}
}

func TestHeader(t *testing.T) {
	sealed := mustSeal(t, testKey, testContext, []byte("x"))
	header, err := parseHeader(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if header.Format != FormatV1 || header.Suite != SuiteAESGCMXChaCha || header.Epoch != 1 {
		t.Fatalf("unexpected header %+v", header)
	}
	future := bytes.Clone(sealed)
	future[0] = 2
	if _, err := OpenBytes(testKey, testContext, future); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("future format: got %v, want ErrUnsupported", err)
	}
	// Two seals of the same input must differ: fresh salt, fresh layer keys.
	if bytes.Equal(mustSeal(t, testKey, testContext, []byte("x")), sealed) {
		t.Fatal("sealing is deterministic; salt is not random")
	}
}

func TestContextIsUnambiguous(t *testing.T) {
	if bytes.Equal(Context("ab", []byte("c")), Context("a", []byte("bc"))) {
		t.Fatal("different field splits produced the same context")
	}
}

// TestFormatIsFrozen pins the exact bytes produced for a fixed key, salt and
// input. If it fails, the on-storage format changed and existing data in
// Telegram would no longer open: bump FormatV1 instead of editing the digest.
func TestFormatIsFrozen(t *testing.T) {
	salt := bytes.Repeat([]byte{0x5a}, saltSize)
	var out bytes.Buffer
	writer, err := newWriter(&out, testKey, 7, testContext, bytes.NewReader(salt))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(pattern(SegmentSize + 10)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(out.Bytes())
	const want = "89df96e47cae92e7c547fdc88db9957355c831f80acd5fbc9ed1c6e8475a6981"
	if got := hex.EncodeToString(digest[:]); got != want {
		t.Fatalf("format digest changed:\n got %s\nwant %s", got, want)
	}
}

func FuzzOpenNeverPanics(f *testing.F) {
	f.Add(mustSeal(f, testKey, testContext, []byte("hello")))
	f.Add([]byte{FormatV1, SuiteAESGCMXChaCha, 0, 0, 0, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		object, err := Open(bytes.NewReader(data), int64(len(data)), testKey, testContext)
		if err != nil {
			return
		}
		plaintext := make([]byte, object.Size())
		object.ReadAt(plaintext, 0)
	})
}

func TestMeasureSegments(t *testing.T) {
	cases := []struct {
		name         string
		bodySize     int64
		wantSegments uint64
		wantSize     int64 // plaintext bytes; -1 means the length must be rejected
	}{
		{"nothing", 0, 0, -1},
		{"too short for tags", SegmentOverhead - 1, 0, -1},
		{"empty object", SegmentOverhead, 1, 0},
		{"one byte", SegmentOverhead + 1, 1, 1},
		{"one full segment", sealedSegmentSize, 1, SegmentSize},
		{"full segment plus a stub too short for tags", sealedSegmentSize + 1, 0, -1},
		{"empty segment after a full one", sealedSegmentSize + SegmentOverhead, 0, -1},
		{"full segment plus one byte", sealedSegmentSize + SegmentOverhead + 1, 2, SegmentSize + 1},
	}
	for _, test := range cases {
		segments, size, err := measureSegments(test.bodySize)
		if test.wantSize == -1 {
			if !errors.Is(err, ErrMalformed) {
				t.Errorf("%s: got err %v, want ErrMalformed", test.name, err)
			}
			continue
		}
		if err != nil || segments != test.wantSegments || size != test.wantSize {
			t.Errorf("%s: got (%d, %d, %v), want (%d, %d, nil)", test.name, segments, size, err, test.wantSegments, test.wantSize)
		}
	}
}
