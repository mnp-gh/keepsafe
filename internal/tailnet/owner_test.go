package tailnet

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequireOwner(t *testing.T) {
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true })

	tests := []struct {
		name  string
		whoIs WhoIs
		want  int
	}{
		{"owner", func(*http.Request) (string, error) { return "me@example.com", nil }, 200},
		{"someone else", func(*http.Request) (string, error) { return "other@example.com", nil }, 403},
		{"tagged device", func(*http.Request) (string, error) { return "tagged-devices", nil }, 403},
		{"failed lookup", func(*http.Request) (string, error) { return "", errors.New("no such peer") }, 403},
	}
	for _, test := range tests {
		reached = false
		rec := httptest.NewRecorder()
		RequireOwner("me@example.com", test.whoIs, next).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != test.want || reached != (test.want == 200) {
			t.Errorf("%s: code %d reached %v, want code %d", test.name, rec.Code, reached, test.want)
		}
	}
}
