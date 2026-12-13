package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mnp-gh/keepsafe/internal/keys"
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
	drive := &testDrive{gateway: New(keyCheck), key: key, clock: time.Unix(1_000_000, 0)}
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

	held := drive.gateway.key
	if rec := drive.do("POST", "/lock", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("lock = %d", rec.Code)
	}
	if *held != (keys.MasterKey{}) {
		t.Error("Master Key not zeroed on Lock")
	}
	if rec := drive.do("GET", "/files", ""); rec.Code != http.StatusLocked {
		t.Errorf("after Lock = %d, want 423", rec.Code)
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
	gateway := New(nil)
	request := httptest.NewRequest("POST", "/unlock", strings.NewReader(`{"phrase":"x"}`))
	rec := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(rec, request)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("= %d, want 503", rec.Code)
	}
}
