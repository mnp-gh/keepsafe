package gateway

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mnp-gh/keepsafe/internal/content"
	"github.com/mnp-gh/keepsafe/internal/journal"
	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/storage"
	"github.com/mnp-gh/keepsafe/internal/transport"
)

// unlockWithDrive Unlocks with an in-memory Storage Account and waits until
// the Index is ready.
func unlockWithDrive(t *testing.T) (*testDrive, *fakeBackend) {
	t.Helper()
	drive := newDrive(t)
	fake := &fakeBackend{connected: make(chan struct{}), stopped: make(chan struct{})}
	drive.gateway.newBackend = func(keys.MasterKey) storage.Backend { return fake }
	if rec := drive.unlock(drive.key.RecoveryPhrase()); rec.Code != http.StatusNoContent {
		t.Fatalf("unlock = %d", rec.Code)
	}
	<-fake.connected
	t.Cleanup(drive.gateway.Lock)
	return drive, fake
}

// storeFile saves text as entry's only Version and returns that Version.
func (drive *testDrive) storeFile(t *testing.T, entry journal.EntryID, text string) content.Version {
	t.Helper()
	opened := drive.gateway.drive
	version, err := content.Store(t.Context(), opened.Content, drive.key, strings.NewReader(text), int64(len(text)))
	if err != nil {
		t.Fatal(err)
	}
	err = opened.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: entry, Name: string(entry)},
		journal.Change{Kind: journal.NewVersion, Entry: entry, Version: &version})
	if err != nil {
		t.Fatal(err)
	}
	return version
}

// openSession does what a browser does at the start of a session.
func (drive *testDrive) openSession(t *testing.T) (id string, secret []byte) {
	t.Helper()
	secret = bytes.Repeat([]byte{5}, transport.SecretSize)
	wrapped, err := transport.Wrap(drive.do("GET", "/transport-key", "").Body.Bytes(), secret, owner)
	if err != nil {
		t.Fatal(err)
	}
	rec := drive.do("POST", "/session", string(wrapped))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /session = %d %s", rec.Code, rec.Body)
	}
	return rec.Body.String(), secret
}

func (drive *testDrive) download(sessionID, path, byteRange string) *httptest.ResponseRecorder {
	request := httptest.NewRequest("GET", path, nil)
	request.Header.Set(sessionHeader, sessionID)
	if byteRange != "" {
		request.Header.Set("Range", byteRange)
	}
	return drive.serve(request)
}

func TestDownloadIsSealedForTheSessionAndRequest(t *testing.T) {
	drive, _ := unlockWithDrive(t)
	version := drive.storeFile(t, "f", "hello, encrypted world")
	id, secret := drive.openSession(t)
	path := "/entries/f/versions/" + version.ID

	rec := drive.download(id, path, "bytes=7-15")
	if rec.Code != http.StatusOK || rec.Header().Get(rangeHeader) != "7-15/22" {
		t.Fatalf("download = %d, range %q", rec.Code, rec.Header().Get(rangeHeader))
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("encrypted")) {
		t.Fatal("plaintext in the response")
	}
	got, err := transport.OpenDownload(secret, path, version.ID, 7, rec.Body.Bytes())
	if err != nil || string(got) != "encrypted" {
		t.Errorf("opened %q, %v", got, err)
	}

	// A Version in the Trash can still be previewed.
	drive.gateway.drive.Record(t.Context(), journal.Change{Kind: journal.Delete, Entry: "f"})
	if rec := drive.download(id, path, ""); rec.Code != http.StatusOK || rec.Header().Get(rangeHeader) != "0-21/22" {
		t.Errorf("download from the Trash = %d, range %q", rec.Code, rec.Header().Get(rangeHeader))
	}
}

func TestDownloadRefuses(t *testing.T) {
	drive, _ := unlockWithDrive(t)
	version := drive.storeFile(t, "f", "content")
	id, _ := drive.openSession(t)
	path := "/entries/f/versions/" + version.ID

	for name, test := range map[string]struct {
		session, path, byteRange string
		want                     int
	}{
		"no session":          {"", path, "", http.StatusUnauthorized},
		"unknown session":     {"nope", path, "", http.StatusUnauthorized},
		"another Entry":       {id, "/entries/g/versions/" + version.ID, "", http.StatusNotFound},
		"unknown Version":     {id, "/entries/f/versions/nope", "", http.StatusNotFound},
		"range past the end":  {id, path, "bytes=7-", http.StatusRequestedRangeNotSatisfiable},
		"suffix range":        {id, path, "bytes=-3", http.StatusRequestedRangeNotSatisfiable},
		"two ranges":          {id, path, "bytes=0-1,3-4", http.StatusRequestedRangeNotSatisfiable},
		"not a byte range":    {id, path, "items=0-1", http.StatusRequestedRangeNotSatisfiable},
		"range ends before":   {id, path, "bytes=4-2", http.StatusRequestedRangeNotSatisfiable},
		"non-numeric range":   {id, path, "bytes=a-", http.StatusRequestedRangeNotSatisfiable},
		"bounded range is ok": {id, path, "bytes=0-100", http.StatusOK},
	} {
		if rec := drive.download(test.session, test.path, test.byteRange); rec.Code != test.want {
			t.Errorf("%s = %d, want %d", name, rec.Code, test.want)
		}
	}
}

func TestEmptyVersionDownloadsAsAnEmptySealedObject(t *testing.T) {
	drive, _ := unlockWithDrive(t)
	version := drive.storeFile(t, "empty", "")
	id, secret := drive.openSession(t)
	path := "/entries/empty/versions/" + version.ID

	rec := drive.download(id, path, "")
	if rec.Code != http.StatusOK || rec.Header().Get(rangeHeader) != "" {
		t.Fatalf("download = %d, range %q", rec.Code, rec.Header().Get(rangeHeader))
	}
	if got, err := transport.OpenDownload(secret, path, version.ID, 0, rec.Body.Bytes()); err != nil || len(got) != 0 {
		t.Errorf("opened %q, %v", got, err)
	}
}

func TestSessionsEndOnLogoutAndLock(t *testing.T) {
	drive, _ := unlockWithDrive(t)
	version := drive.storeFile(t, "f", "content")
	path := "/entries/f/versions/" + version.ID

	loggedOut, _ := drive.openSession(t)
	request := httptest.NewRequest("DELETE", "/session", nil)
	request.Header.Set(sessionHeader, loggedOut)
	if rec := drive.serve(request); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /session = %d", rec.Code)
	}
	if rec := drive.download(loggedOut, path, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("after logout = %d, want 401", rec.Code)
	}

	locked, _ := drive.openSession(t)
	drive.gateway.Lock()
	drive.gateway.newBackend = nil // the session check comes before the Index is needed
	drive.unlock(drive.key.RecoveryPhrase())
	if rec := drive.download(locked, path, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("session from before Lock = %d, want 401", rec.Code)
	}
}

func TestDownloadStatusesWhileNotReady(t *testing.T) {
	drive := newDrive(t)
	if rec := drive.do("POST", "/session", "x"); rec.Code != http.StatusLocked {
		t.Errorf("POST /session while Locked = %d, want 423", rec.Code)
	}
	drive.unlock(drive.key.RecoveryPhrase()) // no Storage Backend, so the Index never gets ready
	id, _ := drive.openSession(t)
	if rec := drive.download(id, "/entries/f/versions/v", ""); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("before the Index is ready = %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestMissingChunkIsGone(t *testing.T) {
	drive, fake := unlockWithDrive(t)
	version := drive.storeFile(t, "f", "content")
	fake.Named(drive.key.ContentChannelTitle()).Delete(t.Context(), version.Chunks[0].MessageID)
	id, _ := drive.openSession(t)
	if rec := drive.download(id, "/entries/f/versions/"+version.ID, ""); rec.Code != http.StatusGone {
		t.Errorf("missing Chunk = %d, want 410", rec.Code)
	}
}

func TestPlaintextRangeIsClampedToMaxDownload(t *testing.T) {
	start, length, ok := plaintextRange("bytes=10-", 3*maxDownload)
	if !ok || start != 10 || length != maxDownload {
		t.Errorf("= %d, %d, %v", start, length, ok)
	}
	if _, length, _ := plaintextRange("", maxDownload/2); length != maxDownload/2 {
		t.Errorf("whole small Version = %d", length)
	}
}
