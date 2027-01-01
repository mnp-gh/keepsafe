package seal

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sealed")
	want := pattern(SegmentSize + 5)
	if err := WriteFile(path, testKey, 1, testContext, want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode %v, want 0600", mode)
	}
	got, err := ReadFile(path, testKey, 1, testContext)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadFile = %v, plaintext match %v", err, bytes.Equal(got, want))
	}
}

func TestReadFileMissing(t *testing.T) {
	if _, err := ReadFile(filepath.Join(t.TempDir(), "absent"), testKey, 1, testContext); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadFile = %v, want fs.ErrNotExist", err)
	}
}

func TestReadFileWrongKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sealed")
	if err := WriteFile(path, testKey, 1, testContext, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	wrong := Keys{AES: bytes.Repeat([]byte{0x01}, KeySize), XChaCha: testKey.XChaCha}
	if _, err := ReadFile(path, wrong, 1, testContext); err == nil {
		t.Fatal("opened under the wrong key")
	}
}

func TestReadFileResealsOutdated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sealed")
	want := []byte("sealed in format 1")
	if err := WriteFile(path, v1Key, 1, testContext, want); err != nil {
		t.Fatal(err)
	}
	both := Keys{AES: testKey.AES, XChaCha: testKey.XChaCha, V1: v1Key.V1}
	got, err := ReadFile(path, both, 1, testContext)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadFile = %q, %v", got, err)
	}
	sealed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if sealed[0] != FormatV2 {
		t.Fatalf("format %d after ReadFile, want %d", sealed[0], FormatV2)
	}
	if got, err := OpenBytes(testKey, testContext, sealed); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("re-sealed file: %q, %v", got, err)
	}
}
