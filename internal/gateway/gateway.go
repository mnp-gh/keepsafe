// Package gateway is the HTTP surface every Device talks to. A Gateway starts
// Locked: it holds no key and answers 423 to everything except /status.
package gateway

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
)

// Gateway holds the Locked/Unlocked state.
type Gateway struct {
	locked atomic.Bool
}

// New returns a Locked Gateway.
func New() *Gateway {
	gateway := &Gateway{}
	gateway.locked.Store(true)
	return gateway
}

// Handler serves the Gateway's HTTP API.
func (gateway *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", gateway.status)
	mux.HandleFunc("/", gateway.notFound)
	return mux
}

func (gateway *Gateway) state() string {
	if gateway.locked.Load() {
		return "locked"
	}
	return "unlocked"
}

func (gateway *Gateway) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"state": gateway.state()})
}

func (gateway *Gateway) notFound(w http.ResponseWriter, r *http.Request) {
	if gateway.locked.Load() {
		http.Error(w, "locked", http.StatusLocked)
		return
	}
	http.NotFound(w, r)
}
