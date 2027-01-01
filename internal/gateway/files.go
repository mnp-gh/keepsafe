package gateway

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"obsignet/internal/auth"
	"obsignet/internal/vault"
)

const (
	// sessionHeader names the session on every request after POST /session.
	sessionHeader = "X-Obsignet-Session"
	// rangeHeader says which plaintext bytes a sealed download holds, as
	// "start-end/size". Content-Range would count the sealed bytes instead.
	rangeHeader = "X-Obsignet-Range"
	// secureHeader marks a request sealed, both ways, with the session's
	// secure transport secret (#310).
	secureHeader = "X-Obsignet-Secure"
	// notReadyRetry is how long a browser waits while the Index rebuilds.
	notReadyRetry = "5"
)

type sessionHandlers struct{ vault Sessions }

// open takes a Session Secret the browser wrapped to the transport key and
// answers with the new session's ID, in plain text: the ID is a pointer,
// not a secret (ADR-0006).
func (h sessionHandlers) open(w http.ResponseWriter, r *http.Request) {
	wrapped, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	login := auth.Verified(r)
	id, err := h.vault.OpenSession(wrapped, login.Email, auth.IsOwner(r), login.Expires)
	var tooMany *vault.TooManySessions
	switch {
	case errors.As(err, &tooMany):
		w.Header().Set("Retry-After", strconv.Itoa(int(tooMany.Wait.Seconds())+1))
		http.Error(w, "too many sessions opened", http.StatusTooManyRequests)
		return
	case errors.Is(err, vault.ErrLocked):
		http.Error(w, "locked", http.StatusLocked)
		return
	case err != nil && auth.IsOwner(r):
		http.Error(w, "cannot open the session: "+err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "cannot open the session", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusCreated)
	io.WriteString(w, id)
}

// end is logout. Ending a session that is already gone succeeds.
func (h sessionHandlers) end(w http.ResponseWriter, r *http.Request) {
	h.vault.EndSession(r.Header.Get(sessionHeader), auth.Verified(r).Email)
	w.WriteHeader(http.StatusNoContent)
}

type fileHandlers struct{ vault Files }

// download sends part of a Version, sealed for the session and this request.
func (h fileHandlers) download(w http.ResponseWriter, r *http.Request) {
	want, ok := parseRange(r.Header.Get("Range"))
	if !ok {
		http.Error(w, "only one range, bytes=a- or bytes=a-b", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	download, err := h.vault.Download(r.Context(), vault.DownloadRequest{
		Session:     r.Header.Get(sessionHeader),
		Email:       auth.Verified(r).Email,
		Owner:       auth.IsOwner(r),
		Compartment: r.PathValue("id"),
		Secure:      secure(r),
		Entry:       r.PathValue("entry"),
		Version:     r.PathValue("version"),
		Path:        r.URL.Path,
		Range:       want,
	})
	if err != nil {
		fail(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	if download.Size > 0 {
		w.Header().Set(rangeHeader, fmt.Sprintf("%d-%d/%d", download.Start, download.Start+download.Length-1, download.Size))
	}
	w.Write(download.Sealed)
}

// thumbnail sends a Version's thumbnail, sealed like a download from 0.
func (h fileHandlers) thumbnail(w http.ResponseWriter, r *http.Request) {
	sealed, err := h.vault.Thumbnail(r.Context(), vault.DownloadRequest{
		Session:     r.Header.Get(sessionHeader),
		Email:       auth.Verified(r).Email,
		Owner:       auth.IsOwner(r),
		Compartment: r.PathValue("id"),
		Secure:      secure(r),
		Entry:       r.PathValue("entry"),
		Version:     r.PathValue("version"),
		Path:        r.URL.Path,
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(sealed)
}

// secure says r is sealed with the secure transport secret.
func secure(r *http.Request) bool { return r.Header.Get(secureHeader) == "1" }

// fail answers r with the status for a Vault error.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusBadGateway // reading from or writing to the Storage Backend
	var tooMany *vault.TooManyAttempts
	switch {
	case errors.As(err, &tooMany):
		w.Header().Set("Retry-After", strconv.Itoa(int(tooMany.Wait.Seconds())+1))
		status = http.StatusTooManyRequests
	case errors.Is(err, vault.ErrLocked), errors.Is(err, vault.ErrSecureClosed):
		status = http.StatusLocked
	case errors.Is(err, vault.ErrNoSession):
		status = http.StatusUnauthorized
	case errors.Is(err, vault.ErrNeedsSecure):
		status = http.StatusPreconditionRequired
	case errors.Is(err, vault.ErrForbidden):
		status = http.StatusForbidden
	case errors.Is(err, vault.ErrNotReady):
		w.Header().Set("Retry-After", notReadyRetry)
		status = http.StatusServiceUnavailable
	case errors.Is(err, vault.ErrNotFound), errors.Is(err, vault.ErrNoUpload):
		status = http.StatusNotFound
	case errors.Is(err, vault.ErrBadRequest), errors.Is(err, vault.ErrInvalidName), errors.Is(err, vault.ErrMalformedPhrase), errors.Is(err, vault.ErrAccountID):
		status = http.StatusBadRequest
	case errors.Is(err, vault.ErrConflict), errors.Is(err, vault.ErrOffset), errors.Is(err, vault.ErrRefused), errors.Is(err, vault.ErrOwned), errors.Is(err, vault.ErrOnAccounts), errors.Is(err, vault.ErrJournalAccount), errors.Is(err, vault.ErrJournalStayed), errors.Is(err, vault.ErrAccountTaken), errors.Is(err, vault.ErrNoKeyB), errors.Is(err, vault.ErrNoKeyC), errors.Is(err, vault.ErrNeedsKeyB):
		status = http.StatusConflict
	case errors.Is(err, vault.ErrHandRefused), errors.Is(err, vault.ErrWrongPhrase):
		status = http.StatusUnprocessableEntity
	case errors.Is(err, vault.ErrTooLong):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, vault.ErrFull):
		status = http.StatusInsufficientStorage
	case errors.Is(err, vault.ErrRange):
		status = http.StatusRequestedRangeNotSatisfiable
	case errors.Is(err, vault.ErrContentMissing):
		status = http.StatusGone
	}
	if status >= 500 {
		// Cloudflare swaps a 5xx body for its own page, so this is the only trace.
		// The route's pattern, not its path, so no IDs reach the log.
		log.Printf("gateway: %d %s: %v", status, r.Pattern, err)
		if !auth.IsOwner(r) {
			// Backend errors can name accounts and buckets: only the Owner sees them (#202).
			http.Error(w, http.StatusText(status), status)
			return
		}
	}
	http.Error(w, err.Error(), status)
}

// parseRange reads a single "bytes=a-" or "bytes=a-b" range, or none (from
// 0). The Vault fits it to the Version.
func parseRange(header string) (vault.Range, bool) {
	if header == "" {
		return vault.Range{Start: 0, End: -1}, true
	}
	first, last, found := strings.Cut(strings.TrimPrefix(header, "bytes="), "-")
	if !strings.HasPrefix(header, "bytes=") || !found || first == "" || strings.Contains(last, ",") {
		return vault.Range{}, false
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 {
		return vault.Range{}, false
	}
	if last == "" {
		return vault.Range{Start: start, End: -1}, true
	}
	end, err := strconv.ParseInt(last, 10, 64)
	if err != nil || end < start {
		return vault.Range{}, false
	}
	return vault.Range{Start: start, End: end}, true
}
