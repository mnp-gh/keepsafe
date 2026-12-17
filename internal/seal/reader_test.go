package seal

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestReaderStreamsWhatOpenBytesOpens(t *testing.T) {
	for _, size := range sizes {
		want := pattern(size)
		sealed := mustSeal(t, testKey, testContext, want)
		reader, err := NewReader(bytes.NewReader(sealed), int64(len(sealed)), testKey, testContext)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		got, err := io.ReadAll(reader)
		if err != nil || !bytes.Equal(got, want) || reader.Size() != int64(size) {
			t.Fatalf("size %d: %v, plaintext match %v, Size %d", size, err, bytes.Equal(got, want), reader.Size())
		}
	}
}

func TestReaderStopsAtTheFirstBadSegment(t *testing.T) {
	want := pattern(3*SegmentSize + 5)
	sealed := mustSeal(t, testKey, testContext, want)
	for name, stream := range map[string][]byte{
		"broken off": sealed[:len(sealed)-1],
		"altered":    append(bytes.Clone(sealed[:len(sealed)-1]), sealed[len(sealed)-1]^1),
	} {
		reader, err := NewReader(bytes.NewReader(stream), int64(len(sealed)), testKey, testContext)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(reader)
		if err == nil || !bytes.Equal(got, want[:3*SegmentSize]) {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
		if name == "broken off" && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("broken off: %v", err)
		}
	}
}
