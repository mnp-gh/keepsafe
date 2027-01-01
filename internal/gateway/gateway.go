// Package gateway is the HTTP surface every Device talks to. It holds no
// state and no keys: each handler group asks the Vault, through the small
// interface it needs, and turns the answer into HTTP. While Locked it
// answers 423 to everything except /status, /unlock, /unlock-key, /identity
// and the web app's files. Only the Owner reaches most routes; Guests of a
// Compartment reach the few that #109's Compartment files build on, and
// anyone else Access lets in gets only the app, /status and /identity
// (ADR-0010).
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"obsignet/internal/auth"
	"obsignet/internal/vault"
)

// Locking is what the unlock handlers need: the Locked/Unlocked state and
// the keys a Locked browser fetches.
type Locking interface {
	Status() vault.Status
	// FinishGoogle ends adding a Google Drive account, from Google's
	// redirect (#431).
	FinishGoogle(ctx context.Context, state, code string) (string, error)
	UnlockWrapped(wrapped []byte, identity, caller string) error
	Unlock(phrase []byte, caller string) error
	UnlockPublicKey() ([]byte, error)
	TransportPublicKey() ([]byte, error)
	Lock()
	UnlockPasskey() ([]byte, error)
	SetUnlockPasskey(request vault.Request) ([]byte, error)
	RemoveUnlockPasskey(request vault.Request) ([]byte, error)
	NewKeyB(request vault.Request) ([]byte, error)
	ConfirmKeyB(request vault.Request) ([]byte, error)
	NewKeyBLocal() (string, error)
	ConfirmKeyBLocal(words map[int]string) error
	NewKeyC(request vault.Request) ([]byte, error)
	ConfirmKeyC(request vault.Request) ([]byte, error)
	OpenSecure(request vault.Request) ([]byte, error)
	SecureKeys(request vault.Request) ([]byte, error)
	CloseSecure(request vault.Request) ([]byte, error)
	NewKeyCLocal() (string, error)
	ConfirmKeyCLocal(words map[int]string) error
	OpenSecureLocal(phrase []byte, caller string) error
	CloseSecureLocal()
}

// Sessions is what the session handlers need.
type Sessions interface {
	OpenSession(wrapped []byte, email string, owner bool, expires time.Time) (string, error)
	EndSession(id, identity string)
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
// behind auth.RequireLogin.
func Handler(v Vault, app fs.FS) http.Handler {
	locking, sessions, files, uploads := lockingHandlers{v}, sessionHandlers{v}, fileHandlers{v}, uploadHandlers{v, &budget{}}
	mux := http.NewServeMux()
	owner := func(pattern string, handler http.HandlerFunc) { mux.HandleFunc(pattern, onlyOwner(handler)) }
	guests := func(pattern string, handler http.HandlerFunc) { mux.HandleFunc(pattern, onlyGuests(v, handler)) }
	mux.HandleFunc("GET /status", locking.status)
	mux.HandleFunc("GET /identity", identity(v))
	owner("POST /unlock", locking.unlock)
	owner("GET /unlock-key", locking.unlockPublicKey)
	owner("POST /lock", locking.lock)
	// The passkey-sealed Recovery Phrase (ADR-0013): read while Locked,
	// changed only from an Unlocked session.
	owner("GET /unlock-passkey", locking.unlockPasskey)
	owner("PUT /unlock-passkey", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.SetUnlockPasskey(q) }))
	owner("DELETE /unlock-passkey", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.RemoveUnlockPasskey(q) }))
	// Master Key B for a drive not yet migrated (#265).
	owner("POST /key-b", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.NewKeyB(q) }))
	owner("POST /key-b/confirm", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.ConfirmKeyB(q) }))
	// Master Key C and the secure Compartments it opens (#299).
	owner("POST /key-c", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.NewKeyC(q) }))
	owner("POST /key-c/confirm", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.ConfirmKeyC(q) }))
	owner("POST /secure/open", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.OpenSecure(q) }))
	guests("POST /secure/keys", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.SecureKeys(q) }))
	owner("POST /secure/close", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.CloseSecure(q) }))
	owner("GET /oauth/google", locking.google)
	guests("GET /transport-key", locking.transportKey)
	guests("POST /session", sessions.open)
	guests("DELETE /session", sessions.end)
	fileRoutes := func(handle func(string, http.HandlerFunc)) {
		handle("GET /entries/{entry}/versions/{version}", files.download)
		handle("GET /entries/{entry}/versions/{version}/thumbnail", files.thumbnail)
		handle("POST /uploads", uploads.create)
		handle("HEAD /uploads/{upload}", uploads.offset)
		handle("PATCH /uploads/{upload}", uploads.part)
		handle("DELETE /uploads/{upload}", uploads.cancel)
		entryRoutes(handle, v)
	}
	fileRoutes(owner)
	// The same routes inside a Compartment; the Vault checks the caller is
	// one of its Guests, and what a Guest may change.
	fileRoutes(func(pattern string, handler http.HandlerFunc) {
		method, path, _ := strings.Cut(pattern, " ")
		guests(method+" /compartments/{id}"+path, handler)
	})
	compartmentRoutes(owner, guests, v)
	mux.HandleFunc("/", appFiles(app, onlyOwner(locking.notFound)))
	return mux
}

// onlyOwner lets only the Owner reach next; anyone else gets 403.
func onlyOwner(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.IsOwner(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// onlyGuests lets the Owner and the Guests of any Compartment reach next;
// anyone else gets 403. While Locked nobody is a Guest.
func onlyGuests(v Compartments, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.IsOwner(r) && !v.IsGuest(auth.Verified(r).Email) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// identity answers the caller's verified Access email, which the browser
// binds when it wraps the Session Secret or the Recovery Phrase, and their
// role: "owner", "guest", or "none" for anyone else, as is everyone but the
// Owner while Locked.
func identity(v Compartments) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		email, role := auth.Verified(r).Email, "none"
		switch {
		case auth.IsOwner(r):
			role = "owner"
		case v.IsGuest(email):
			role = "guest"
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(map[string]string{"email": email, "role": role})
	}
}

// appCSP keeps any script but the app's own from running beside the Session
// Secret. blob: images and media are thumbnails and camera captures the page
// made itself from decrypted bytes.
const appCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; img-src 'self' blob:; media-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// apiCSP is for every other response: nothing the API returns should ever
// run or be framed.
const apiCSP = "default-src 'none'; frame-ancestors 'none'"

// WithHeaders sets the security headers on every response, the app's
// files, the API and the login checks' refusals alike (#205). appFiles
// replaces the CSP with appCSP. HSTS is left to Cloudflare.
func WithHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", apiCSP)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		// The camera records sound too; nothing else is used.
		header.Set("Permissions-Policy", "camera=(self), microphone=(self), geolocation=(), payment=(), usb=(), serial=(), bluetooth=(), midi=(), display-capture=()")
		header.Set("Cross-Origin-Opener-Policy", "same-origin")
		header.Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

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
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}
}

// ControlHandler serves the local control socket, reachable only by the user
// the Gateway runs as. It can Unlock with a plain Recovery Phrase, Lock, show
// the transport public key, add Master Keys B and C, and open or close the
// secure Compartments.
func ControlHandler(v Locking) http.Handler {
	locking := lockingHandlers{v}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /unlock", locking.localUnlock)
	mux.HandleFunc("POST /lock", locking.lock)
	mux.HandleFunc("GET /transport-key", locking.transportKey)
	mux.HandleFunc("POST /key-b", locking.newKeyB)
	mux.HandleFunc("POST /key-b/confirm", locking.confirmKeyB)
	mux.HandleFunc("POST /key-c", locking.newKeyC)
	mux.HandleFunc("POST /key-c/confirm", locking.confirmKeyC)
	mux.HandleFunc("POST /secure/open", locking.openSecure)
	mux.HandleFunc("POST /secure/close", locking.closeSecure)
	return mux
}

type lockingHandlers struct{ vault Locking }

// status answers the Gateway's state; only the Owner also sees the Storage
// Backend, Index and Mirror, which name accounts and carry raw errors (#202).
func (h lockingHandlers) status(w http.ResponseWriter, r *http.Request) {
	status := h.vault.Status()
	state := map[string]any{"state": "unlocked", "phrases": status.Phrases}
	if status.Locked {
		state["state"] = "locked"
	}
	if auth.IsOwner(r) {
		state["storage"], state["index"], state["mirror"], state["stuck"] = status.Storage, status.Index, status.Mirror, status.Stuck
		if !status.Locked {
			state["staging"] = map[string]any{"files": status.Staged.Versions, "bytes": status.Staged.Bytes, "cap": status.Staged.Cap}
		}
		if status.Reseal != "" {
			state["reseal"] = status.Reseal
		}
		if status.Secure != "" {
			state["secure"] = status.Secure
		}
		if building := status.Building; building.Step != "" {
			state["building"] = map[string]any{"step": building.Step, "done": building.Done, "total": building.Total}
		}
		if len(status.Accounts) > 0 {
			var listed []map[string]any
			for _, account := range status.Accounts {
				each := map[string]any{"id": account.ID, "journal": account.Journal, "room": account.Room, "state": account.State}
				if account.Removed {
					each["removed"] = true
				}
				if account.Email != "" {
					each["email"] = account.Email // which Google account it is (#452)
				}
				if account.Name != "" {
					each["name"] = account.Name // (#457)
				}
				if account.Limit > 0 {
					each["limit"] = account.Limit // room is already cut to it (#443)
				}
				if status.Held != nil {
					each["used"] = status.Held[account.ID] // what Obsignet keeps there (#439)
				}
				if waits, ok := status.Waits[account.ID]; ok && waits.Count > 0 {
					each["waits"] = map[string]any{"count": waits.Count, "last_seconds": int(waits.Last.Seconds()), "at": waits.At.UnixMilli()} // slow-downs asked for (#474)
				}
				if account.Draining {
					each["draining"] = true
					if status.Held != nil {
						each["left"] = status.Held[account.ID]
					}
				}
				listed = append(listed, each)
			}
			state["accounts"], state["protected_room"] = listed, status.ProtectedRoom
			if status.Held != nil {
				state["files_bytes"] = status.Bytes // the files before coding, beside what the accounts hold
			}
		}
		if status.AddGoogle {
			state["add_google"] = true
		}
		if moving := status.Moving; moving != nil {
			each := map[string]any{"journal": moving.JournalOn, "compartments": map[string]int{"on": moving.CompartmentsOn, "total": moving.Compartments}}
			if moving.Files > 0 {
				each["files"] = map[string]int{"moved": moving.FilesMoved, "total": moving.Files}
			}
			state["moving"] = each // what is still to move onto the accounts (#445)
		}
		if status.LessProtected != nil {
			state["less_protected"] = *status.LessProtected
		}
		if status.Counting {
			state["counting"] = true // the repair passes' figures still to come (#461)
		}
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
	h.unlocked(w, h.vault.UnlockWrapped(wrapped, auth.Verified(r).Email, caller(r)))
}

// localUnlock takes the Recovery Phrase as plain text, from `obsignet unlock`
// over the control socket, which never passes through the reverse proxy.
func (h lockingHandlers) localUnlock(w http.ResponseWriter, r *http.Request) {
	phrase, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	h.unlocked(w, h.vault.Unlock(phrase, caller(r)))
	clear(phrase)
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

// newKeyB answers a new phrase B as plain text, for `obsignet migrate` over
// the control socket.
func (h lockingHandlers) newKeyB(w http.ResponseWriter, r *http.Request) {
	phrase, err := h.vault.NewKeyBLocal()
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, phrase)
}

// confirmKeyB takes the words of phrase B typed back at `obsignet migrate`,
// as JSON by position.
func (h lockingHandlers) confirmKeyB(w http.ResponseWriter, r *http.Request) {
	h.confirmWords(w, r, h.vault.ConfirmKeyBLocal)
}

// newKeyC answers a new phrase C, C1 and C2 one per line, as plain text,
// for `obsignet key-c` over the control socket.
func (h lockingHandlers) newKeyC(w http.ResponseWriter, r *http.Request) {
	phrase, err := h.vault.NewKeyCLocal()
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, phrase)
}

// confirmKeyC takes the words of phrase C typed back at `obsignet key-c`.
func (h lockingHandlers) confirmKeyC(w http.ResponseWriter, r *http.Request) {
	h.confirmWords(w, r, h.vault.ConfirmKeyCLocal)
}

// confirmWords reads words typed back, as JSON by position, for confirm.
func (h lockingHandlers) confirmWords(w http.ResponseWriter, r *http.Request, confirm func(map[int]string) error) {
	var words map[int]string
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&words); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := confirm(words); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// openSecure takes phrase C as plain text, from `obsignet open-secure`.
func (h lockingHandlers) openSecure(w http.ResponseWriter, r *http.Request) {
	phrase, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	err = h.vault.OpenSecureLocal(phrase, caller(r))
	clear(phrase)
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h lockingHandlers) closeSecure(w http.ResponseWriter, r *http.Request) {
	h.vault.CloseSecureLocal()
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

// unlockPasskey serves the passkey-sealed Recovery Phrase, or 404.
func (h lockingHandlers) unlockPasskey(w http.ResponseWriter, r *http.Request) {
	record, err := h.vault.UnlockPasskey()
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(record)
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

// google is where Google sends the browser back after signing in to add a
// Google Drive account (#431). It adds it, then sends the browser on to the
// app, which says how it went.
func (h lockingHandlers) google(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	var outcome string
	if refused := query.Get("error"); refused != "" {
		outcome = "account-error=" + url.QueryEscape("Google: "+refused)
	} else if id, err := h.vault.FinishGoogle(r.Context(), query.Get("state"), query.Get("code")); err != nil {
		outcome = "account-error=" + url.QueryEscape(err.Error())
	} else {
		outcome = "account-added=" + url.QueryEscape(id)
	}
	http.Redirect(w, r, "/#"+outcome, http.StatusSeeOther)
}
