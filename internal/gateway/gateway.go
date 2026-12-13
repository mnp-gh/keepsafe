// Package gateway is the HTTP surface every Device talks to. A Gateway starts
// Locked: it holds no key and answers 423 to everything except /status and
// /unlock.
package gateway

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/mnp-gh/keepsafe/internal/guard"
	"github.com/mnp-gh/keepsafe/internal/keys"
)

const (
	firstBackoff = time.Second
	maxBackoff   = 15 * time.Minute
)

// Gateway holds the Locked/Unlocked state and, while Unlocked, the Master Key.
type Gateway struct {
	keyCheck []byte // nil until `keepsafe init` has run
	now      func() time.Time

	mu       sync.Mutex
	key      *guard.Secret // the Master Key, nil while Locked
	failures map[string]*failure
}

// failure tracks one caller's wrong guesses.
type failure struct {
	count int
	until time.Time
}

// New returns a Locked Gateway. keyCheck is the sealed key check written by
// `keepsafe init`, or nil if the drive has not been initialised.
func New(keyCheck []byte) *Gateway {
	return &Gateway{keyCheck: keyCheck, now: time.Now, failures: map[string]*failure{}}
}

// Handler serves the Gateway's HTTP API.
func (gateway *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", gateway.status)
	mux.HandleFunc("POST /unlock", gateway.unlock)
	mux.HandleFunc("POST /lock", gateway.lock)
	mux.HandleFunc("/", gateway.notFound)
	return mux
}

// ControlHandler serves the local control socket, reachable only by the user
// the Gateway runs as. It can only Lock.
func (gateway *Gateway) ControlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /lock", gateway.lock)
	return mux
}

func (gateway *Gateway) isLocked() bool {
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	return gateway.key == nil
}

func (gateway *Gateway) status(w http.ResponseWriter, r *http.Request) {
	state := "unlocked"
	if gateway.isLocked() {
		state = "locked"
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"state": state})
}

func (gateway *Gateway) unlock(w http.ResponseWriter, r *http.Request) {
	if gateway.keyCheck == nil {
		http.Error(w, "not initialised: run `keepsafe init` first", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Phrase string `json:"phrase"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	caller, _, _ := net.SplitHostPort(r.RemoteAddr)
	gateway.mu.Lock()
	defer gateway.mu.Unlock()

	if gateway.key != nil {
		http.Error(w, "already unlocked", http.StatusConflict)
		return
	}
	if wait := gateway.waitFor(caller); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Error(w, "too many failed attempts", http.StatusTooManyRequests)
		return
	}

	key, err := keys.ParseRecoveryPhrase(body.Phrase)
	if err == nil {
		err = keys.VerifyKeyCheck(key, gateway.keyCheck)
	}
	if err != nil {
		gateway.fail(caller)
		status := http.StatusUnauthorized
		if !errors.Is(err, keys.ErrWrongKey) {
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}
	secret, err := guard.NewSecret(key[:])
	key = keys.MasterKey{}
	if err != nil {
		http.Error(w, "cannot pin the key in memory: "+err.Error(), http.StatusInternalServerError)
		return
	}
	delete(gateway.failures, caller)
	gateway.key = secret
	w.WriteHeader(http.StatusNoContent)
}

// waitFor says how long caller must wait before guessing again. Callers hold mu.
func (gateway *Gateway) waitFor(caller string) time.Duration {
	if f := gateway.failures[caller]; f != nil {
		return f.until.Sub(gateway.now())
	}
	return 0
}

// fail doubles caller's wait after each wrong guess. Callers hold mu.
func (gateway *Gateway) fail(caller string) {
	f := gateway.failures[caller]
	if f == nil {
		f = &failure{}
		gateway.failures[caller] = f
	}
	wait := maxBackoff
	if f.count < 30 {
		wait = min(firstBackoff<<f.count, maxBackoff)
	}
	f.count++
	f.until = gateway.now().Add(wait)
}

func (gateway *Gateway) lock(w http.ResponseWriter, r *http.Request) {
	gateway.Lock()
	w.WriteHeader(http.StatusNoContent)
}

// Lock zeroes the Master Key. It is safe to call when already Locked.
func (gateway *Gateway) Lock() {
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	if gateway.key != nil {
		gateway.key.Destroy()
		gateway.key = nil
	}
}

func (gateway *Gateway) notFound(w http.ResponseWriter, r *http.Request) {
	if gateway.isLocked() {
		http.Error(w, "locked", http.StatusLocked)
		return
	}
	http.NotFound(w, r)
}
