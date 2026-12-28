package seal

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

var keccakKey = Keys{AES: testKey.AES, XChaCha: testKey.XChaCha, Keccak: bytes.Repeat([]byte{0x66}, KeccakKeySize)}

func TestSuiteKeccakRoundTrip(t *testing.T) {
	for _, size := range sizes {
		want := pattern(size)
		sealed := mustSeal(t, keccakKey, testContext, want)
		if SealedSizeIn(SuiteKeccak, int64(size)) != int64(len(sealed)) {
			t.Fatalf("size %d: SealedSizeIn = %d, sealed %d", size, SealedSizeIn(SuiteKeccak, int64(size)), len(sealed))
		}
		if header, _ := parseHeader(sealed); header.Format != FormatV2 || header.Suite != SuiteKeccak {
			t.Fatalf("header %+v", header)
		}
		got, err := OpenBytes(keccakKey, testContext, sealed)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("size %d: OpenBytes: %v", size, err)
		}
		streamed, err := NewReader(bytes.NewReader(sealed), int64(len(sealed)), keccakKey, testContext)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(streamed); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("size %d: Reader: %v", size, err)
		}
	}
}

func TestSuiteKeccakReadAt(t *testing.T) {
	want := pattern(3*SegmentSize + 5)
	sealed := mustSeal(t, keccakKey, testContext, want)
	object, err := Open(bytes.NewReader(sealed), int64(len(sealed)), keccakKey, testContext)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 100)
	if _, err := object.ReadAt(got, 2*SegmentSize-50); err != nil || !bytes.Equal(got, want[2*SegmentSize-50:2*SegmentSize+50]) {
		t.Fatalf("ReadAt across segments: %v", err)
	}
}

// A secure Compartment's keys never open an object with fewer layers, and
// the drive's keys never open one with more.
func TestSuitesDontMix(t *testing.T) {
	twoLayers := mustSeal(t, testKey, testContext, []byte("x"))
	threeLayers := mustSeal(t, keccakKey, testContext, []byte("x"))
	otherKeccak := keccakKey
	otherKeccak.Keccak = bytes.Repeat([]byte{0x67}, KeccakKeySize)
	for name, open := range map[string]func() ([]byte, error){
		"suite 1 under Keccak keys": func() ([]byte, error) { return OpenBytes(keccakKey, testContext, twoLayers) },
		"suite 2 without Keccak":    func() ([]byte, error) { return OpenBytes(testKey, testContext, threeLayers) },
		"another Keccak key":        func() ([]byte, error) { return OpenBytes(otherKeccak, testContext, threeLayers) },
		"suite 1 streamed under Keccak keys": func() ([]byte, error) {
			reader, err := NewReader(bytes.NewReader(twoLayers), int64(len(twoLayers)), keccakKey, testContext)
			if err != nil {
				return nil, err
			}
			return io.ReadAll(reader)
		},
	} {
		if _, err := open(); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	short := keccakKey
	short.Keccak = short.Keccak[:KeySize]
	if _, err := Seal(short, 1, testContext, nil); err == nil {
		t.Error("sealed under a 256-bit Keccak key")
	}
}

func TestSuiteKeccakEveryByteIsAuthenticated(t *testing.T) {
	if raceDetector {
		t.Skip("slow under -race")
	}
	sealed := mustSeal(t, keccakKey, testContext, pattern(SegmentSize+10))
	for position := range sealed {
		tampered := bytes.Clone(sealed)
		tampered[position] ^= 0x01
		if _, err := OpenBytes(keccakKey, testContext, tampered); err == nil {
			t.Fatalf("flipping byte %d went unnoticed", position)
		}
	}
}

// The Keccak layer checks its own tag, so it holds even if both outer
// layers were broken.
func TestKeccakLayerAuthenticates(t *testing.T) {
	header := newHeader(FormatV2, SuiteKeccak, 1, [saltSize]byte{1})
	layer, err := newKeccakLayer(keccakKey.Keccak, header)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, data := pattern(1000), []byte("associated")
	sealed := layer.seal(plaintext, 3, data)
	if bytes.Contains(sealed, plaintext[:64]) || len(sealed) != len(plaintext)+keccakTagSize {
		t.Fatal("not encrypted, or the wrong size")
	}
	if got, err := layer.open(bytes.Clone(sealed), 3, data); err != nil || !bytes.Equal(got, plaintext) {
		t.Fatalf("open: %v", err)
	}
	for name, attempt := range map[string]func() ([]byte, error){
		"flipped ciphertext": func() ([]byte, error) {
			tampered := bytes.Clone(sealed)
			tampered[0] ^= 1
			return layer.open(tampered, 3, data)
		},
		"another segment number": func() ([]byte, error) { return layer.open(bytes.Clone(sealed), 4, data) },
		"other associated data":  func() ([]byte, error) { return layer.open(bytes.Clone(sealed), 3, []byte("associatee")) },
		"shorter than its tag":   func() ([]byte, error) { return layer.open(sealed[:keccakTagSize-1], 3, data) },
	} {
		if _, err := attempt(); !errors.Is(err, ErrAuth) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSuiteKeccakSegmentsMatchWriter(t *testing.T) {
	plaintext := pattern(2*SegmentSize + 77)
	header := NewHeader(FormatV2, SuiteKeccak, 0)
	var written bytes.Buffer
	writer, err := newWriter(&written, keccakKey, 0, testContext, bytes.NewReader(header[HeaderSize-saltSize:]))
	if err != nil {
		t.Fatal(err)
	}
	writer.Write(plaintext)
	writer.Close()

	segments, err := NewSegments(keccakKey, header, testContext)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := segments.Seal(0, plaintext, true)
	if err != nil || !bytes.Equal(append(bytes.Clone(header), sealed...), written.Bytes()) {
		t.Fatalf("Segments and Writer differ: %v", err)
	}
	if opened, err := segments.Open(0, sealed, true); err != nil || !bytes.Equal(opened, plaintext) {
		t.Fatalf("Segments.Open: %v", err)
	}
}

func TestMeasureSegmentsSuiteKeccak(t *testing.T) {
	overhead := Overhead(SuiteKeccak)
	if overhead != 96 {
		t.Fatalf("suite 2 overhead %d, want 96", overhead)
	}
	if segments, size, err := measureSegments(SegmentSize+overhead+overhead+1, overhead); err != nil || segments != 2 || size != SegmentSize+1 {
		t.Fatalf("got (%d, %d, %v)", segments, size, err)
	}
	if _, _, err := measureSegments(overhead-1, overhead); !errors.Is(err, ErrMalformed) {
		t.Fatalf("too short: %v", err)
	}
}

func TestSealKeccak(t *testing.T) {
	key, context := keccakKey.Keccak, Context("key-check")
	sealed, err := SealKeccak(key, context, []byte("check"))
	if err != nil || len(sealed) != len("check")+KeccakWrapSize {
		t.Fatalf("SealKeccak: %d bytes, %v", len(sealed), err)
	}
	if got, err := OpenKeccak(key, context, sealed); err != nil || string(got) != "check" {
		t.Fatalf("OpenKeccak: %q, %v", got, err)
	}
	if again, _ := SealKeccak(key, context, []byte("check")); bytes.Equal(again, sealed) {
		t.Fatal("no fresh salt")
	}
	tampered := bytes.Clone(sealed)
	tampered[3] ^= 1 // in the salt
	for name, attempt := range map[string]func() ([]byte, error){
		"another key":     func() ([]byte, error) { return OpenKeccak(bytes.Repeat([]byte{1}, KeccakKeySize), context, sealed) },
		"another Context": func() ([]byte, error) { return OpenKeccak(key, Context("other"), sealed) },
		"another salt":    func() ([]byte, error) { return OpenKeccak(key, context, tampered) },
		"too short":       func() ([]byte, error) { return OpenKeccak(key, context, sealed[:KeccakWrapSize-1]) },
		"a short key":     func() ([]byte, error) { return OpenKeccak(key[:KeySize], context, sealed) },
	} {
		if _, err := attempt(); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
}
