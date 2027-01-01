package vault

import (
	"bytes"
	"errors"
	"obsignet/internal/content/contenttest"
	"strings"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/transport"
)

// unlockWithDrive Unlocks with an in-memory Storage Account and waits until
// the Index is ready.
func unlockWithDrive(t *testing.T) (*testVault, *fakeBackend) {
	t.Helper()
	v := newVault(t)
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	<-fake.connected
	return v, fake
}

// storeFile saves text as entry's only Version and returns that Version.
func (v *testVault) storeFile(t *testing.T, entry journal.EntryID, text string) content.Version {
	t.Helper()
	version, err := contenttest.Store(t.Context(), v.current().drive.Content, v.master, strings.NewReader(text), int64(len(text)))
	if err != nil {
		t.Fatal(err)
	}
	err = v.current().drive.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: entry, Name: string(entry)},
		journal.Change{Kind: journal.NewVersion, Entry: entry, Version: &version})
	if err != nil {
		t.Fatal(err)
	}
	return version
}

// openSession does what a browser does at the start of a session.
func (v *testVault) openSession(t *testing.T) (id string, secret []byte) {
	t.Helper()
	return v.openSessionAs(t, owner)
}

func (v *testVault) openSessionAs(t *testing.T, email string) (id string, secret []byte) {
	t.Helper()
	public, err := v.TransportPublicKey()
	if err != nil {
		t.Fatal(err)
	}
	wrapped, secret, err := transport.NewHandoff(public, email)
	if err != nil {
		t.Fatal(err)
	}
	id, err = v.OpenSession(wrapped, email, email == owner, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return id, secret
}

func (v *testVault) download(t *testing.T, id, entry string, version content.Version, want Range) (Download, error) {
	t.Helper()
	return v.Download(t.Context(), DownloadRequest{
		Session: id, Email: owner, Entry: entry, Version: version.ID,
		Path: "/entries/" + entry + "/versions/" + version.ID, Range: want,
	})
}

func TestDownloadIsSealedForTheSessionAndRequest(t *testing.T) {
	v, _ := unlockWithDrive(t)
	version := v.storeFile(t, "f", "hello, encrypted world")
	id, secret := v.openSession(t)

	got, err := v.download(t, id, "f", version, Range{Start: 7, End: 15})
	if err != nil || got.Start != 7 || got.Length != 9 || got.Size != 22 {
		t.Fatalf("download = %+v, %v", got, err)
	}
	if bytes.Contains(got.Sealed, []byte("encrypted")) {
		t.Fatal("plaintext in the response")
	}
	opened, err := transport.OpenDownload(secret, "/entries/f/versions/"+version.ID, version.ID, 7, got.Sealed)
	if err != nil || string(opened) != "encrypted" {
		t.Errorf("opened %q, %v", opened, err)
	}

	// A Version in the Trash can still be previewed.
	v.current().drive.Record(t.Context(), journal.Change{Kind: journal.Delete, Entry: "f"})
	if got, err := v.download(t, id, "f", version, Range{Start: 0, End: -1}); err != nil || got.Length != 22 {
		t.Errorf("download from the Trash = %+v, %v", got, err)
	}
}

func TestDownloadRefuses(t *testing.T) {
	v, fake := unlockWithDrive(t)
	version := v.storeFile(t, "f", "content")
	id, _ := v.openSession(t)
	all := Range{Start: 0, End: -1}

	for name, test := range map[string]struct {
		session, entry string
		version        content.Version
		want           Range
		err            error
	}{
		"no session":         {"", "f", version, all, ErrNoSession},
		"unknown session":    {"nope", "f", version, all, ErrNoSession},
		"another Entry":      {id, "g", version, all, ErrNotFound},
		"unknown Version":    {id, "f", content.Version{ID: "nope"}, all, ErrNotFound},
		"range past the end": {id, "f", version, Range{Start: 7, End: -1}, ErrRange},
	} {
		if _, err := v.download(t, test.session, test.entry, test.version, test.want); !errors.Is(err, test.err) {
			t.Errorf("%s: %v, want %v", name, err, test.err)
		}
	}

	fake.Named(v.master.ContentStoreName()).Delete(t.Context(), version.Chunks[0].Ref)
	if _, err := v.download(t, id, "f", version, all); !errors.Is(err, ErrContentMissing) {
		t.Errorf("missing Chunk: %v", err)
	}
}

func TestEmptyVersionDownloadsAsAnEmptySealedObject(t *testing.T) {
	v, _ := unlockWithDrive(t)
	version := v.storeFile(t, "empty", "")
	id, secret := v.openSession(t)

	got, err := v.download(t, id, "empty", version, Range{Start: 0, End: -1})
	if err != nil || got.Size != 0 || got.Length != 0 {
		t.Fatalf("download = %+v, %v", got, err)
	}
	if opened, err := transport.OpenDownload(secret, "/entries/empty/versions/"+version.ID, version.ID, 0, got.Sealed); err != nil || len(opened) != 0 {
		t.Errorf("opened %q, %v", opened, err)
	}
}

func TestSessionsEndOnLogoutAndLock(t *testing.T) {
	v, _ := unlockWithDrive(t)
	version := v.storeFile(t, "f", "content")
	all := Range{Start: 0, End: -1}

	loggedOut, _ := v.openSession(t)
	v.EndSession(loggedOut, owner)
	if _, err := v.download(t, loggedOut, "f", version, all); !errors.Is(err, ErrNoSession) {
		t.Errorf("after logout: %v", err)
	}

	beforeLock, _ := v.openSession(t)
	v.Lock()
	if v.seed != nil {
		t.Error("the transport seed outlived Lock")
	}
	if _, err := v.download(t, beforeLock, "f", version, all); !errors.Is(err, ErrLocked) {
		t.Errorf("while Locked: %v", err)
	}
	v.newBackend = nil // the session check comes before the Index is needed
	v.unlock(v.master.RecoveryPhrases(), "a")
	if _, err := v.download(t, beforeLock, "f", version, all); !errors.Is(err, ErrNoSession) {
		t.Errorf("session from before Lock: %v", err)
	}
}

func TestDownloadBeforeTheIndexIsReady(t *testing.T) {
	v := newVault(t)
	if _, err := v.OpenSession(nil, owner, true, time.Now()); !errors.Is(err, ErrLocked) {
		t.Errorf("OpenSession while Locked: %v", err)
	}
	v.unlock(v.master.RecoveryPhrases(), "a") // no Storage Backend, so the Index never gets ready
	id, _ := v.openSession(t)
	if _, err := v.download(t, id, "f", content.Version{ID: "v"}, Range{Start: 0, End: -1}); !errors.Is(err, ErrNotReady) {
		t.Errorf("before the Index is ready: %v", err)
	}
}

func TestClamp(t *testing.T) {
	for _, test := range []struct {
		want          Range
		size          int64
		start, length int64
		ok            bool
	}{
		{Range{10, -1}, 3 * MaxDownload, 10, MaxDownload, true},
		{Range{0, -1}, MaxDownload / 2, 0, MaxDownload / 2, true},
		{Range{0, 100}, 7, 0, 7, true},
		{Range{0, -1}, 0, 0, 0, true},
		{Range{7, -1}, 7, 0, 0, false},
		{Range{1, -1}, 0, 0, 0, false},
	} {
		start, length, ok := clamp(test.want, test.size)
		if start != test.start || length != test.length || ok != test.ok {
			t.Errorf("clamp(%+v, %d) = %d, %d, %v", test.want, test.size, start, length, ok)
		}
	}
}
