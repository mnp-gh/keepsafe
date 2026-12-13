package gateway

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/storage"
	"github.com/mnp-gh/keepsafe/internal/storage/storagetest"
)

type testDrive struct {
	gateway *Gateway
	key     keys.MasterKey
	clock   time.Time
}

func newDrive(t *testing.T) *testDrive {
	t.Helper()
	key := keys.NewMasterKey()
	keyCheck, err := keys.SealKeyCheck(key)
	if err != nil {
		t.Fatal(err)
	}
	drive := &testDrive{gateway: New(keyCheck, nil), key: key, clock: time.Unix(1_000_000, 0)}
	drive.gateway.now = func() time.Time { return drive.clock }
	return drive
}

func (drive *testDrive) do(method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.RemoteAddr = "100.64.0.1:5555"
	rec := httptest.NewRecorder()
	drive.gateway.Handler().ServeHTTP(rec, request)
	return rec
}

func (drive *testDrive) unlock(phrase string) *httptest.ResponseRecorder {
	return drive.do("POST", "/unlock", `{"phrase":"`+phrase+`"}`)
}

func TestStartsLocked(t *testing.T) {
	drive := newDrive(t)

	if rec := drive.do("GET", "/status", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"locked"`) {
		t.Errorf("/status = %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/", "/files", "/anything/else"} {
		if rec := drive.do("GET", path, ""); rec.Code != http.StatusLocked {
			t.Errorf("%s while Locked = %d, want 423", path, rec.Code)
		}
	}
}

func TestUnlockThenLock(t *testing.T) {
	drive := newDrive(t)

	if rec := drive.unlock(drive.key.RecoveryPhrase()); rec.Code != http.StatusNoContent {
		t.Fatalf("unlock = %d %s", rec.Code, rec.Body)
	}
	if rec := drive.do("GET", "/status", ""); !strings.Contains(rec.Body.String(), `"unlocked"`) {
		t.Errorf("/status = %s", rec.Body)
	}
	if rec := drive.do("GET", "/files", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown path while Unlocked = %d, want 404", rec.Code)
	}
	if rec := drive.unlock(drive.key.RecoveryPhrase()); rec.Code != http.StatusConflict {
		t.Errorf("second unlock = %d, want 409", rec.Code)
	}

	if rec := drive.do("POST", "/lock", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("lock = %d", rec.Code)
	}
	if drive.gateway.key != nil {
		t.Error("Master Key kept after Lock")
	}
	if rec := drive.do("GET", "/files", ""); rec.Code != http.StatusLocked {
		t.Errorf("after Lock = %d, want 423", rec.Code)
	}
}

func TestTransportKeyOnlyWhileUnlocked(t *testing.T) {
	drive := newDrive(t)
	if rec := drive.do("GET", "/transport-key", ""); rec.Code != http.StatusLocked {
		t.Errorf("/transport-key while Locked = %d, want 423", rec.Code)
	}

	drive.unlock(drive.key.RecoveryPhrase())
	want, err := drive.key.TransportKey()
	if err != nil {
		t.Fatal(err)
	}
	if rec := drive.do("GET", "/transport-key", ""); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), want.PublicKey().Bytes()) {
		t.Errorf("/transport-key while Unlocked = %d, not the derived public key", rec.Code)
	}

	drive.do("POST", "/lock", "")
	if rec := drive.do("GET", "/transport-key", ""); rec.Code != http.StatusLocked {
		t.Errorf("/transport-key after Lock = %d, want 423", rec.Code)
	}
}

func TestUnlockRejectsBadPhrases(t *testing.T) {
	drive := newDrive(t)

	if rec := drive.unlock(keys.NewMasterKey().RecoveryPhrase()); rec.Code != http.StatusUnauthorized {
		t.Errorf("another drive's phrase = %d, want 401", rec.Code)
	}
	drive.clock = drive.clock.Add(time.Hour)
	if rec := drive.unlock("abandon abandon"); rec.Code != http.StatusBadRequest {
		t.Errorf("malformed phrase = %d, want 400", rec.Code)
	}
	if !drive.gateway.isLocked() {
		t.Error("Unlocked by a bad phrase")
	}
}

func TestFailedUnlocksBackOff(t *testing.T) {
	drive := newDrive(t)
	wrong := keys.NewMasterKey().RecoveryPhrase()

	drive.unlock(wrong) // wait is now 1s
	if rec := drive.unlock(drive.key.RecoveryPhrase()); rec.Code != http.StatusTooManyRequests {
		t.Errorf("right phrase during backoff = %d, want 429", rec.Code)
	}
	drive.clock = drive.clock.Add(1100 * time.Millisecond)
	drive.unlock(wrong) // wait is now 2s
	drive.clock = drive.clock.Add(1100 * time.Millisecond)
	if rec := drive.unlock(drive.key.RecoveryPhrase()); rec.Code != http.StatusTooManyRequests {
		t.Errorf("backoff did not double: %d, want 429", rec.Code)
	}
	drive.clock = drive.clock.Add(time.Second)
	if rec := drive.unlock(drive.key.RecoveryPhrase()); rec.Code != http.StatusNoContent {
		t.Errorf("after the wait = %d, want 204", rec.Code)
	}
}

func TestBackoffIsPerCaller(t *testing.T) {
	drive := newDrive(t)
	drive.unlock(keys.NewMasterKey().RecoveryPhrase())

	request := httptest.NewRequest("POST", "/unlock", strings.NewReader(`{"phrase":"`+drive.key.RecoveryPhrase()+`"}`))
	request.RemoteAddr = "100.64.0.2:5555"
	rec := httptest.NewRecorder()
	drive.gateway.Handler().ServeHTTP(rec, request)
	if rec.Code != http.StatusNoContent {
		t.Errorf("a different Device = %d, want 204", rec.Code)
	}
}

func TestUnlockBeforeInit(t *testing.T) {
	gateway := New(nil, nil)
	request := httptest.NewRequest("POST", "/unlock", strings.NewReader(`{"phrase":"x"}`))
	rec := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(rec, request)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("= %d, want 503", rec.Code)
	}
}

// fakeBackend is an in-memory Storage Account that says when it connects
// and disconnects.
type fakeBackend struct {
	storagetest.Backend
	connected chan struct{}
	stopped   chan struct{}
}

func (fake *fakeBackend) Run(ctx context.Context, connected func(storage.Identity)) error {
	connected(storage.Identity{ID: 7, Username: "storage_account"})
	close(fake.connected)
	<-ctx.Done()
	close(fake.stopped)
	return nil
}

func TestConnectsOnUnlockAndDisconnectsOnLock(t *testing.T) {
	drive := newDrive(t)
	fake := &fakeBackend{connected: make(chan struct{}), stopped: make(chan struct{})}
	var madeWith keys.MasterKey
	drive.gateway.newBackend = func(key keys.MasterKey) storage.Backend {
		madeWith = key
		return fake
	}

	if rec := drive.do("GET", "/status", ""); !strings.Contains(rec.Body.String(), `"storage":"disconnected"`) {
		t.Errorf("Locked /status = %s", rec.Body)
	}
	drive.unlock(drive.key.RecoveryPhrase())
	<-fake.connected
	if madeWith != drive.key {
		t.Error("backend not made with the Master Key")
	}
	if rec := drive.do("GET", "/status", ""); !strings.Contains(rec.Body.String(), `"storage":"connected as storage_account"`) ||
		!strings.Contains(rec.Body.String(), `"index":"ready"`) {
		t.Errorf("Unlocked /status = %s", rec.Body)
	}
	if titles := fake.Titles(); len(titles) != 2 {
		t.Errorf("channels %v; want the Content and Journal Channels made on the first Unlock", titles)
	}

	drive.do("POST", "/lock", "")
	<-fake.stopped
	if rec := drive.do("GET", "/status", ""); !strings.Contains(rec.Body.String(), `"storage":"disconnected"`) {
		t.Errorf("after Lock /status = %s", rec.Body)
	}
	if drive.gateway.drive != nil {
		t.Error("Index kept after Lock")
	}
}
