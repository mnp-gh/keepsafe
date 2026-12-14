package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const owner = "me@example.com"

func TestRequireOwner(t *testing.T) {
	reached, seen := false, Login{}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached, seen = true, Owner(r) })

	tests := []struct {
		name string
		who  Identity
		want int
	}{
		{"owner", func(*http.Request) (Login, error) { return Login{Email: owner}, nil }, 200},
		{"owner, different case", func(*http.Request) (Login, error) { return Login{Email: "Me@Example.com"}, nil }, 200},
		{"someone else", func(*http.Request) (Login, error) { return Login{Email: "other@example.com"}, nil }, 403},
		{"failed check", func(*http.Request) (Login, error) { return Login{}, errors.New("bad token") }, 403},
	}
	for _, test := range tests {
		reached = false
		rec := httptest.NewRecorder()
		RequireOwner(owner, test.who, next).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != test.want || reached != (test.want == 200) {
			t.Errorf("%s: code %d reached %v, want code %d", test.name, rec.Code, reached, test.want)
		}
	}
	if seen.Email != "Me@Example.com" {
		t.Errorf("Owner = %q, want the email as the provider gave it", seen.Email)
	}
}

func TestProtectCSRF(t *testing.T) {
	reached := 0
	// The test's identity provider reads the Login's expiry from a header, so
	// requests can come from different provider sessions.
	who := func(r *http.Request) (Login, error) {
		expires, err := time.Parse(time.RFC3339, r.Header.Get("Test-Expires"))
		return Login{Email: owner, Expires: expires}, err
	}
	handler := RequireOwner(owner, who, ProtectCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached++ })))
	do := func(method, path, session, csrf string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Test-Expires", session)
		if csrf != "" {
			r.Header.Set(CSRFHeader, csrf)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	sessionA, sessionB := "2030-01-01T00:00:00Z", "2030-01-02T00:00:00Z"

	token := do("GET", "/csrf-token", sessionA, "").Body.String()
	if token == "" || reached != 0 {
		t.Fatalf("token %q, handler reached %d times", token, reached)
	}
	if do("GET", "/status", sessionA, "").Code != 200 {
		t.Error("GET needs no token")
	}
	if do("POST", "/unlock", sessionA, token).Code != 200 {
		t.Error("POST with the right token was refused")
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"no token":                do("POST", "/unlock", sessionA, ""),
		"wrong token":             do("POST", "/unlock", sessionA, "nope"),
		"another session's token": do("POST", "/unlock", sessionB, token),
		"DELETE without a token":  do("DELETE", "/x", sessionA, ""),
	} {
		if rec.Code != 403 {
			t.Errorf("%s: code %d, want 403", name, rec.Code)
		}
	}
	if reached != 2 {
		t.Errorf("handler reached %d times, want 2", reached)
	}
}
