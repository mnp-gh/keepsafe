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
	requestHeader = "X-Obsignet-Request"
	offsetHeader  = "Upload-Offset"
	partsInFlight = 128 << 20
	partsRetry    = "5"
	maxBody       = 1 << 20
)

var maxPart = seal.SealedSizeIn(seal.SuiteKeccak, protect.HeaderSize+seal.SealedSizeIn(seal.SuiteKeccak, transport.UploadPartSize)-seal.HeaderSize)

// Uploads is what the upload handlers need.
type Uploads interface {
	CreateUpload(request vault.Request) (vault.Created, error)
	UploadOffset(request vault.Request, uploadID string) (int64, error)
	CancelUpload(request vault.Request, uploadID string) error
	UploadPart(request vault.Request, uploadID string, offset int64, sealed io.Reader, sealedSize int64) (int64, error)
}

type uploadHandlers struct {
	vault Uploads
	parts *budget
}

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
		Compartment: r.PathValue("id"),
		Secure:      secure(r),
		ID:          r.Header.Get(requestHeader),
		Method:      r.Method,
		Path:        r.URL.Path,
		Body:        body,
	}, true
}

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

func (h uploadHandlers) cancel(w http.ResponseWriter, r *http.Request) {
	asked := vault.Request{Session: r.Header.Get(sessionHeader), Email: auth.Verified(r).Email, Owner: auth.IsOwner(r), Compartment: r.PathValue("id"), Secure: secure(r)}
	if err := h.vault.CancelUpload(asked, r.PathValue("upload")); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h uploadHandlers) part(w http.ResponseWriter, r *http.Request) {
	offset, err := strconv.ParseInt(r.Header.Get(offsetHeader), 10, 64)
	if err != nil || offset < 0 {
		http.Error(w, "Upload-Offset required", http.StatusBadRequest)
		return
	}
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
