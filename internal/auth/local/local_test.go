package local

import (
	"net/http/httptest"
	"testing"
)

func TestHost(t *testing.T) {
	who := New("me@example.com")
	tests := []struct {
		host string
		ok   bool
	}{
		{"localhost:8080", true},
		{"localhost", true},
		{"127.0.0.1:8080", true},
		{"[::1]:8080", true},
		{"[::1]", true},
		{"evil.example:8080", false},
		{"localhost.evil.example", false},
		{"192.168.1.10:8080", false},
		{"", false},
	}
	for _, test := range tests {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = test.host
		login, err := who(r)
		if (err == nil) != test.ok {
			t.Errorf("%q: err %v, want ok %v", test.host, err, test.ok)
		}
		if test.ok && (login.Email != "me@example.com" || login.Expires.Year() != 9999) {
			t.Errorf("%q: login %+v, want the owner, never expiring", test.host, login)
		}
	}
}
