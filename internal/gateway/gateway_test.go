package gateway

import (
	"bytes"
	"context"
	"crypto/hpke"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/auth"
	"obsignet/internal/keys"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
	"obsignet/internal/transport"
	"obsignet/internal/vault"
)

const owner = "owner@example.com"

// app stands in for the built web app.
var app = fstest.MapFS{
	"index.html":       {Data: []byte("<!doctype html>")},
	"assets/app-1a.js": {Data: []byte("app")},
	"obsignet.wasm":    {Data: []byte("wasm")},
}

// fakeVault answers with whatever a test sets, and records what it was asked.
type fakeVault struct {
	status    vault.Status
	unlockErr error
	unlocked  []string // "wrapped <identity> <caller>" or "plain <phrase> <caller>"
	locks     int
	cancelled string // the upload CancelUpload was given

	sessionID  string
	sessionErr error
	ended      []string

	download    vault.Download
	downloadErr error
	requested   vault.DownloadRequest

	fakeEntries

	created   vault.Created
	uploadErr error
	request   vault.Request // the last sealed-body request
	offset    int64

	google     map[string]string // what FinishGoogle answers, by state; anything else fails
	passkey    []byte            // the stored record, nil for none
	passkeyErr error             // what changing it answers

	keyBErr error          // what adding Master Key B answers
	words   map[int]string // the words of phrase B confirmed

	keyCErr   error  // what Master Key C and opening the secure Compartments answer
	openedC   string // the plain phrase C and caller last opened with
	closedC   int    // how often the secure Compartments were closed
	keyCCalls []string
}

func (f *fakeVault) Status() vault.Status { return f.status }
func (f *fakeVault) UnlockWrapped(wrapped []byte, identity, caller string) error {
	f.unlocked = append(f.unlocked, fmt.Sprintf("wrapped %s %s", identity, caller))
	return f.unlockErr
}
func (f *fakeVault) Unlock(phrase []byte, caller string) error {
	f.unlocked = append(f.unlocked, fmt.Sprintf("plain %s %s", phrase, caller))
	return f.unlockErr
}
func (f *fakeVault) UnlockPublicKey() ([]byte, error)    { return []byte("unlock key"), nil }
func (f *fakeVault) TransportPublicKey() ([]byte, error) { return nil, vault.ErrLocked }
func (f *fakeVault) Lock()                               { f.locks++ }
func (f *fakeVault) UnlockPasskey() ([]byte, error) {
	if f.passkey == nil {
		return nil, vault.ErrNotFound
	}
	return f.passkey, nil
}
func (f *fakeVault) NewKeyB(request vault.Request) ([]byte, error)     { return nil, f.keyBErr }
func (f *fakeVault) ConfirmKeyB(request vault.Request) ([]byte, error) { return nil, f.keyBErr }
func (f *fakeVault) NewKeyBLocal() (string, error)                     { return "phrase b", f.keyBErr }
func (f *fakeVault) ConfirmKeyBLocal(words map[int]string) error {
	f.words = words
	return f.keyBErr
}
func (f *fakeVault) NewKeyC(request vault.Request) ([]byte, error) {
	f.keyCCalls = append(f.keyCCalls, "new")
	return nil, f.keyCErr
}
func (f *fakeVault) ConfirmKeyC(request vault.Request) ([]byte, error) {
	f.keyCCalls = append(f.keyCCalls, "confirm")
	return nil, f.keyCErr
}
func (f *fakeVault) OpenSecure(request vault.Request) ([]byte, error) {
	f.keyCCalls = append(f.keyCCalls, "open")
	return nil, f.keyCErr
}

func (f *fakeVault) SecureKeys(request vault.Request) ([]byte, error) {
	f.keyCCalls = append(f.keyCCalls, "keys")
	return nil, f.keyCErr
}
func (f *fakeVault) CloseSecure(request vault.Request) ([]byte, error) {
	f.keyCCalls = append(f.keyCCalls, "close")
	return nil, f.keyCErr
}
func (f *fakeVault) NewKeyCLocal() (string, error) { return "c1\nc2", f.keyCErr }
func (f *fakeVault) ConfirmKeyCLocal(words map[int]string) error {
	f.words = words
	return f.keyCErr
}
func (f *fakeVault) OpenSecureLocal(phrase []byte, caller string) error {
	f.openedC = string(phrase) + " " + caller
	return f.keyCErr
}
func (f *fakeVault) CloseSecureLocal() { f.closedC++ }
func (f *fakeVault) SetUnlockPasskey(request vault.Request) ([]byte, error) {
	f.request = request
	return nil, f.passkeyErr
}
func (f *fakeVault) RemoveUnlockPasskey(request vault.Request) ([]byte, error) {
	f.request, f.passkey = request, nil
	return nil, f.passkeyErr
}
func (f *fakeVault) OpenSession(wrapped []byte, email string, owner bool, expires time.Time) (string, error) {
	return f.sessionID, f.sessionErr
}
func (f *fakeVault) EndSession(id, identity string) { f.ended = append(f.ended, id+" "+identity) }
func (f *fakeVault) Download(_ context.Context, request vault.DownloadRequest) (vault.Download, error) {
	f.requested = request
	return f.download, f.downloadErr
}

func (f *fakeVault) Thumbnail(_ context.Context, request vault.DownloadRequest) ([]byte, error) {
	f.requested = request
	return f.download.Sealed, f.downloadErr
}

func (f *fakeVault) CreateUpload(request vault.Request) (vault.Created, error) {
	f.request = request
	return f.created, f.uploadErr
}
func (f *fakeVault) UploadOffset(request vault.Request, uploadID string) (int64, error) {
	f.request = request
	return f.offset, f.uploadErr
}
func (f *fakeVault) CancelUpload(request vault.Request, uploadID string) error {
	f.request = request
	f.cancelled = uploadID
	return f.uploadErr
}
func (f *fakeVault) UploadPart(request vault.Request, uploadID string, offset int64, sealed io.Reader, sealedSize int64) (int64, error) {
	request.Body, _ = io.ReadAll(sealed)
	f.request = request
	return offset + sealedSize, f.uploadErr
}

// guest is the fake's only Guest.
const guest = "guest@example.com"

// serve sends request through RequireLogin as the Owner, from 100.64.0.1.
func serve(handler http.Handler, request *http.Request) *httptest.ResponseRecorder {
	return serveAs(owner, handler, request)
}

func serveAs(email string, handler http.Handler, request *http.Request) *httptest.ResponseRecorder {
	request.RemoteAddr = "100.64.0.1:5555"
	who := func(*http.Request) (auth.Login, error) {
		return auth.Login{Email: email, Expires: time.Now().Add(time.Hour)}, nil
	}
	rec := httptest.NewRecorder()
	auth.RequireLogin(owner, who, handler).ServeHTTP(rec, request)
	return rec
}

func do(v Vault, method, path, body string) *httptest.ResponseRecorder {
	return serve(Handler(v, app), httptest.NewRequest(method, path, strings.NewReader(body)))
}

func TestLockedAnswers423ExceptToUnlock(t *testing.T) {
	v := &fakeVault{status: vault.Status{Locked: true, Storage: "disconnected", Index: "not loaded"}}
	if rec := do(v, "GET", "/status", ""); !strings.Contains(rec.Body.String(), `"state":"locked"`) {
		t.Errorf("/status = %s", rec.Body)
	}
	if rec := do(v, "GET", "/unlock-key", ""); rec.Code != 200 || rec.Body.String() != "unlock key" {
		t.Errorf("/unlock-key = %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/files", "/transport-key", "/assets/missing.js"} {
		if rec := do(v, "GET", path, ""); rec.Code != http.StatusLocked {
			t.Errorf("%s while Locked = %d, want 423", path, rec.Code)
		}
	}
	v.status.Locked = false
	if rec := do(v, "GET", "/files", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown path while Unlocked = %d, want 404", rec.Code)
	}
}

func TestAppFilesServedLockedOrNot(t *testing.T) {
	v := &fakeVault{status: vault.Status{Locked: true}}
	for path, cache := range map[string]string{
		"/":                 "no-cache",
		"/obsignet.wasm":    "no-cache",
		"/assets/app-1a.js": "public, max-age=31536000, immutable",
	} {
		rec := serve(WithHeaders(Handler(v, app)), httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != cache {
			t.Errorf("%s = %d, Cache-Control %q", path, rec.Code, rec.Header().Get("Cache-Control"))
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "script-src 'self' 'wasm-unsafe-eval';") || !strings.Contains(csp, "form-action 'none'") || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s headers %v", path, rec.Header())
		}
	}
	if rec := do(v, "POST", "/obsignet.wasm", ""); rec.Code != http.StatusLocked {
		t.Errorf("POST to an app file = %d, want 423", rec.Code)
	}
}

func TestIdentityAnswersEmailAndRole(t *testing.T) {
	for email, role := range map[string]string{owner: "owner", guest: "guest", "stranger@example.com": "none"} {
		rec := serveAs(email, Handler(&fakeVault{}, app), httptest.NewRequest("GET", "/identity", nil))
		want := fmt.Sprintf(`{"email":%q,"role":%q}`+"\n", email, role)
		if rec.Code != 200 || rec.Body.String() != want {
			t.Errorf("/identity as %s = %d %q, want %q", email, rec.Code, rec.Body, want)
		}
	}
}

func TestRoutesByRole(t *testing.T) {
	everyone := []string{"GET /status", "GET /identity", "GET /obsignet.wasm"}
	guests := []string{"GET /transport-key", "POST /session", "DELETE /session", "POST /compartments/list",
		"POST /compartments/c/entries/root/children", "POST /compartments/c/uploads", "HEAD /compartments/c/uploads/u",
		"GET /compartments/c/entries/e/versions/v", "DELETE /compartments/c/entries/e"}
	ownerOnly := []string{"POST /unlock", "GET /unlock-key", "POST /lock", "GET /unlock-passkey", "PUT /unlock-passkey", "DELETE /unlock-passkey", "POST /key-c", "POST /key-c/confirm", "POST /secure/open", "POST /secure/close", "POST /entries/root/children", "POST /uploads",
		"GET /entries/e/versions/v", "POST /compartments", "POST /compartments/c/guests", "DELETE /compartments/c", "POST /copies", "DELETE /nowhere"}
	reaches := func(email, route string) bool {
		method, path, _ := strings.Cut(route, " ")
		return serveAs(email, Handler(&fakeVault{}, app), httptest.NewRequest(method, path, nil)).Code != http.StatusForbidden
	}
	for _, route := range append(append(everyone, guests...), ownerOnly...) {
		if !reaches(owner, route) {
			t.Errorf("the Owner can't reach %s", route)
		}
	}
	for _, route := range everyone {
		if !reaches("stranger@example.com", route) || !reaches(guest, route) {
			t.Errorf("%s isn't open to everyone", route)
		}
	}
	for _, route := range guests {
		if !reaches(guest, route) || reaches("stranger@example.com", route) {
			t.Errorf("%s: a Guest can't reach it, or a stranger can", route)
		}
	}
	for _, route := range ownerOnly {
		if reaches(guest, route) {
			t.Errorf("a Guest reaches %s", route)
		}
	}
}

func TestUnlockStatuses(t *testing.T) {
	for err, want := range map[error]int{
		nil:                  http.StatusNoContent,
		vault.ErrWrongPhrase: http.StatusUnprocessableEntity,
		fmt.Errorf("%w: x", vault.ErrMalformedPhrase): http.StatusBadRequest,
		vault.ErrAlreadyUnlocked:                      http.StatusConflict,
		vault.ErrNotInitialised:                       http.StatusServiceUnavailable,
		fmt.Errorf("%w: x", vault.ErrNoUnlockKey):     http.StatusServiceUnavailable,
		&vault.TooManyAttempts{Wait: 2 * time.Second}: http.StatusTooManyRequests,
		errors.New("pinning failed"):                  http.StatusBadGateway,
	} {
		v := &fakeVault{unlockErr: err}
		rec := do(v, "POST", "/unlock", "wrapped phrase")
		if rec.Code != want {
			t.Errorf("%v: %d, want %d", err, rec.Code, want)
		}
		if want == http.StatusTooManyRequests && rec.Header().Get("Retry-After") != "3" {
			t.Errorf("Retry-After = %q", rec.Header().Get("Retry-After"))
		}
	}
}

func TestOnlyOwnerAndControlSeeBackendErrors(t *testing.T) {
	backend := errors.New("bucket acct-gdrive: access denied")
	failing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fail(w, r, backend) })
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"owner": serveAs(owner, failing, httptest.NewRequest("GET", "/x", nil)),
		"guest": serveAs(guest, failing, httptest.NewRequest("GET", "/x", nil)),
	} {
		shown := strings.Contains(rec.Body.String(), "acct-gdrive")
		if rec.Code != http.StatusBadGateway || shown != (name == "owner") {
			t.Errorf("%s: %d %q", name, rec.Code, rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	ControlHandler(&fakeVault{unlockErr: backend}).ServeHTTP(rec, httptest.NewRequest("POST", "/unlock", strings.NewReader("word word")))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "acct-gdrive") {
		t.Errorf("control socket: %d %q", rec.Code, rec.Body)
	}
}

func TestUnlockPassesIdentityAndCaller(t *testing.T) {
	v := &fakeVault{}
	do(v, "POST", "/unlock", "wrapped phrase")
	serve(ControlHandler(v), httptest.NewRequest("POST", "/unlock", strings.NewReader("word word")))
	want := []string{"wrapped " + owner + " 100.64.0.1", "plain word word 100.64.0.1"}
	if fmt.Sprint(v.unlocked) != fmt.Sprint(want) {
		t.Errorf("unlocked %q, want %q", v.unlocked, want)
	}
	if do(v, "POST", "/lock", ""); v.locks != 1 {
		t.Error("POST /lock did not Lock")
	}
}

func TestControlAddsKeyB(t *testing.T) {
	v := &fakeVault{}
	control := func(path, body string) *httptest.ResponseRecorder {
		return serve(ControlHandler(v), httptest.NewRequest("POST", path, strings.NewReader(body)))
	}
	if rec := control("/key-b", ""); rec.Code != http.StatusOK || rec.Body.String() != "phrase b" {
		t.Errorf("new = %d %q", rec.Code, rec.Body)
	}
	if rec := control("/key-b/confirm", `{"3":"three","24":"last"}`); rec.Code != http.StatusNoContent || v.words[3] != "three" || v.words[24] != "last" {
		t.Errorf("confirm = %d, words %v", rec.Code, v.words)
	}
	if rec := control("/key-b/confirm", "not json"); rec.Code != http.StatusBadRequest {
		t.Errorf("malformed confirm = %d", rec.Code)
	}
	for err, want := range map[error]int{vault.ErrWrongPhrase: http.StatusUnprocessableEntity, vault.ErrNoKeyB: http.StatusConflict, vault.ErrLocked: http.StatusLocked} {
		v.keyBErr = err
		if rec := control("/key-b/confirm", `{}`); rec.Code != want {
			t.Errorf("%v = %d, want %d", err, rec.Code, want)
		}
	}
}

func TestKeyCRoutes(t *testing.T) {
	v := &fakeVault{}
	for _, path := range []string{"/key-c", "/key-c/confirm", "/secure/open", "/secure/keys", "/secure/close"} {
		if rec := serve(Handler(v, app), uploadRequest("POST", path, "sealed", nil)); rec.Code != http.StatusNoContent {
			t.Errorf("POST %s = %d", path, rec.Code)
		}
	}
	if fmt.Sprint(v.keyCCalls) != "[new confirm open keys close]" {
		t.Errorf("calls %v", v.keyCCalls)
	}
	for err, want := range map[error]int{
		vault.ErrNoKeyC:                   http.StatusConflict,
		vault.ErrNeedsKeyB:                http.StatusConflict,
		keys.ErrWrongKeyC:                 http.StatusUnprocessableEntity,
		vault.ErrMalformedPhrase:          http.StatusBadRequest,
		&vault.TooManyAttempts{Wait: 4e9}: http.StatusTooManyRequests,
	} {
		v.keyCErr = err
		if rec := serve(Handler(v, app), uploadRequest("POST", "/secure/open", "sealed", nil)); rec.Code != want {
			t.Errorf("%v = %d, want %d", err, rec.Code, want)
		} else if want == http.StatusTooManyRequests && rec.Header().Get("Retry-After") != "5" {
			t.Errorf("Retry-After %q", rec.Header().Get("Retry-After"))
		}
	}
}

func TestControlAddsKeyCAndOpensSecure(t *testing.T) {
	v := &fakeVault{}
	control := func(path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest("POST", path, strings.NewReader(body))
		request.RemoteAddr = "@:0"
		return serve(ControlHandler(v), request)
	}
	if rec := control("/key-c", ""); rec.Code != http.StatusOK || rec.Body.String() != "c1\nc2" {
		t.Errorf("new = %d %q", rec.Code, rec.Body)
	}
	if rec := control("/key-c/confirm", `{"3":"three","48":"last"}`); rec.Code != http.StatusNoContent || v.words[48] != "last" {
		t.Errorf("confirm = %d, words %v", rec.Code, v.words)
	}
	if rec := control("/secure/open", "c1 words c2 words"); rec.Code != http.StatusNoContent || !strings.HasPrefix(v.openedC, "c1 words c2 words") {
		t.Errorf("open = %d, %q", rec.Code, v.openedC)
	}
	if rec := control("/secure/close", ""); rec.Code != http.StatusNoContent || v.closedC != 1 {
		t.Errorf("close = %d, closed %d", rec.Code, v.closedC)
	}
	v.keyCErr = keys.ErrWrongKeyC
	if rec := control("/secure/open", "wrong"); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("wrong phrase C = %d", rec.Code)
	}
}

func TestSessionHandlers(t *testing.T) {
	v := &fakeVault{sessionID: "abc"}
	if rec := do(v, "POST", "/session", "wrapped"); rec.Code != http.StatusCreated || rec.Body.String() != "abc" {
		t.Errorf("open = %d %s", rec.Code, rec.Body)
	}
	v.sessionErr = vault.ErrLocked
	if rec := do(v, "POST", "/session", "wrapped"); rec.Code != http.StatusLocked {
		t.Errorf("open while Locked = %d", rec.Code)
	}
	v.sessionErr = &vault.TooManySessions{Wait: 9 * time.Second}
	if rec := do(v, "POST", "/session", "wrapped"); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "10" {
		t.Errorf("open too often = %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	v.sessionErr = errors.New("bad wrap")
	if rec := do(v, "POST", "/session", "wrapped"); rec.Code != http.StatusBadRequest {
		t.Errorf("open with a bad wrap = %d", rec.Code)
	}

	request := httptest.NewRequest("DELETE", "/session", nil)
	request.Header.Set(sessionHeader, "abc")
	if rec := serve(Handler(v, app), request); rec.Code != http.StatusNoContent || len(v.ended) != 1 || v.ended[0] != "abc "+owner {
		t.Errorf("end = %d, ended %v", rec.Code, v.ended)
	}
}

func download(v Vault, byteRange string) *httptest.ResponseRecorder {
	request := httptest.NewRequest("GET", "/entries/e/versions/v", nil)
	request.Header.Set(sessionHeader, "abc")
	if byteRange != "" {
		request.Header.Set("Range", byteRange)
	}
	return serve(Handler(v, app), request)
}

func TestDownloadAsksTheVaultAndSendsWhatItSealed(t *testing.T) {
	v := &fakeVault{download: vault.Download{Start: 7, Length: 9, Size: 22, Sealed: []byte("sealed")}}
	rec := download(v, "bytes=7-15")
	if rec.Code != http.StatusOK || rec.Body.String() != "sealed" || rec.Header().Get(rangeHeader) != "7-15/22" {
		t.Fatalf("= %d %q, range %q", rec.Code, rec.Body, rec.Header().Get(rangeHeader))
	}
	want := vault.DownloadRequest{Session: "abc", Email: owner, Owner: true, Entry: "e", Version: "v", Path: "/entries/e/versions/v", Range: vault.Range{Start: 7, End: 15}}
	if v.requested != want {
		t.Errorf("asked %+v, want %+v", v.requested, want)
	}

	v.download = vault.Download{Sealed: []byte("empty")}
	if rec := download(v, ""); rec.Header().Get(rangeHeader) != "" || v.requested.Range != (vault.Range{Start: 0, End: -1}) {
		t.Errorf("empty Version: range %q, asked %+v", rec.Header().Get(rangeHeader), v.requested.Range)
	}
}

func TestDownloadStatuses(t *testing.T) {
	for err, want := range map[error]int{
		vault.ErrLocked:                   http.StatusLocked,
		vault.ErrNoSession:                http.StatusUnauthorized,
		vault.ErrNotReady:                 http.StatusServiceUnavailable,
		vault.ErrNotFound:                 http.StatusNotFound,
		vault.ErrRange:                    http.StatusRequestedRangeNotSatisfiable,
		vault.ErrContentMissing:           http.StatusGone,
		errors.New("FLOOD_WAIT, gave up"): http.StatusBadGateway,
	} {
		rec := download(&fakeVault{downloadErr: err}, "")
		if rec.Code != want {
			t.Errorf("%v: %d, want %d", err, rec.Code, want)
		}
		if want == http.StatusServiceUnavailable && rec.Header().Get("Retry-After") == "" {
			t.Error("no Retry-After while the Index rebuilds")
		}
	}
}

func TestA5xxIsLoggedWithItsRouteNotItsPath(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	download(&fakeVault{downloadErr: io.ErrUnexpectedEOF}, "")
	if line := logged.String(); !strings.Contains(line, "gateway: 502 GET /entries/{entry}/versions/{version}: unexpected EOF") {
		t.Errorf("logged %q", line)
	}
}

func TestThumbnailAsksTheVault(t *testing.T) {
	v := &fakeVault{download: vault.Download{Sealed: []byte("sealed jpeg")}}
	request := httptest.NewRequest("GET", "/entries/e/versions/v/thumbnail", nil)
	request.Header.Set(sessionHeader, "abc")
	rec := serve(Handler(v, app), request)
	want := vault.DownloadRequest{Session: "abc", Email: owner, Owner: true, Entry: "e", Version: "v", Path: "/entries/e/versions/v/thumbnail"}
	if rec.Code != http.StatusOK || rec.Body.String() != "sealed jpeg" || v.requested != want {
		t.Fatalf("= %d %q, asked %+v", rec.Code, rec.Body, v.requested)
	}
	v.downloadErr = vault.ErrNotFound
	if rec := serve(Handler(v, app), httptest.NewRequest("GET", "/entries/e/versions/v/thumbnail", nil)); rec.Code != http.StatusNotFound {
		t.Errorf("no thumbnail = %d, want 404", rec.Code)
	}
}

func TestBadRangesNeverReachTheVault(t *testing.T) {
	for _, byteRange := range []string{"bytes=-3", "bytes=0-1,3-4", "items=0-1", "bytes=4-2", "bytes=a-"} {
		v := &fakeVault{}
		if rec := download(v, byteRange); rec.Code != http.StatusRequestedRangeNotSatisfiable || v.requested.Session != "" {
			t.Errorf("%s = %d, asked the Vault: %v", byteRange, rec.Code, v.requested.Session != "")
		}
	}
}

// TestEndToEnd runs the HTTP API over a real Vault: Unlock as a browser
// does, then open a session.
func TestEndToEnd(t *testing.T) {
	key := keys.NewMasterKeys()
	unlockKey, _ := keys.NewUnlockKey()
	unlockKeys := []hpke.PrivateKey{unlockKey}
	a, b := keys.NewTransportSeeds()
	real := vault.New(vault.Config{
		KeyChecks:  keys.SealKeyChecks(key),
		UnlockKeys: func() ([]hpke.PrivateKey, error) { return unlockKeys, nil },
		TwoRootKeys: func(keys.MasterKeys) ([]byte, error) {
			unlockKeyB, _ := keys.NewUnlockKey() // made at the first Unlock, as on disk
			unlockKeys = append(unlockKeys[:1], unlockKeyB)
			return append(bytes.Clone(a), b...), nil
		},
	})
	t.Cleanup(real.Lock)

	wrapped, err := transport.WrapRecoveryPhrases(do(real, "GET", "/unlock-key", "").Body.Bytes(), key.RecoveryPhrases(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if rec := do(real, "POST", "/unlock", string(wrapped)); rec.Code != http.StatusNoContent {
		t.Fatalf("unlock = %d %s", rec.Code, rec.Body)
	}
	transportKey := do(real, "GET", "/transport-key", "").Body.Bytes()
	wrappedSecret, _, err := transport.NewHandoff(transportKey, owner)
	if err != nil {
		t.Fatal(err)
	}
	if rec := do(real, "POST", "/session", string(wrappedSecret)); rec.Code != http.StatusCreated || rec.Body.Len() == 0 {
		t.Errorf("session = %d %s", rec.Code, rec.Body)
	}
	if got := do(real, "GET", "/unlock-key", "").Body.Len(); got != 2*len(unlockKey.PublicKey().Bytes()) {
		t.Errorf("serving %d bytes of Unlock Keys after the first Unlock; want A's and B's", got)
	}
}

func TestCompartmentRoutesNameTheirCompartment(t *testing.T) {
	v := &fakeVault{}
	serveAs(guest, Handler(v, app), uploadRequest("POST", "/compartments/c1/uploads", "sealed", nil))
	if v.request.Compartment != "c1" || v.request.Owner || v.request.Email != guest {
		t.Errorf("upload asked %+v", v.request)
	}
	serve(Handler(v, app), uploadRequest("POST", "/uploads", "sealed", nil))
	if v.request.Compartment != "" || !v.request.Owner {
		t.Errorf("drive upload asked %+v", v.request)
	}
	v.requested = vault.DownloadRequest{}
	serveAs(guest, Handler(v, app), httptest.NewRequest("GET", "/compartments/c1/entries/e/versions/v", nil))
	if v.requested.Compartment != "c1" || v.requested.Path != "/compartments/c1/entries/e/versions/v" {
		t.Errorf("download asked %+v", v.requested)
	}
}

func TestUnlockPasskeyIsServedLockedAndChangedSealed(t *testing.T) {
	v := &fakeVault{status: vault.Status{Locked: true}}
	if rec := do(v, "GET", "/unlock-passkey", ""); rec.Code != http.StatusNotFound {
		t.Errorf("none = %d", rec.Code)
	}
	v.passkey = []byte(`{"credential":"Y3JlZA=="}`)
	if rec := do(v, "GET", "/unlock-passkey", ""); rec.Code != 200 || rec.Body.String() != string(v.passkey) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("stored = %d %q", rec.Code, rec.Body)
	}

	if rec := serve(Handler(v, app), uploadRequest("PUT", "/unlock-passkey", "sealed", nil)); rec.Code != http.StatusNoContent || string(v.request.Body) != "sealed" {
		t.Errorf("set = %d, body %q", rec.Code, v.request.Body)
	}
	v.passkeyErr = vault.ErrWrongPhrase
	if rec := serve(Handler(v, app), uploadRequest("PUT", "/unlock-passkey", "sealed", nil)); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("wrong phrase = %d", rec.Code)
	}
	v.passkeyErr = nil
	if rec := serve(Handler(v, app), uploadRequest("DELETE", "/unlock-passkey", "", nil)); rec.Code != http.StatusNoContent || v.passkey != nil {
		t.Errorf("remove = %d", rec.Code)
	}
}

func TestOnlyTheOwnerSeesStorageDetails(t *testing.T) {
	three := 3
	v := &fakeVault{status: vault.Status{Storage: "connected as @someone", Index: "rebuilding", Mirror: "up to date", Phrases: 2, Secure: "closed", Building: vault.Progress{Step: "journal", Done: 40, Total: 120}, Staged: staging.Usage{Versions: 3, Bytes: 2048, Cap: 4096},
		Accounts: []accounts.State{{ID: "gdrive", Journal: true, Room: 5, State: "ok"}, {ID: "old", Draining: true, State: "ok"}}, ProtectedRoom: 40, LessProtected: &three, Held: map[string]int64{"gdrive": 9, "old": 7}, Bytes: 11,
		Waits: map[string]storage.Waits{"gdrive": {Count: 2, Last: 30 * time.Second, At: time.UnixMilli(1000)}}}}
	for email, want := range map[string]string{
		owner:                  `{"accounts":[{"id":"gdrive","journal":true,"room":5,"state":"ok","used":9,"waits":{"at":1000,"count":2,"last_seconds":30}},{"draining":true,"id":"old","journal":false,"left":7,"room":0,"state":"ok","used":7}],"building":{"done":40,"step":"journal","total":120},"files_bytes":11,"index":"rebuilding","less_protected":3,"mirror":"up to date","phrases":2,"protected_room":40,"secure":"closed","staging":{"bytes":2048,"cap":4096,"files":3},"state":"unlocked","storage":"connected as @someone","stuck":0}`,
		guest:                  `{"phrases":2,"state":"unlocked"}`,
		"stranger@example.com": `{"phrases":2,"state":"unlocked"}`,
	} {
		rec := serveAs(email, Handler(v, app), httptest.NewRequest("GET", "/status", nil))
		if got := strings.TrimSpace(rec.Body.String()); got != want {
			t.Errorf("%s: /status = %s", email, got)
		}
	}

	failing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fail(w, r, errors.New("bucket obsignet-x: denied")) })
	if rec := serveAs(owner, failing, httptest.NewRequest("GET", "/", nil)); !strings.Contains(rec.Body.String(), "obsignet-x") {
		t.Errorf("the Owner's 502 = %q", rec.Body)
	}
	if rec := serveAs(guest, failing, httptest.NewRequest("GET", "/", nil)); rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "obsignet-x") {
		t.Errorf("a Guest's 502 = %d %q", rec.Code, rec.Body)
	}
}

func TestEveryResponseCarriesTheSecurityHeaders(t *testing.T) {
	v := &fakeVault{status: vault.Status{Locked: true}}
	for _, path := range []string{"/status", "/files", "/assets/missing.js"} {
		header := serve(WithHeaders(Handler(v, app)), httptest.NewRequest("GET", path, nil)).Header()
		for name, want := range map[string]string{
			"Content-Security-Policy":      apiCSP,
			"X-Content-Type-Options":       "nosniff",
			"Referrer-Policy":              "no-referrer",
			"Cross-Origin-Opener-Policy":   "same-origin",
			"Cross-Origin-Resource-Policy": "same-origin",
		} {
			if got := header.Get(name); got != want {
				t.Errorf("%s: %s = %q", path, name, got)
			}
		}
		if !strings.Contains(header.Get("Permissions-Policy"), "camera=(self)") {
			t.Errorf("%s: Permissions-Policy = %q", path, header.Get("Permissions-Policy"))
		}
	}
}

func (v *fakeVault) FinishGoogle(_ context.Context, state, code string) (string, error) {
	if id, ok := v.google[state]; ok && code == "c" {
		return id, nil
	}
	return "", errors.New("the sign-in expired")
}

// Google's redirect adds the account and sends the Owner on to the app,
// which says how it went; a Guest can't reach it (#431).
func TestGooglesRedirect(t *testing.T) {
	v := &fakeVault{google: map[string]string{"s1": "gdrive-1"}}
	for query, want := range map[string]string{
		"state=s1&code=c":              "/#account-added=gdrive-1",
		"state=old&code=c":             "/#account-error=the+sign-in+expired",
		"error=access_denied&state=s1": "/#account-error=Google%3A+access_denied",
	} {
		rec := serveAs(owner, Handler(v, app), httptest.NewRequest("GET", "/oauth/google?"+query, nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
			t.Errorf("%s: %d to %q", query, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := serveAs(guest, Handler(v, app), httptest.NewRequest("GET", "/oauth/google?state=s1&code=c", nil)); rec.Code == http.StatusSeeOther {
		t.Error("a Guest finished a Google sign-in")
	}
}
