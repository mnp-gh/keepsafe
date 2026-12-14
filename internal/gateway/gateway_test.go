package gateway

import (
	"bytes"
	"context"
	"crypto/hpke"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mnp-gh/keepsafe/internal/access"
	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/storage"
	"github.com/mnp-gh/keepsafe/internal/storage/storagetest"
	"github.com/mnp-gh/keepsafe/internal/transport"
)

// owner is the Access login every test request comes from.
const owner = "Owner@Example.com"

type testDrive struct {
	gateway   *Gateway
	key       keys.MasterKey
	unlockKey hpke.PrivateKey
	clock     time.Time
	caller    string // the RemoteAddr requests come from
}

func newDrive(t *testing.T) *testDrive {
	t.Helper()
	key := keys.NewMasterKey()
	keyCheck, err := keys.SealKeyCheck(key)
	if err != nil {
		t.Fatal(err)
	}
	unlockKey, err := keys.NewUnlockKey()
	if err != nil {
		t.Fatal(err)
	}
	drive := &testDrive{key: key, unlockKey: unlockKey, clock: time.Unix(1_000_000, 0), caller: "100.64.0.1:5555"}
	drive.gateway = New(keyCheck, func() (hpke.PrivateKey, error) { return drive.unlockKey, nil }, nil)
	drive.gateway.now = func() time.Time { return drive.clock }
	return drive
}

func (drive *testDrive) do(method, path, body string) *httptest.ResponseRecorder {
	return drive.serve(httptest.NewRequest(method, path, strings.NewReader(body)))
}

// serve passes request through RequireOwner as the Owner, whose Access
// session lasts another hour.
func (drive *testDrive) serve(request *http.Request) *httptest.ResponseRecorder {
	request.RemoteAddr = drive.caller
	rec := httptest.NewRecorder()
	who := func(*http.Request) (access.Login, error) {
		return access.Login{Email: owner, Expires: time.Now().Add(time.Hour)}, nil
	}
	access.RequireOwner(owner, who, drive.gateway.Handler()).ServeHTTP(rec, request)
	return rec
}

// unlock sends phrase as a browser does: wrapped to the Unlock Key for the
// Owner's Access identity.
func (drive *testDrive) unlock(phrase string) *httptest.ResponseRecorder {
	return drive.unlockAs(owner, phrase)
}

func (drive *testDrive) unlockAs(identity, phrase string) *httptest.ResponseRecorder {
	wrapped, err := transport.WrapRecoveryPhrase(drive.unlockKey.PublicKey().Bytes(), phrase, identity)
	if err != nil {
		panic(err)
	}
	return drive.do("POST", "/unlock", string(wrapped))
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

	drive.caller = "100.64.0.2:5555"
	if rec := drive.unlock(drive.key.RecoveryPhrase()); rec.Code != http.StatusNoContent {
		t.Errorf("a different Device = %d, want 204", rec.Code)
	}
}

func TestUnlockBeforeInit(t *testing.T) {
	gateway := New(nil, func() (hpke.PrivateKey, error) { return nil, os.ErrNotExist }, nil)
	request := httptest.NewRequest("POST", "/unlock", strings.NewReader("x"))
	rec := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(rec, request)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("= %d, want 503", rec.Code)
	}
}

func TestUnlockAcceptsOnlyAWrappedPhrase(t *testing.T) {
	drive := newDrive(t)
	if rec := drive.do("POST", "/unlock", drive.key.RecoveryPhrase()); rec.Code != http.StatusBadRequest {
		t.Errorf("plain phrase = %d, want 400", rec.Code)
	}
	drive.clock = drive.clock.Add(time.Hour)
	if rec := drive.unlockAs("someone@example.com", drive.key.RecoveryPhrase()); rec.Code != http.StatusBadRequest {
		t.Errorf("wrong identity = %d, want 400", rec.Code)
	}
	drive.clock = drive.clock.Add(time.Hour)
	if !drive.gateway.isLocked() {
		t.Error("Unlocked without a wrapped phrase")
	}
	if rec := drive.unlock(drive.key.RecoveryPhrase()); rec.Code != http.StatusNoContent {
		t.Errorf("wrapped phrase = %d, want 204", rec.Code)
	}
}

func TestUnlockKeyServedWhileLockedAndRotatesAtOnce(t *testing.T) {
	drive := newDrive(t)
	if rec := drive.do("GET", "/unlock-key", ""); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), drive.unlockKey.PublicKey().Bytes()) {
		t.Fatalf("/unlock-key while Locked = %d, not the Unlock Key", rec.Code)
	}

	old := drive.unlockKey.PublicKey().Bytes()
	drive.unlockKey, _ = keys.NewUnlockKey() // what `keepsafe unlock-key rotate` does on disk
	if rec := drive.do("GET", "/unlock-key", ""); bytes.Equal(rec.Body.Bytes(), old) {
		t.Error("/unlock-key still serves the replaced key")
	}
	if rec := drive.unlock(drive.key.RecoveryPhrase()); rec.Code != http.StatusNoContent {
		t.Errorf("unlock with the new key = %d, want 204", rec.Code)
	}
}

func TestLocalUnlockTakesAPlainPhrase(t *testing.T) {
	drive := newDrive(t)
	request := httptest.NewRequest("POST", "/unlock", strings.NewReader(drive.key.RecoveryPhrase()))
	rec := httptest.NewRecorder()
	drive.gateway.ControlHandler().ServeHTTP(rec, request)
	if rec.Code != http.StatusNoContent || drive.gateway.isLocked() {
		t.Errorf("control socket unlock = %d %s", rec.Code, rec.Body)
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
