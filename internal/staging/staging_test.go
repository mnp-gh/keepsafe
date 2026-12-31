package staging

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/keys"
	"obsignet/internal/seal"
)

func open(t *testing.T, dir string, key keys.MasterKeys) *Staging {
	t.Helper()
	staging, err := Open(dir, 1<<20, key)
	if err != nil {
		t.Fatal(err)
	}
	return staging
}

func stage(t *testing.T, staging *Staging, key keys.MasterKeys, version Version, plaintext []byte) Version {
	t.Helper()
	upload, err := staging.Begin(key, version, int64(len(plaintext)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := upload.Write(plaintext); err != nil {
		t.Fatal(err)
	}
	if err := upload.Commit(); err != nil {
		t.Fatal(err)
	}
	return upload.version
}

func TestStagedVersionsSurviveARestart(t *testing.T) {
	dir, key := t.TempDir(), keys.NewMasterKeys()
	staging := open(t, dir, key)
	staged := stage(t, staging, key, Version{Entry: "f", New: true, Parent: "p", Name: "a.txt"}, []byte("hello"))
	if err := staging.Uploaded(staged.ID, 0, content.Chunk{Ref: "ref", SHA256: "ab"}); err != nil {
		t.Fatal(err)
	}
	staging.Close()

	reopened := open(t, dir, key)
	versions := reopened.Versions()
	if len(versions) != 1 || versions[0].Name != "a.txt" || versions[0].Chunks[0].Ref != "ref" || versions[0].Chunks[0].SHA256 != "ab" || versions[0].ID != staged.ID || versions[0].Staged.IsZero() {
		t.Fatalf("after restart: %+v", versions)
	}
	select {
	case <-reopened.Ready():
	default:
		t.Error("a restart with Versions Staged did not signal Ready")
	}

	file, err := reopened.Chunk(staged.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	sealed, _ := io.ReadAll(file)
	if int64(len(sealed)) != staged.Chunks[0].Size || bytes.Contains(sealed, []byte("hello")) {
		t.Errorf("Chunk on disk: %d bytes, plaintext visible: %v", len(sealed), bytes.Contains(sealed, []byte("hello")))
	}
}

func TestManifestIsSealedUnderTheStagingKey(t *testing.T) {
	dir, key := t.TempDir(), keys.NewMasterKeys()
	stage(t, open(t, dir, key), key, Version{Entry: "f", New: true, Name: "secret-name.txt"}, []byte("x"))
	manifest, _ := os.ReadFile(filepath.Join(dir, manifestName))
	if bytes.Contains(manifest, []byte("secret-name")) {
		t.Error("the manifest shows a file name")
	}
	if _, err := Open(dir, 1<<20, keys.NewMasterKeys()); !errors.Is(err, seal.ErrAuth) {
		t.Errorf("another Master Key opened the manifest: %v", err)
	}
}

func TestUncommittedUploadsAreDeletedOnOpen(t *testing.T) {
	dir, key := t.TempDir(), keys.NewMasterKeys()
	upload, err := open(t, dir, key).Begin(key, Version{Entry: "f", New: true}, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	upload.Write([]byte("half"))

	open(t, dir, key)
	if _, err := os.Stat(filepath.Join(dir, upload.version.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("uncommitted upload left on disk: %v", err)
	}
}

func TestBeginRefusesOverTheCapCountingUploadsInProgress(t *testing.T) {
	dir, key := t.TempDir(), keys.NewMasterKeys()
	size := int64(1000)
	staging, err := Open(dir, 2*seal.SealedSize(size), key)
	if err != nil {
		t.Fatal(err)
	}
	first, err := staging.Begin(key, Version{Entry: "a", New: true}, size, nil)
	if err != nil {
		t.Fatal(err)
	}
	stage(t, staging, key, Version{Entry: "b", New: true}, make([]byte, size))
	if got, want := staging.Usage(), (Usage{Versions: 1, Bytes: 2 * seal.SealedSize(size), Cap: 2 * seal.SealedSize(size)}); got != want {
		t.Errorf("Usage = %+v, want %+v", got, want)
	}
	if _, err := staging.Begin(key, Version{Entry: "c", New: true}, 1, nil); !errors.Is(err, ErrFull) {
		t.Fatalf("over the cap: %v, want ErrFull", err)
	}

	first.Abort() // frees its reservation
	if _, err := staging.Begin(key, Version{Entry: "c", New: true}, size, nil); err != nil {
		t.Errorf("after an Abort: %v", err)
	}
}

func TestRenameMoveAndDiscardEditOnlyStagedFiles(t *testing.T) {
	dir, key := t.TempDir(), keys.NewMasterKeys()
	staging := open(t, dir, key)
	first := stage(t, staging, key, Version{Entry: "f", New: true, Name: "a"}, []byte("1"))
	stage(t, staging, key, Version{Entry: "f", Starting: first.ID}, []byte("2"))
	stage(t, staging, key, Version{Entry: "stored"}, []byte("3"))

	if err := staging.Rename("f", "b"); err != nil {
		t.Fatal(err)
	}
	if err := staging.Move("f", "folder", ""); err != nil {
		t.Fatal(err)
	}
	if err := staging.Rename("stored", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("renamed a Stored file in Staging: %v", err)
	}
	if v := staging.Versions()[0]; v.Name != "b" || v.Parent != "folder" {
		t.Errorf("after rename and move: %+v", v)
	}

	discarded, err := staging.Discard("f")
	if err != nil || len(discarded) != 2 {
		t.Fatalf("Discard = %d Versions, %v", len(discarded), err)
	}
	if versions := staging.Versions(); len(versions) != 1 || versions[0].Entry != "stored" {
		t.Errorf("left: %+v", versions)
	}
	if _, err := os.Stat(filepath.Join(dir, first.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("discarded content left on disk: %v", err)
	}
}

func TestClosedStagingTakesNothing(t *testing.T) {
	dir, key := t.TempDir(), keys.NewMasterKeys()
	staging := open(t, dir, key)
	upload, _ := staging.Begin(key, Version{Entry: "f", New: true}, 1, nil)
	upload.Write([]byte("x"))
	staging.Close()
	if err := upload.Commit(); !errors.Is(err, ErrClosed) {
		t.Errorf("Commit after Close: %v", err)
	}
	if _, err := staging.Begin(key, Version{Entry: "g", New: true}, 1, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("Begin after Close: %v", err)
	}
}

func TestAnOldManifestIsSealedAgainOnAMigratedDrive(t *testing.T) {
	dir, roots := t.TempDir(), keys.NewMasterKeys()
	old := keys.MasterKeys{A: roots.A, Roots: 1}
	staging := open(t, dir, old)
	stage(t, staging, old, Version{Entry: "f", New: true, Name: "a.txt"}, []byte("hello"))
	staging.Close()

	reopened := open(t, dir, roots)
	defer reopened.Close()
	manifest, _ := os.ReadFile(filepath.Join(dir, manifestName))
	if manifest[0] != seal.FormatV2 || len(reopened.Versions()) != 1 {
		t.Errorf("manifest format %d with %d Versions; want format 2 with the Staged one", manifest[0], len(reopened.Versions()))
	}
}
