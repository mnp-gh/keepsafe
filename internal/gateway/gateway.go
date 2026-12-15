// Package gateway is the HTTP surface every Device talks to. It holds no
// state and no keys: each handler group asks the Vault, through the small
// interface it needs, and turns the answer into HTTP. While Locked it
// answers 423 to everything except /status, /unlock, /unlock-key, /identity
// and the web app's files.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"keepsafe/internal/auth"
	"keepsafe/internal/vault"
)

// Locking is what the unlock handlers need: the Locked/Unlocked state and
// the keys a Locked browser fetches.
type Locking interface {
	Status() vault.Status
	UnlockWrapped(wrapped []byte, identity, caller string) error
	Unlock(phrase, caller string) error
	UnlockPublicKey() ([]byte, error)
	TransportPublicKey() ([]byte, error)
	Lock()
}

// Sessions is what the session handlers need.
type Sessions interface {
	OpenSession(wrapped []byte, email string, expires time.Time) (string, error)
	EndSession(id string)
}

// Files is what the file handlers need.
type Files interface {
	Download(ctx context.Context, request vault.DownloadRequest) (vault.Download, error)
	Thumbnail(ctx context.Context, request vault.DownloadRequest) ([]byte, error)
}

// Vault is everything the Gateway asks of; *vault.Vault implements it.
type Vault interface {
	Locking
	Sessions
	Files
	Uploads
	Entries
	Compartments
}

// Handler serves the Gateway's HTTP API and the web app's files, app. Put it
// behind auth.RequireOwner.
func Handler(v Vault, app fs.FS) http.Handler {
	locking, sessions, files, uploads := lockingHandlers{v}, sessionHandlers{v}, fileHandlers{v}, uploadHandlers{v}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", locking.status)
	mux.HandleFunc("POST /unlock", locking.unlock)
	mux.HandleFunc("GET /unlock-key", locking.unlockPublicKey)
	mux.HandleFunc("POST /lock", locking.lock)
	mux.HandleFunc("GET /transport-key", locking.transportKey)
	mux.HandleFunc("GET /identity", identity)
	mux.HandleFunc("POST /session", sessions.open)
	mux.HandleFunc("DELETE /session", sessions.end)
	mux.HandleFunc("GET /entries/{entry}/versions/{version}", files.download)
	mux.HandleFunc("GET /entries/{entry}/versions/{version}/thumbnail", files.thumbnail)
	mux.HandleFunc("POST /uploads", uploads.create)
	mux.HandleFunc("HEAD /uploads/{upload}", uploads.offset)
	mux.HandleFunc("PATCH /uploads/{upload}", uploads.part)
	entryRoutes(mux, v)
	compartmentRoutes(mux, v)
	mux.HandleFunc("/", appFiles(app, locking.notFound))
	return mux
}

// identity answers the Owner's verified Access email, which the browser
// binds when it wraps the Session Secret or the Recovery Phrase.
func identity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	io.WriteString(w, auth.Owner(r).Email)
}

// appCSP keeps any script but the app's own from running beside the Session
// Secret. blob: images and media are thumbnails and camera captures the page
// made itself from decrypted bytes.
const appCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; img-src 'self' blob:; media-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'"

// appFiles serves a GET for a file in app, Locked or not, and passes
// anything else to next. Vite names /assets/ files by their content, so
// they never change; every other file is checked on each load.
func appFiles(app fs.FS, next http.HandlerFunc) http.HandlerFunc {
	files := http.FileServerFS(app)
	return func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		info, err := fs.Stat(app, name)
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || err != nil || info.IsDir() {
			next(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", appCSP)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}
}

// ControlHandler serves the local control socket, reachable only by the user
// the Gateway runs as. It can Unlock with a plain Recovery Phrase, Lock, and
// show the transport public key.
func ControlHandler(v Locking) http.Handler {
	locking := lockingHandlers{v}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /unlock", locking.localUnlock)
	mux.HandleFunc("POST /lock", locking.lock)
	mux.HandleFunc("GET /transport-key", locking.transportKey)
	return mux
}

type lockingHandlers struct{ vault Locking }

func (h lockingHandlers) status(w http.ResponseWriter, r *http.Request) {
	status := h.vault.Status()
	state := map[string]string{"state": "unlocked", "storage": status.Storage, "index": status.Index, "mirror": status.Mirror}
	if status.Locked {
		state["state"] = "locked"
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(state)
}

// unlock takes the Recovery Phrase wrapped to the Unlock Key, the only form
// it accepts through the reverse proxy (ADR-0008).
func (h lockingHandlers) unlock(w http.ResponseWriter, r *http.Request) {
	wrapped, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	h.unlocked(w, h.vault.UnlockWrapped(wrapped, auth.Owner(r).Email, caller(r)))
}

// localUnlock takes the Recovery Phrase as plain text, from `keepsafe unlock`
// over the control socket, which never passes through the reverse proxy.
func (h lockingHandlers) localUnlock(w http.ResponseWriter, r *http.Request) {
	phrase, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	h.unlocked(w, h.vault.Unlock(string(phrase), caller(r)))
}

// unlocked answers an Unlock attempt.
func (h lockingHandlers) unlocked(w http.ResponseWriter, err error) {
	var tooMany *vault.TooManyAttempts
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.As(err, &tooMany):
		w.Header().Set("Retry-After", strconv.Itoa(int(tooMany.Wait.Seconds())+1))
		http.Error(w, err.Error(), http.StatusTooManyRequests)
	case errors.Is(err, vault.ErrWrongPhrase):
		http.Error(w, err.Error(), http.StatusUnauthorized)
	case errors.Is(err, vault.ErrMalformedPhrase):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, vault.ErrAlreadyUnlocked):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, vault.ErrNotInitialised), errors.Is(err, vault.ErrNoUnlockKey):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// caller names who is guessing, for the Vault's backoff.
func caller(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func (h lockingHandlers) lock(w http.ResponseWriter, r *http.Request) {
	h.vault.Lock()
	w.WriteHeader(http.StatusNoContent)
}

// unlockPublicKey serves the Unlock Key's public half, raw.
func (h lockingHandlers) unlockPublicKey(w http.ResponseWriter, r *http.Request) {
	key, err := h.vault.UnlockPublicKey()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write(key)
}

// transportKey serves the transport public key, raw.
func (h lockingHandlers) transportKey(w http.ResponseWriter, r *http.Request) {
	key, err := h.vault.TransportPublicKey()
	if err != nil {
		http.Error(w, "locked", http.StatusLocked)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write(key)
}

func (h lockingHandlers) notFound(w http.ResponseWriter, r *http.Request) {
	if h.vault.Status().Locked {
		http.Error(w, "locked", http.StatusLocked)
		return
	}
	http.NotFound(w, r)
}
