package gateway

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/mnp-gh/keepsafe/internal/access"
	"github.com/mnp-gh/keepsafe/internal/content"
	"github.com/mnp-gh/keepsafe/internal/index"
	"github.com/mnp-gh/keepsafe/internal/journal"
	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/transport"
)

const (
	// sessionHeader names the session on every request after POST /session.
	sessionHeader = "X-Keepsafe-Session"
	// rangeHeader says which plaintext bytes a sealed download holds, as
	// "start-end/size". Content-Range would count the sealed bytes instead.
	rangeHeader = "X-Keepsafe-Range"
	// maxDownload is the most plaintext one download response holds; the
	// browser asks again for the rest.
	maxDownload = 8 << 20
	// notReadyRetry is how long a browser waits while the Index rebuilds.
	notReadyRetry = "5"
)

// openSession takes a Session Secret the browser wrapped to the transport
// key and answers with the new session's ID, in plain text: the ID is a
// pointer, not a secret (ADR-0006).
func (gateway *Gateway) openSession(w http.ResponseWriter, r *http.Request) {
	wrapped, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	gateway.mu.Lock()
	sessions, masterKey := gateway.sessions, gateway.masterKey()
	gateway.mu.Unlock()
	if sessions == nil {
		http.Error(w, "locked", http.StatusLocked)
		return
	}
	transportKey, err := masterKey.TransportKey()
	clear(masterKey[:])
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	login := access.Owner(r)
	id, err := sessions.Open(transportKey, wrapped, login.Email, login.Expires)
	if err != nil {
		http.Error(w, "cannot open the session: "+err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusCreated)
	io.WriteString(w, id)
}

// endSession is logout. Ending a session that is already gone succeeds.
func (gateway *Gateway) endSession(w http.ResponseWriter, r *http.Request) {
	gateway.mu.Lock()
	sessions := gateway.sessions
	gateway.mu.Unlock()
	if sessions != nil {
		sessions.End(r.Header.Get(sessionHeader))
	}
	w.WriteHeader(http.StatusNoContent)
}

// download sends up to maxDownload bytes of a Version from the start of the
// Range header, sealed for the session and this request (ADR-0006). A
// Version in the Trash can be downloaded too, so it can be previewed.
func (gateway *Gateway) download(w http.ResponseWriter, r *http.Request) {
	gateway.mu.Lock()
	sessions, opened := gateway.sessions, gateway.drive
	gateway.mu.Unlock()
	if sessions == nil {
		http.Error(w, "locked", http.StatusLocked)
		return
	}
	sessionSecret, err := sessions.Secret(r.Header.Get(sessionHeader), access.Owner(r).Email)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	defer clear(sessionSecret)
	if opened == nil {
		w.Header().Set("Retry-After", notReadyRetry)
		http.Error(w, "the Index is not ready yet", http.StatusServiceUnavailable)
		return
	}

	entry, _ := opened.Index.Entry(journal.EntryID(r.PathValue("entry")))
	at := slices.IndexFunc(entry.Versions, func(version index.Version) bool { return version.ID == r.PathValue("version") })
	if at < 0 {
		http.NotFound(w, r)
		return
	}
	version := entry.Versions[at].Version
	start, length, ok := plaintextRange(r.Header.Get("Range"), version.Size)
	if !ok {
		http.Error(w, "only one range, bytes=a- or bytes=a-b, inside the Version", http.StatusRequestedRangeNotSatisfiable)
		return
	}

	gateway.mu.Lock()
	masterKey := gateway.masterKey()
	gateway.mu.Unlock()
	plaintext, err := content.Read(r.Context(), opened.Content, masterKey, version, start, length)
	clear(masterKey[:])
	switch {
	case errors.Is(err, content.ErrContentMissing):
		http.Error(w, err.Error(), http.StatusGone)
		return
	case err != nil:
		http.Error(w, "reading from the Storage Backend: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer clear(plaintext)

	w.Header().Set("Content-Type", "application/octet-stream")
	if version.Size > 0 {
		w.Header().Set(rangeHeader, fmt.Sprintf("%d-%d/%d", start, start+length-1, version.Size))
	}
	sealing, err := transport.SealDownload(w, sessionSecret, r.URL.Path, version.ID, start)
	if err == nil {
		_, err = sealing.Write(plaintext)
	}
	if err == nil {
		sealing.Close()
	}
	// An error here is a broken connection; the browser sees a sealed object
	// without its final segment, which never opens.
}

// plaintextRange reads a single "bytes=a-" or "bytes=a-b" range, or none
// (from 0), and clamps it to maxDownload. An empty Version gives an empty
// range.
func plaintextRange(header string, size int64) (start, length int64, ok bool) {
	end := size - 1
	if header != "" {
		first, last, found := strings.Cut(strings.TrimPrefix(header, "bytes="), "-")
		var err error
		if !strings.HasPrefix(header, "bytes=") || !found || first == "" || strings.Contains(last, ",") {
			return 0, 0, false
		}
		if start, err = strconv.ParseInt(first, 10, 64); err != nil || start < 0 {
			return 0, 0, false
		}
		if last != "" {
			if end, err = strconv.ParseInt(last, 10, 64); err != nil || end < start {
				return 0, 0, false
			}
			end = min(end, size-1)
		}
	}
	if size == 0 && start == 0 {
		return 0, 0, true
	}
	if start >= size {
		return 0, 0, false
	}
	return start, min(end-start+1, maxDownload), true
}

// masterKey copies the Master Key out of pinned memory. Clear the copy when
// done with it. Callers hold mu, and the Gateway is Unlocked.
func (gateway *Gateway) masterKey() keys.MasterKey {
	var key keys.MasterKey
	if gateway.key != nil {
		copy(key[:], gateway.key.Bytes())
	}
	return key
}
