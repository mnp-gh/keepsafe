// Package gateway is the HTTP surface every Device talks to. A Gateway starts
// Locked: it holds no key and answers 423 to everything except /status,
// /unlock and /unlock-key.
package gateway

import (
	"context"
	"crypto/hpke"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/mnp-gh/keepsafe/internal/access"
	"github.com/mnp-gh/keepsafe/internal/drive"
	"github.com/mnp-gh/keepsafe/internal/guard"
	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/session"
	"github.com/mnp-gh/keepsafe/internal/storage"
	"github.com/mnp-gh/keepsafe/internal/transport"
)

const (
	firstBackoff = time.Second
	maxBackoff   = 15 * time.Minute
	tidyInterval = 24 * time.Hour
)

// Gateway holds the Locked/Unlocked state and, while Unlocked, the Master Key.
type Gateway struct {
	keyCheck   []byte // nil until `keepsafe init` has run
	unlockKey  func() (hpke.PrivateKey, error)
	newBackend func(keys.MasterKey) storage.Backend
	now        func() time.Time

	mu        sync.Mutex
	key       *guard.Secret  // the Master Key, nil while Locked
	transport []byte         // the transport public key, nil while Locked
	sessions  *session.Store // browser sessions, nil while Locked
	failures  map[string]*failure

	disconnect func()       // ends the Storage Backend connection, nil while Locked
	connection string       // "disconnected", "connecting", "connected as ..." or an error
	drive      *drive.Drive // the opened drive, nil until the Index is rebuilt
	index      string       // "not loaded", "rebuilding", "ready ..." or an error
}

// failure tracks one caller's wrong guesses.
type failure struct {
	count int
	until time.Time
}

// New returns a Locked Gateway. keyCheck is the sealed key check written by
// `keepsafe init`, or nil if the drive has not been initialised. unlockKey
// reads the Unlock Key each time it is needed. newBackend makes the Storage
// Backend connection that is opened on each Unlock.
func New(keyCheck []byte, unlockKey func() (hpke.PrivateKey, error), newBackend func(keys.MasterKey) storage.Backend) *Gateway {
	return &Gateway{
		keyCheck:   keyCheck,
		unlockKey:  unlockKey,
		newBackend: newBackend,
		now:        time.Now,
		failures:   map[string]*failure{},
		connection: "disconnected",
		index:      "not loaded",
	}
}

// Handler serves the Gateway's HTTP API.
func (gateway *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", gateway.status)
	mux.HandleFunc("POST /unlock", gateway.unlock)
	mux.HandleFunc("GET /unlock-key", gateway.unlockPublicKey)
	mux.HandleFunc("POST /lock", gateway.lock)
	mux.HandleFunc("GET /transport-key", gateway.transportKey)
	mux.HandleFunc("POST /session", gateway.openSession)
	mux.HandleFunc("DELETE /session", gateway.endSession)
	mux.HandleFunc("GET /entries/{entry}/versions/{version}", gateway.download)
	mux.HandleFunc("/", gateway.notFound)
	return mux
}

// ControlHandler serves the local control socket, reachable only by the user
// the Gateway runs as. It can Unlock with a plain Recovery Phrase, Lock, and
// show the transport public key.
func (gateway *Gateway) ControlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /unlock", gateway.localUnlock)
	mux.HandleFunc("POST /lock", gateway.lock)
	mux.HandleFunc("GET /transport-key", gateway.transportKey)
	return mux
}

func (gateway *Gateway) isLocked() bool {
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	return gateway.key == nil
}

func (gateway *Gateway) status(w http.ResponseWriter, r *http.Request) {
	gateway.mu.Lock()
	state := map[string]string{"state": "unlocked", "storage": gateway.connection, "index": gateway.index}
	if gateway.key == nil {
		state["state"] = "locked"
	}
	gateway.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(state)
}

// unlock takes the Recovery Phrase wrapped to the Unlock Key, the only form
// it accepts through Cloudflare (ADR-0008).
func (gateway *Gateway) unlock(w http.ResponseWriter, r *http.Request) {
	wrapped, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	unlockKey, err := gateway.unlockKey()
	if err != nil {
		http.Error(w, "cannot read the Unlock Key: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	gateway.unlockWith(w, r, func() (string, error) {
		return transport.UnwrapRecoveryPhrase(unlockKey, wrapped, access.Owner(r).Email)
	})
}

// localUnlock takes the Recovery Phrase as plain text, from `keepsafe unlock`
// over the control socket, which never passes through Cloudflare.
func (gateway *Gateway) localUnlock(w http.ResponseWriter, r *http.Request) {
	phrase, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	gateway.unlockWith(w, r, func() (string, error) { return string(phrase), nil })
}

// unlockWith Unlocks with the phrase phraseFrom gives. A phrase that can't be
// recovered counts as a wrong guess, like a wrong phrase.
func (gateway *Gateway) unlockWith(w http.ResponseWriter, r *http.Request, phraseFrom func() (string, error)) {
	if gateway.keyCheck == nil {
		http.Error(w, "not initialised: run `keepsafe init` first", http.StatusServiceUnavailable)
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

	var key keys.MasterKey
	phrase, err := phraseFrom()
	if err == nil {
		key, err = keys.ParseRecoveryPhrase(phrase)
	}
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
	transportPair, err := key.TransportKey()
	var secret *guard.Secret
	var sessions *session.Store
	if err == nil {
		secret, err = guard.NewSecret(key[:])
	}
	if err == nil {
		if sessions, err = session.New(); err != nil {
			secret.Destroy()
		}
	}
	if err == nil {
		gateway.connect(key)
	}
	key = keys.MasterKey{}
	if err != nil {
		http.Error(w, "cannot Unlock: "+err.Error(), http.StatusInternalServerError)
		return
	}
	delete(gateway.failures, caller)
	gateway.key = secret
	gateway.transport = transportPair.PublicKey().Bytes()
	gateway.sessions = sessions
	w.WriteHeader(http.StatusNoContent)
}

// connect opens the Storage Backend connection for this Unlocked period,
// then the drive. Callers hold mu.
func (gateway *Gateway) connect(key keys.MasterKey) {
	if gateway.newBackend == nil {
		return
	}
	backend := gateway.newBackend(key)
	ctx, cancel := context.WithCancel(context.Background())
	gateway.disconnect = cancel
	gateway.connection = "connecting"
	go func() {
		defer func() { key = keys.MasterKey{} }() // this copy only lives until the drive is open
		err := backend.Run(ctx, func(identity storage.Identity) {
			gateway.setConnection(ctx, "connected as "+identity.Username)
			gateway.openDrive(ctx, backend, key)
			key = keys.MasterKey{}
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("Storage Backend: %v", err)
			gateway.setConnection(ctx, "error: "+err.Error())
		}
	}()
}

// setConnection records the connection state unless this Unlocked period is
// already over.
func (gateway *Gateway) setConnection(ctx context.Context, state string) {
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	if ctx.Err() == nil {
		gateway.connection = state
	}
}

// openDrive rebuilds the Index from Telegram and cleans up after it.
func (gateway *Gateway) openDrive(ctx context.Context, backend storage.Backend, key keys.MasterKey) {
	gateway.setDrive(ctx, "rebuilding", nil)
	opened, err := drive.Open(ctx, backend, key)
	if err != nil {
		log.Printf("Index: %v", err)
		gateway.setDrive(ctx, "error: "+err.Error(), nil)
		return
	}
	state := "ready"
	for _, version := range opened.Damaged {
		log.Printf("Index: Version %s is damaged: a Chunk is missing from Telegram", version.ID)
	}
	if len(opened.Damaged) > 0 {
		state = fmt.Sprintf("ready, %d damaged Versions", len(opened.Damaged))
	}
	gateway.setDrive(ctx, state, opened)
	go gateway.tidyDaily(ctx, opened)
}

// tidyDaily Expires and Purges what is due: at once, to catch up on the time
// spent Locked, and then once a day until this Unlocked period ends.
func (gateway *Gateway) tidyDaily(ctx context.Context, opened *drive.Drive) {
	for {
		if err := opened.Tidy(ctx, gateway.now()); err != nil && ctx.Err() == nil {
			log.Printf("Tidy: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(tidyInterval):
		}
	}
}

func (gateway *Gateway) setDrive(ctx context.Context, state string, opened *drive.Drive) {
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	if ctx.Err() == nil {
		gateway.index, gateway.drive = state, opened
	}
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

// Lock zeroes the Master Key and ends every session. It is safe to call when already Locked.
func (gateway *Gateway) Lock() {
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	if gateway.key != nil {
		gateway.key.Destroy()
		gateway.key = nil
	}
	gateway.transport = nil
	if gateway.sessions != nil {
		gateway.sessions.Destroy() // every Session Secret is wiped
		gateway.sessions = nil
	}
	if gateway.disconnect != nil {
		gateway.disconnect()
		gateway.disconnect = nil
	}
	gateway.connection = "disconnected"
	gateway.drive = nil
	gateway.index = "not loaded"
}

// unlockPublicKey serves the Unlock Key's public half, which browsers wrap
// the Recovery Phrase to. It is read from disk on every request, so
// `keepsafe unlock-key rotate` takes effect at once.
func (gateway *Gateway) unlockPublicKey(w http.ResponseWriter, r *http.Request) {
	unlockKey, err := gateway.unlockKey()
	if err != nil {
		http.Error(w, "cannot read the Unlock Key: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write(unlockKey.PublicKey().Bytes())
}

// transportKey serves the raw transport public key that browsers wrap their
// Session Secret to (ADR-0006).
func (gateway *Gateway) transportKey(w http.ResponseWriter, r *http.Request) {
	gateway.mu.Lock()
	transport := gateway.transport
	gateway.mu.Unlock()
	if transport == nil {
		http.Error(w, "locked", http.StatusLocked)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write(transport)
}

func (gateway *Gateway) notFound(w http.ResponseWriter, r *http.Request) {
	if gateway.isLocked() {
		http.Error(w, "locked", http.StatusLocked)
		return
	}
	http.NotFound(w, r)
}
