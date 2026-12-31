package gateway

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"

	"obsignet/internal/auth"
	"obsignet/internal/protect"
	"obsignet/internal/seal"
	"obsignet/internal/transport"
	"obsignet/internal/vault"
)

const (
	// requestHeader carries the random ID a request's sealed body and its
	// response are bound to.
	requestHeader = "X-Obsignet-Request"
	// offsetHeader is tus's Upload-Offset: where a Part starts, or how far
	// an upload has got.
	offsetHeader = "Upload-Offset"
	// partsInFlight is how many sealed Upload Part bytes the Gateway takes at
	// once, across every session (#196); past it a Part is answered 503.
	partsInFlight = 128 << 20
	// partsRetry is the Retry-After, in seconds, when partsInFlight is reached.
	partsRetry = "5"
	// maxBody is the largest sealed JSON body taken.
	maxBody = 1 << 20
)

// maxPart is the largest sealed Upload Part taken: a whole Part as the
// browser seals it. The largest is a protected file's first Part in a
// secure Compartment: its File Password header then a Part's plaintext
// sealed in suite 2 (#250), all sealed in suite 2 again for transit (#310).
var maxPart = seal.SealedSizeIn(seal.SuiteKeccak, protect.HeaderSize+seal.SealedSizeIn(seal.SuiteKeccak, transport.UploadPartSize)-seal.HeaderSize)

// Uploads is what the upload handlers need.
type Uploads interface {
	CreateUpload(request vault.Request) (vault.Created, error)
	UploadOffset(request vault.Request, uploadID string) (int64, error)
	CancelUpload(request vault.Request, uploadID string) error
	UploadPart(request vault.Request, uploadID string, offset int64, sealed io.Reader, sealedSize int64) (int64, error)
}

// uploadHandlers serve the small tus subset uploads use (ADR-0006): create,
// offset and Upload Part. Nothing in a URL or header names the file.
type uploadHandlers struct {
	vault Uploads
	parts *budget
}

// budget counts the sealed Upload Part bytes being taken at once.
type budget struct {
	mu   sync.Mutex
	used int64
}

func (b *budget) take(n int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used+n > partsInFlight {
		return false
	}
	b.used += n
	return true
}

func (b *budget) give(n int64) {
	b.mu.Lock()
	b.used -= n
	b.mu.Unlock()
}

// sealedRequest reads a request's sealed body, up to limit bytes.
func sealedRequest(w http.ResponseWriter, r *http.Request, limit int64) (vault.Request, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return vault.Request{}, false
	}
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return vault.Request{}, false
	}
	return vault.Request{
		Session:     r.Header.Get(sessionHeader),
		Email:       auth.Verified(r).Email,
		Owner:       auth.IsOwner(r),
		Compartment: r.PathValue("id"), // empty on the drive's routes
		Secure:      secure(r),
		ID:          r.Header.Get(requestHeader),
		Method:      r.Method,
		Path:        r.URL.Path,
		Body:        body,
	}, true
}

// create starts an upload from a sealed creation body. It answers 201 with
// the upload's URL, or 200 if there is nothing to send.
func (h uploadHandlers) create(w http.ResponseWriter, r *http.Request) {
	request, ok := sealedRequest(w, r, maxBody)
	if !ok {
		return
	}
	created, err := h.vault.CreateUpload(request)
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	if created.Upload != "" {
		w.Header().Set("Location", "/uploads/"+created.Upload)
		w.WriteHeader(http.StatusCreated)
	}
	w.Write(created.Sealed)
}

// offset says how far an upload has got, so the browser can resume.
func (h uploadHandlers) offset(w http.ResponseWriter, r *http.Request) {
	asked := vault.Request{Session: r.Header.Get(sessionHeader), Email: auth.Verified(r).Email, Owner: auth.IsOwner(r), Compartment: r.PathValue("id"), Secure: secure(r)}
	offset, err := h.vault.UploadOffset(asked, r.PathValue("upload"))
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(offsetHeader, strconv.FormatInt(offset, 10))
	w.WriteHeader(http.StatusNoContent)
}

// cancel deletes an unfinished upload, freeing its Staging space (#325).
func (h uploadHandlers) cancel(w http.ResponseWriter, r *http.Request) {
	asked := vault.Request{Session: r.Header.Get(sessionHeader), Email: auth.Verified(r).Email, Owner: auth.IsOwner(r), Compartment: r.PathValue("id"), Secure: secure(r)}
	if err := h.vault.CancelUpload(asked, r.PathValue("upload")); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// part takes one sealed Upload Part at Upload-Offset.
func (h uploadHandlers) part(w http.ResponseWriter, r *http.Request) {
	offset, err := strconv.ParseInt(r.Header.Get(offsetHeader), 10, 64)
	if err != nil || offset < 0 {
		http.Error(w, "Upload-Offset required", http.StatusBadRequest)
		return
	}
	// The Part is streamed into Staging, not read up front, so it is
	// weighed by its Content-Length.
	size := r.ContentLength
	switch {
	case size < 0:
		http.Error(w, "Content-Length required", http.StatusLengthRequired)
		return
	case size > maxPart:
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	case !h.parts.take(size):
		w.Header().Set("Retry-After", partsRetry)
		http.Error(w, "too many Upload Parts at once", http.StatusServiceUnavailable)
		return
	}
	defer h.parts.give(size)
	request := vault.Request{
		Session:     r.Header.Get(sessionHeader),
		Email:       auth.Verified(r).Email,
		Owner:       auth.IsOwner(r),
		Compartment: r.PathValue("id"),
		Secure:      secure(r),
		Method:      r.Method,
		Path:        r.URL.Path,
	}
	offset, err = h.vault.UploadPart(request, r.PathValue("upload"), offset, r.Body, size)
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set(offsetHeader, strconv.FormatInt(offset, 10))
	w.WriteHeader(http.StatusNoContent)
}
