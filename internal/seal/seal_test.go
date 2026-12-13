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

func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

func mustSeal(t *testing.T, key []byte, ctx, plaintext []byte) []byte {
	t.Helper()
	out, err := Seal(key, 1, ctx, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sizes covers empty, partial, exact-segment and multi-segment objects.
var sizes = []int{0, 1, SegmentSize - 1, SegmentSize, SegmentSize + 1, 3 * SegmentSize, 3*SegmentSize + 5}

func TestRoundTrip(t *testing.T) {
	for _, n := range sizes {
		want := pattern(n)
		sealed := mustSeal(t, testKey, testContext, want)
		got, h, err := OpenBytes(testKey, testContext, sealed)
		if err != nil {
			t.Fatalf("size %d: %v", n, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("size %d: plaintext mismatch", n)
		}
		if h.Epoch != 1 {
			t.Fatalf("size %d: epoch %d", n, h.Epoch)
		}
	}
}

func TestStreamingWritesMatchLayout(t *testing.T) {
	// Write in odd-sized pieces; the object must still open to the same bytes.
	want := pattern(2*SegmentSize + 123)
	var out bytes.Buffer
	w, err := NewWriter(&out, testKey, 1, testContext)
	if err != nil {
		t.Fatal(err)
	}
	for p := want; len(p) > 0; {
		k := min(len(p), 1000)
		if _, err := w.Write(p[:k]); err != nil {
			t.Fatal(err)
		}
		p = p[k:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got, _, err := OpenBytes(testKey, testContext, out.Bytes())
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
	for _, r := range []struct{ off, n int }{
		{0, 10}, {SegmentSize - 3, 6}, {2*SegmentSize + 1, SegmentSize}, {len(want) - 2, 2},
	} {
		p := make([]byte, r.n)
		if _, err := object.ReadAt(p, int64(r.off)); err != nil {
			t.Fatalf("ReadAt(%d, %d): %v", r.off, r.n, err)
		}
		if !bytes.Equal(p, want[r.off:r.off+r.n]) {
			t.Fatalf("ReadAt(%d, %d): wrong bytes", r.off, r.n)
		}
	}
	p := make([]byte, 10)
	if n, err := object.ReadAt(p, int64(len(want)-4)); n != 4 || err != io.EOF {
		t.Fatalf("read past end: n=%d err=%v", n, err)
	}
}

func TestEveryByteIsAuthenticated(t *testing.T) {
	sealed := mustSeal(t, testKey, testContext, pattern(SegmentSize+10))
	for i := range sealed {
		bad := bytes.Clone(sealed)
		bad[i] ^= 0x01
		if _, _, err := OpenBytes(testKey, testContext, bad); err == nil {
			t.Fatalf("flipping byte %d went unnoticed", i)
		}
	}
}

func TestStructuralAttacks(t *testing.T) {
	plaintext := pattern(3 * SegmentSize)
	sealed := mustSeal(t, testKey, testContext, plaintext)
	seg := func(i int) []byte {
		start := HeaderSize + i*sealedSegmentSize
		return sealed[start : start+sealedSegmentSize]
	}
	header := sealed[:HeaderSize]
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	other := mustSeal(t, testKey, Context("chunk", []byte("version-2"), []byte{0, 0, 0, 3}), plaintext)

	cases := map[string]struct {
		key, ctx, sealed []byte
	}{
		"wrong key":            {bytes.Repeat([]byte{0x43}, KeySize), testContext, sealed},
		"wrong context":        {testKey, Context("chunk", []byte("version-1"), []byte{0, 0, 0, 4}), sealed},
		"swapped object":       {testKey, testContext, other},
		"segments reordered":   {testKey, testContext, join(header, seg(1), seg(0), seg(2))},
		"last segment dropped": {testKey, testContext, join(header, seg(0), seg(1))},
		"segment duplicated":   {testKey, testContext, join(header, seg(0), seg(1), seg(2), seg(2))},
		"tail cut mid-segment": {testKey, testContext, sealed[:len(sealed)-100]},
		"header only":          {testKey, testContext, header},
		"empty":                {testKey, testContext, nil},
	}
	for name, c := range cases {
		if _, _, err := OpenBytes(c.key, c.ctx, c.sealed); err == nil {
			t.Errorf("%s: opened successfully", name)
		}
	}
}

func TestHeader(t *testing.T) {
	sealed := mustSeal(t, testKey, testContext, []byte("x"))
	h, err := parseHeader(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if h.Format != FormatV1 || h.Suite != SuiteAESGCMXChaCha || h.Epoch != 1 {
		t.Fatalf("unexpected header %+v", h)
	}
	future := bytes.Clone(sealed)
	future[0] = 2
	if _, _, err := OpenBytes(testKey, testContext, future); !errors.Is(err, ErrUnsupported) {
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
	w, err := newWriter(&out, testKey, 7, testContext, bytes.NewReader(salt))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(pattern(SegmentSize + 10)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(out.Bytes())
	const want = "89df96e47cae92e7c547fdc88db9957355c831f80acd5fbc9ed1c6e8475a6981"
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("format digest changed:\n got %s\nwant %s", got, want)
	}
}

func FuzzOpenNeverPanics(f *testing.F) {
	f.Add(mustSealF(f, []byte("hello")))
	f.Add([]byte{1, 1, 0, 0, 0, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		object, err := Open(bytes.NewReader(data), int64(len(data)), testKey, testContext)
		if err != nil {
			return
		}
		plaintext := make([]byte, object.Size())
		object.ReadAt(plaintext, 0)
	})
}

func mustSealF(f *testing.F, p []byte) []byte {
	out, err := Seal(testKey, 1, testContext, p)
	if err != nil {
		f.Fatal(err)
	}
	return out
}
