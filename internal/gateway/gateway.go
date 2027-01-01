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
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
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
	UnlockPublicKey() ([]byte, error)
	TransportPublicKey() ([]byte, error)
	Lock()
	UnlockPasskey() ([]byte, error)
	SetUnlockPasskey(request vault.Request) ([]byte, error)
	RemoveUnlockPasskey(request vault.Request) ([]byte, error)
	NewKeyB(request vault.Request) ([]byte, error)
	ConfirmKeyB(request vault.Request) ([]byte, error)
	NewKeyC(request vault.Request) ([]byte, error)
	ConfirmKeyC(request vault.Request) ([]byte, error)
	OpenSecure(request vault.Request) ([]byte, error)
	SecureKeys(request vault.Request) ([]byte, error)
	CloseSecure(request vault.Request) ([]byte, error)
}

// Control is what the control socket's handlers need.
type Control interface {
	Unlock(phrase []byte, caller string) error
	Lock()
	TransportPublicKey() ([]byte, error)
	NewKeyBLocal() (string, error)
	ConfirmKeyBLocal(words map[int]string) error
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
	// Opened notes that the Owner was shown a file read in the background,
	// such as a photo read ahead (#548).
	Opened(request vault.Request, entry string) ([]byte, error)
}

// Vault is everything the Gateway asks of; *vault.Vault implements it.
type Vault interface {
	Locking
	Sessions
	Files
	Uploads
	Entries
	SignIns
	Folders
	Accounts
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
	owner("POST /lock", noContent(v.Lock))
	owner("GET /unlock-passkey", locking.unlockPasskey)
	owner("PUT /unlock-passkey", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.SetUnlockPasskey(q) }))
	owner("DELETE /unlock-passkey", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.RemoveUnlockPasskey(q) }))
	owner("POST /key-b", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.NewKeyB(q) }))
	owner("POST /key-b/confirm", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.ConfirmKeyB(q) }))
	owner("POST /key-c", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.NewKeyC(q) }))
	owner("POST /key-c/confirm", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.ConfirmKeyC(q) }))
	owner("POST /secure/open", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.OpenSecure(q) }))
	guests("POST /secure/keys", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.SecureKeys(q) }))
	owner("POST /secure/close", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.CloseSecure(q) }))
	owner("GET /oauth/google", locking.google)
	guests("GET /transport-key", transportKey(v.TransportPublicKey))
	guests("POST /session", sessions.open)
	guests("DELETE /session", sessions.end)
	fileRoutes := func(handle func(string, http.HandlerFunc)) {
		handle("GET /entries/{entry}/versions/{version}", files.download)
		handle("GET /entries/{entry}/versions/{version}/thumbnail", files.thumbnail)
		handle("POST /entries/{entry}/opened", sealed(func(r *http.Request, q vault.Request) ([]byte, error) { return v.Opened(q, r.PathValue("entry")) }))
		handle("POST /uploads", uploads.create)
		handle("HEAD /uploads/{upload}", uploads.offset)
		handle("PATCH /uploads/{upload}", uploads.part)
		handle("DELETE /uploads/{upload}", uploads.cancel)
		entryRoutes(handle, v)
		signInRoutes(handle, v)
		folderRoutes(handle, v)
		accountRoutes(handle, v)
	}
	fileRoutes(owner)
	fileRoutes(func(pattern string, handler http.HandlerFunc) {
		method, path, _ := strings.Cut(pattern, " ")
		guests(method+" /compartments/{id}"+path, handler)
	})
	compartmentRoutes(owner, guests, v)
	mux.HandleFunc("/", appFiles(app, onlyOwner(locking.notFound)))
	return mux
}

func onlyOwner(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.IsOwner(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func onlyGuests(v Compartments, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.IsOwner(r) && !v.IsGuest(auth.Verified(r).Email) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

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

const appCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; img-src 'self' blob:; media-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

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
		header.Set("Permissions-Policy", "camera=(self), microphone=(self), geolocation=(), payment=(), usb=(), serial=(), bluetooth=(), midi=(), display-capture=()")
		header.Set("Cross-Origin-Opener-Policy", "same-origin")
		header.Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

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
func ControlHandler(v Control) http.Handler {
	control := controlHandlers{v}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /unlock", control.localUnlock)
	mux.HandleFunc("POST /lock", noContent(v.Lock))
	mux.HandleFunc("GET /transport-key", transportKey(v.TransportPublicKey))
	mux.HandleFunc("POST /key-b", control.newKeyB)
	mux.HandleFunc("POST /key-b/confirm", control.confirmKeyB)
	mux.HandleFunc("POST /key-c", control.newKeyC)
	mux.HandleFunc("POST /key-c/confirm", control.confirmKeyC)
	mux.HandleFunc("POST /secure/open", control.openSecure)
	mux.HandleFunc("POST /secure/close", noContent(v.CloseSecureLocal))
	return markControl(mux)
}

type lockingHandlers struct{ vault Locking }

type controlHandlers struct{ vault Control }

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
			for at := range status.Accounts {
				listed = append(listed, accountStatus(status, at))
			}
			state["accounts"], state["protected_room"] = listed, status.ProtectedRoom
			if status.Held != nil {
				state["files_bytes"] = status.Bytes
			}
		}
		if len(status.AddTypes) > 0 {
			state["add_types"] = status.AddTypes
		}
		if len(status.Moving) > 0 {
			state["moving"] = movingStatus(status.Moving)
		}
		if status.MirrorArchive {
			state["mirror_archive"] = true
		}
		if mirrored := status.Mirrored; mirrored != nil {
			state["mirrored"] = map[string]any{"files": mirrored.Files, "bytes": mirrored.Bytes}
		}
		if archived := status.Archived; archived != nil {
			state["archived"] = map[string]any{"files": archived.Files, "bytes": archived.Bytes}
		}
		if cold := status.Cold; cold != nil {
			state["cold"] = map[string]any{"files": cold.Files, "bytes": cold.Bytes}
		}
		if status.ColdMonths > 0 {
			state["cold_months"] = status.ColdMonths
		}
		if status.LessProtected != nil {
			state["less_protected"] = *status.LessProtected
		}
		if status.Counting {
			state["counting"] = true
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(state)
}

func (h lockingHandlers) unlock(w http.ResponseWriter, r *http.Request) {
	wrapped, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	unlocked(w, r, h.vault.UnlockWrapped(wrapped, auth.Verified(r).Email, caller(r)))
}

func (h controlHandlers) localUnlock(w http.ResponseWriter, r *http.Request) {
	phrase, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	unlocked(w, r, h.vault.Unlock(phrase, caller(r)))
	clear(phrase)
}

func unlocked(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func caller(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func noContent(do func()) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		do()
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h controlHandlers) newKeyB(w http.ResponseWriter, r *http.Request) {
	phrase, err := h.vault.NewKeyBLocal()
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, phrase)
}

func (h controlHandlers) confirmKeyB(w http.ResponseWriter, r *http.Request) {
	h.confirmWords(w, r, h.vault.ConfirmKeyBLocal)
}

func (h controlHandlers) newKeyC(w http.ResponseWriter, r *http.Request) {
	phrase, err := h.vault.NewKeyCLocal()
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, phrase)
}

func (h controlHandlers) confirmKeyC(w http.ResponseWriter, r *http.Request) {
	h.confirmWords(w, r, h.vault.ConfirmKeyCLocal)
}

func (h controlHandlers) confirmWords(w http.ResponseWriter, r *http.Request, confirm func(map[int]string) error) {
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

func (h controlHandlers) openSecure(w http.ResponseWriter, r *http.Request) {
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

func (h lockingHandlers) unlockPublicKey(w http.ResponseWriter, r *http.Request) {
	key, err := h.vault.UnlockPublicKey()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write(key)
}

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

func transportKey(publicKey func() ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, err := publicKey()
		if err != nil {
			http.Error(w, "locked", http.StatusLocked)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(key)
	}
}

func (h lockingHandlers) notFound(w http.ResponseWriter, r *http.Request) {
	if h.vault.Status().Locked {
		http.Error(w, "locked", http.StatusLocked)
		return
	}
	http.NotFound(w, r)
}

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

func movingStatus(moving []vault.Movement) []map[string]any {
	list := make([]map[string]any, len(moving))
	for i, each := range moving {
		list[i] = map[string]any{"kind": each.Kind, "space": each.Space, "from": each.From, "to": each.To, "files": each.Files, "bytes": each.Bytes}
		if each.Working {
			list[i]["working"], list[i]["speed"] = true, each.Speed
		}
		if len(each.Waiting) > 0 {
			list[i]["waiting"] = each.Waiting
		}
	}
	return list
}

func accountStatus(status vault.Status, at int) map[string]any {
	account := status.Accounts[at]
	each := map[string]any{"id": account.ID, "journal": account.Journal, "room": account.Room, "state": account.State}
	if account.Type != "" {
		each["type"] = account.Type
	}
	if account.Removed {
		each["removed"] = true
	}
	if account.Email != "" {
		each["email"] = account.Email
	}
	if account.Name != "" {
		each["name"] = account.Name
	}
	if account.Limit > 0 {
		each["limit"] = account.Limit
	}
	if status.Held != nil {
		each["used"] = status.Held[account.ID]
	}
	if waits, ok := status.Waits[account.ID]; ok && waits.Count > 0 {
		each["waits"] = map[string]any{"count": waits.Count, "last_seconds": int(waits.Last.Seconds()), "at": waits.At.UnixMilli()}
	}
	if account.Archive {
		each["archive"] = true
	}
	if account.Draining {
		each["draining"] = true
		if status.Held != nil {
			each["left"] = status.Held[account.ID]
		}
	}
	return each
}
