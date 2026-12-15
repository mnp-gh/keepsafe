package gateway

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"keepsafe/internal/auth"
	"keepsafe/internal/vault"
)

const (
	// requestHeader carries the random ID a request's sealed body and its
	// response are bound to.
	requestHeader = "X-Keepsafe-Request"
	// offsetHeader is tus's Upload-Offset: where a Part starts, or how far
	// an upload has got.
	offsetHeader = "Upload-Offset"
	// maxPart is the largest sealed Upload Part taken, Cloudflare's 100 MB
	// request limit.
	maxPart = 100_000_000
	// maxBody is the largest sealed JSON body taken.
	maxBody = 1 << 20
)

// Uploads is what the upload handlers need.
type Uploads interface {
	CreateUpload(request vault.Request) (vault.Created, error)
	UploadOffset(request vault.Request, uploadID string) (int64, error)
	UploadPart(request vault.Request, uploadID string, offset int64) (int64, error)
}

// uploadHandlers serve the small tus subset uploads use (ADR-0006): create,
// offset and Upload Part. Nothing in a URL or header names the file.
type uploadHandlers struct{ vault Uploads }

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
	asked := vault.Request{Session: r.Header.Get(sessionHeader), Email: auth.Verified(r).Email, Owner: auth.IsOwner(r), Compartment: r.PathValue("id")}
	offset, err := h.vault.UploadOffset(asked, r.PathValue("upload"))
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(offsetHeader, strconv.FormatInt(offset, 10))
	w.WriteHeader(http.StatusNoContent)
}

// part takes one sealed Upload Part at Upload-Offset.
func (h uploadHandlers) part(w http.ResponseWriter, r *http.Request) {
	offset, err := strconv.ParseInt(r.Header.Get(offsetHeader), 10, 64)
	if err != nil || offset < 0 {
		http.Error(w, "Upload-Offset required", http.StatusBadRequest)
		return
	}
	request, ok := sealedRequest(w, r, maxPart)
	if !ok {
		return
	}
	offset, err = h.vault.UploadPart(request, r.PathValue("upload"), offset)
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set(offsetHeader, strconv.FormatInt(offset, 10))
	w.WriteHeader(http.StatusNoContent)
}
