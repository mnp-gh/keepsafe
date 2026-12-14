package gateway

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"keepsafe/internal/auth"
	"keepsafe/internal/vault"
)

const (
	// sessionHeader names the session on every request after POST /session.
	sessionHeader = "X-Keepsafe-Session"
	// rangeHeader says which plaintext bytes a sealed download holds, as
	// "start-end/size". Content-Range would count the sealed bytes instead.
	rangeHeader = "X-Keepsafe-Range"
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
	login := auth.Owner(r)
	id, err := h.vault.OpenSession(wrapped, login.Email, login.Expires)
	switch {
	case errors.Is(err, vault.ErrLocked):
		http.Error(w, "locked", http.StatusLocked)
		return
	case err != nil:
		http.Error(w, "cannot open the session: "+err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusCreated)
	io.WriteString(w, id)
}

// end is logout. Ending a session that is already gone succeeds.
func (h sessionHandlers) end(w http.ResponseWriter, r *http.Request) {
	h.vault.EndSession(r.Header.Get(sessionHeader))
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
		Session: r.Header.Get(sessionHeader),
		Email:   auth.Owner(r).Email,
		Entry:   r.PathValue("entry"),
		Version: r.PathValue("version"),
		Path:    r.URL.Path,
		Range:   want,
	})
	switch {
	case err == nil:
	case errors.Is(err, vault.ErrLocked):
		http.Error(w, "locked", http.StatusLocked)
		return
	case errors.Is(err, vault.ErrNoSession):
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	case errors.Is(err, vault.ErrNotReady):
		w.Header().Set("Retry-After", notReadyRetry)
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	case errors.Is(err, vault.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(err, vault.ErrRange):
		http.Error(w, err.Error(), http.StatusRequestedRangeNotSatisfiable)
		return
	case errors.Is(err, vault.ErrContentMissing):
		http.Error(w, err.Error(), http.StatusGone)
		return
	default:
		http.Error(w, "reading from the Storage Backend: "+err.Error(), http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	if download.Size > 0 {
		w.Header().Set(rangeHeader, fmt.Sprintf("%d-%d/%d", download.Start, download.Start+download.Length-1, download.Size))
	}
	w.Write(download.Sealed)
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
