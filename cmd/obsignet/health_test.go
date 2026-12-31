package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealth(t *testing.T) {
	for _, tc := range []struct {
		status  int
		healthy bool
	}{{http.StatusOK, true}, {http.StatusUnauthorized, true}, {http.StatusServiceUnavailable, false}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status) }))
		_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
		if err := health("0.0.0.0:" + port); (err == nil) != tc.healthy {
			t.Errorf("status %d: health = %v, want healthy %v", tc.status, err, tc.healthy)
		}
		server.Close()
	}
}

func TestHealthNothingListening(t *testing.T) {
	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := listener.Addr().String()
	listener.Close()
	if health(addr) == nil {
		t.Error("health passed with nothing listening")
	}
}
