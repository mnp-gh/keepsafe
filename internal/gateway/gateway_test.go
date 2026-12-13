package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func get(handler http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func TestStartsLocked(t *testing.T) {
	handler := New().Handler()

	if rec := get(handler, "/status"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"locked"`) {
		t.Errorf("/status = %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/", "/files", "/anything/else"} {
		if rec := get(handler, path); rec.Code != http.StatusLocked {
			t.Errorf("%s while Locked = %d, want 423", path, rec.Code)
		}
	}
}

func TestStatusReportsUnlocked(t *testing.T) {
	gateway := New()
	gateway.locked.Store(false)

	if rec := get(gateway.Handler(), "/status"); !strings.Contains(rec.Body.String(), `"unlocked"`) {
		t.Errorf("/status = %s", rec.Body)
	}
	if rec := get(gateway.Handler(), "/files"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown path while Unlocked = %d, want 404", rec.Code)
	}
}
