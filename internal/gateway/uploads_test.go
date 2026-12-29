package gateway

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"keepsafe/internal/protect"
	"keepsafe/internal/seal"
	"keepsafe/internal/transport"
	"keepsafe/internal/vault"
)

func uploadRequest(method, path, body string, header map[string]string) *http.Request {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set(sessionHeader, "abc")
	request.Header.Set(requestHeader, "r1")
	for name, value := range header {
		request.Header.Set(name, value)
	}
	return request
}

func TestCreateAnswersWithTheUploadURL(t *testing.T) {
	v := &fakeVault{created: vault.Created{Upload: "u1", Sealed: []byte("sealed")}}
	rec := serve(Handler(v, app), uploadRequest("POST", "/uploads", "sealed body", nil))
	if rec.Code != http.StatusCreated || rec.Header().Get("Location") != "/uploads/u1" || rec.Body.String() != "sealed" {
		t.Errorf("= %d, Location %q, %q", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	want := vault.Request{Session: "abc", Email: owner, ID: "r1", Method: "POST", Path: "/uploads", Body: []byte("sealed body")}
	if v.request.ID != want.ID || v.request.Path != want.Path || string(v.request.Body) != string(want.Body) || v.request.Email != owner {
		t.Errorf("asked %+v", v.request)
	}

	v.created = vault.Created{Sealed: []byte("skipped")}
	if rec := serve(Handler(v, app), uploadRequest("POST", "/uploads", "x", nil)); rec.Code != http.StatusOK || rec.Header().Get("Location") != "" {
		t.Errorf("nothing to send: %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestOffsetAndParts(t *testing.T) {
	v := &fakeVault{offset: 42}
	rec := serve(Handler(v, app), uploadRequest("HEAD", "/uploads/u1", "", nil))
	if rec.Code != http.StatusNoContent || rec.Header().Get(offsetHeader) != "42" {
		t.Errorf("HEAD = %d, offset %q", rec.Code, rec.Header().Get(offsetHeader))
	}

	rec = serve(Handler(v, app), uploadRequest("PATCH", "/uploads/u1", "part", map[string]string{offsetHeader: "42"}))
	if rec.Code != http.StatusNoContent || rec.Header().Get(offsetHeader) != "46" {
		t.Errorf("PATCH = %d, offset %q", rec.Code, rec.Header().Get(offsetHeader))
	}
	if rec := serve(Handler(v, app), uploadRequest("PATCH", "/uploads/u1", "part", nil)); rec.Code != http.StatusBadRequest {
		t.Errorf("PATCH without Upload-Offset = %d", rec.Code)
	}
	if rec := serve(Handler(v, app), uploadRequest("DELETE", "/uploads/u1", "", nil)); rec.Code != http.StatusNoContent || v.cancelled != "u1" {
		t.Errorf("DELETE = %d, cancelled %q", rec.Code, v.cancelled)
	}
}

func TestPartsOverAWholePartAreRefused(t *testing.T) {
	v := &fakeVault{}
	huge := strings.Repeat("x", int(maxPart)+1)
	rec := serve(Handler(v, app), uploadRequest("PATCH", "/uploads/u1", huge, map[string]string{offsetHeader: "0"}))
	if rec.Code != http.StatusRequestEntityTooLarge || v.request.Body != nil {
		t.Errorf("= %d, reached the Vault: %v", rec.Code, v.request.Body != nil)
	}
}

func TestPartsWithoutALengthAreRefused(t *testing.T) {
	v := &fakeVault{}
	request := uploadRequest("PATCH", "/uploads/u1", "part", map[string]string{offsetHeader: "0"})
	request.ContentLength = -1
	if rec := serve(Handler(v, app), request); rec.Code != http.StatusLengthRequired || v.request.Body != nil {
		t.Errorf("= %d, reached the Vault: %v", rec.Code, v.request.Body != nil)
	}
}

func TestPartsPastTheBudgetWait(t *testing.T) {
	v := &fakeVault{}
	h := uploadHandlers{v, &budget{used: partsInFlight - 3}}
	rec := httptest.NewRecorder()
	h.part(rec, uploadRequest("PATCH", "/uploads/u1", "part", map[string]string{offsetHeader: "0"}))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != partsRetry || v.request.Body != nil {
		t.Errorf("= %d, Retry-After %q, reached the Vault: %v", rec.Code, rec.Header().Get("Retry-After"), v.request.Body != nil)
	}
	h.parts.give(3)
	rec = httptest.NewRecorder()
	h.part(rec, uploadRequest("PATCH", "/uploads/u1", "part", map[string]string{offsetHeader: "0"}))
	if rec.Code != http.StatusNoContent || h.parts.used != partsInFlight-6 {
		t.Errorf("= %d, %d bytes still taken", rec.Code, h.parts.used)
	}
}

func TestUploadStatuses(t *testing.T) {
	for err, want := range map[error]int{
		vault.ErrConflict:   http.StatusConflict,
		vault.ErrOffset:     http.StatusConflict,
		vault.ErrFull:       http.StatusInsufficientStorage,
		vault.ErrNoUpload:   http.StatusNotFound,
		vault.ErrNotFound:   http.StatusNotFound,
		vault.ErrBadRequest: http.StatusBadRequest,
		vault.ErrTooLong:    http.StatusRequestEntityTooLarge,
		vault.ErrNoSession:  http.StatusUnauthorized,
		errors.New("x"):     http.StatusBadGateway,
	} {
		rec := serve(Handler(&fakeVault{uploadErr: err}, app), uploadRequest("POST", "/uploads", "x", nil))
		if rec.Code != want {
			t.Errorf("%v: %d, want %d", err, rec.Code, want)
		}
	}
}

// The biggest Part a browser sends is a protected file's first, in a secure
// Compartment: its File Password header, then a whole Part sealed in suite 2.
func TestMaxPartTakesTheBiggestProtectedPart(t *testing.T) {
	for _, suite := range []uint8{seal.SuiteAESGCMXChaCha, seal.SuiteKeccak} {
		header := protect.NewHeader(suite)
		key, _ := protect.Key("correct horse battery", header)
		segments, err := protect.Segments(key, header)
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := segments.Seal(0, make([]byte, transport.UploadPartSize), false)
		if err != nil {
			t.Fatal(err)
		}
		secret := make([]byte, 64) // a Session Secret, or in a secure Compartment a secure transport secret (#310)
		if suite == seal.SuiteKeccak {
			secret = make([]byte, transport.SecureSecretSize)
		}
		part, err := transport.SealUploadPart(secret, "u", 0, append(header, sealed...))
		if err != nil {
			t.Fatal(err)
		}
		if int64(len(part)) > maxPart {
			t.Errorf("suite %d: a first protected Part is %d bytes, over maxPart %d", suite, len(part), maxPart)
		}
	}
}

// A request sealed with a secure transport secret says so (#310), and one
// that should have been answers 428, so the browser runs the secure handoff.
func TestSecureRequests(t *testing.T) {
	v := &fakeVault{created: vault.Created{Sealed: []byte("sealed")}}
	serve(Handler(v, app), uploadRequest("POST", "/compartments/c1/uploads", "sealed", map[string]string{secureHeader: "1"}))
	if !v.request.Secure || v.request.Compartment != "c1" {
		t.Errorf("request %+v", v.request)
	}
	serve(Handler(v, app), uploadRequest("POST", "/uploads", "sealed", nil))
	if v.request.Secure {
		t.Error("an ordinary request came through as secure")
	}
	v.uploadErr = vault.ErrNeedsSecure
	if rec := serve(Handler(v, app), uploadRequest("POST", "/uploads", "sealed", nil)); rec.Code != http.StatusPreconditionRequired {
		t.Errorf("ErrNeedsSecure = %d", rec.Code)
	}
}
