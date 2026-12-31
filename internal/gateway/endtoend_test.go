package gateway

import (
	"bytes"
	"crypto/hpke"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"keepsafe/internal/keys"
	"keepsafe/internal/seal"
	"keepsafe/internal/staging"
	"keepsafe/internal/storage"
	"keepsafe/internal/storage/storagetest"
	"keepsafe/internal/transport"
	"keepsafe/internal/vault"
)

// browser is the web app's side of one session, speaking HTTP to a Handler
// over the real Vault.
type browser struct {
	t       *testing.T
	handler http.Handler
	session string
	secret  []byte
	calls   int
}

func (b *browser) request(method, path string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, bytes.NewReader(body))
	request.Header.Set(sessionHeader, b.session)
	for name, value := range header {
		request.Header.Set(name, value)
	}
	return serve(b.handler, request)
}

// sealed sends body sealed for this session and opens the answer into out.
func (b *browser) sealed(method, path string, body any, want int, out any) {
	b.t.Helper()
	b.calls++
	id := fmt.Sprint("r", b.calls)
	plaintext, _ := json.Marshal(body)
	sealedBody, err := transport.SealRequest(b.secret, id, method, path, plaintext)
	if err != nil {
		b.t.Fatal(err)
	}
	rec := b.request(method, path, sealedBody, map[string]string{requestHeader: id})
	if rec.Code != want {
		b.t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
	}
	opened, err := transport.OpenResponse(b.secret, id, method, path, rec.Body.Bytes())
	if err != nil {
		b.t.Fatalf("%s %s: opening the answer: %v", method, path, err)
	}
	if err := json.Unmarshal(opened, out); err != nil {
		b.t.Fatalf("%s %s: %v in %s", method, path, err, opened)
	}
}

// TestEndToEndUploadStoredDownload drives the HTTP path the web app takes
// against the real Vault and an in-memory Storage Account: Unlock, open a
// session, upload in two Parts, wait until Stored, then download ranges and
// open them with the session.
func TestEndToEndUploadStoredDownload(t *testing.T) {
	key := keys.NewMasterKeys()
	unlockKey, _ := keys.NewUnlockKey()
	unlockKeys := []hpke.PrivateKey{unlockKey}
	a, b := keys.NewTransportSeeds()
	backend := &storagetest.Backend{}
	dir, err := os.MkdirTemp("", "gateway-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	// Background work may still be finishing after Lock; a leftover temp
	// directory is no failure.
	t.Cleanup(func() { os.RemoveAll(dir) })
	real := vault.New(vault.Config{
		KeyChecks:  keys.SealKeyChecks(key),
		UnlockKeys: func() ([]hpke.PrivateKey, error) { return unlockKeys, nil },
		TwoRootKeys: func(keys.MasterKeys) ([]byte, error) {
			unlockKeyB, _ := keys.NewUnlockKey()
			unlockKeys = append(unlockKeys[:1], unlockKeyB)
			return append(bytes.Clone(a), b...), nil
		},
		NewBackend: func(keys.MasterKeys) storage.Backend { return backend },
		NewStaging: func(key keys.MasterKeys, compartment string) (*staging.Staging, error) {
			return staging.Open(filepath.Join(dir, "staging"+compartment), 1<<30, key)
		},
		CompartmentsDir: filepath.Join(dir, "compartments"),
	})
	t.Cleanup(real.Lock)
	handler := Handler(real, app)

	// Unlock, as the web app does: the phrases wrapped to the Unlock Key.
	wrapped, err := transport.WrapRecoveryPhrases(do(real, "GET", "/unlock-key", "").Body.Bytes(), key.RecoveryPhrases(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if rec := do(real, "POST", "/unlock", string(wrapped)); rec.Code != http.StatusNoContent {
		t.Fatalf("unlock = %d %s", rec.Code, rec.Body)
	}
	waitFor(t, "the Index", func() bool { return strings.Contains(do(real, "GET", "/status", "").Body.String(), `"index":"ready"`) })

	// Open a session.
	wrappedSecret, secret, err := transport.NewHandoff(do(real, "GET", "/transport-key", "").Body.Bytes(), owner)
	if err != nil {
		t.Fatal(err)
	}
	rec := do(real, "POST", "/session", string(wrappedSecret))
	if rec.Code != http.StatusCreated {
		t.Fatalf("session = %d %s", rec.Code, rec.Body)
	}
	browse := &browser{t: t, handler: handler, session: rec.Body.String(), secret: secret}

	// Upload in two Parts. The first ends mid-segment, so Parts and sealed
	// segments don't line up.
	data := make([]byte, 3*seal.SegmentSize+1000)
	rand.Read(data)
	copy(data[5000:], "a marker no Store may hold in the clear")
	var created struct {
		Upload string `json:"upload"`
		Entry  string `json:"entry"`
	}
	browse.sealed("POST", "/uploads", map[string]any{"parent": "", "name": "photo.jpg", "size": len(data)}, http.StatusCreated, &created)
	split := int64(seal.SegmentSize + 4321)
	for _, part := range [][2]int64{{0, split}, {split, int64(len(data))}} {
		sealedPart, err := transport.SealUploadPart(secret, created.Upload, part[0], data[part[0]:part[1]])
		if err != nil {
			t.Fatal(err)
		}
		rec := browse.request("PATCH", "/uploads/"+created.Upload, sealedPart, map[string]string{offsetHeader: strconv.FormatInt(part[0], 10)})
		if rec.Code != http.StatusNoContent || rec.Header().Get(offsetHeader) != strconv.FormatInt(part[1], 10) {
			t.Fatalf("Part at %d = %d, offset %q: %s", part[0], rec.Code, rec.Header().Get(offsetHeader), rec.Body)
		}
	}

	// Wait until the listing says Stored.
	var version string
	waitFor(t, "Stored", func() bool {
		var page struct {
			Entries []struct {
				ID, State, Version string
				Size               int64
			} `json:"entries"`
		}
		browse.sealed("POST", "/entries/root/children", map[string]any{}, http.StatusOK, &page)
		for _, entry := range page.Entries {
			if entry.ID == created.Entry && entry.State == "stored" && entry.Size == int64(len(data)) {
				version = entry.Version
				return true
			}
		}
		return false
	})

	// Nothing Stored holds the file in the clear.
	scanned := 0
	for _, name := range backend.Names() {
		store := backend.Named(name)
		objects, _ := store.List(t.Context())
		for _, object := range objects {
			scanned++
			if bytes.Contains(store.Data(object.Ref), []byte("a marker no Store may hold")) {
				t.Fatalf("Store %s holds plaintext", name)
			}
		}
	}
	if scanned == 0 {
		t.Fatal("nothing was Stored")
	}

	// Download ranges across a sealed segment's edge, across the Parts'
	// edge, the tail, and the whole file, and open each with the session.
	path := "/entries/" + created.Entry + "/versions/" + version
	size := int64(len(data))
	for _, r := range [][2]int64{
		{seal.SegmentSize - 10, seal.SegmentSize + 10},
		{split - 100, split + 100},
		{size - 7, size - 1},
		{0, size - 1},
	} {
		rec := browse.request("GET", path, nil, map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", r[0], r[1])})
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %d-%d = %d %s", r[0], r[1], rec.Code, rec.Body)
		}
		if got, want := rec.Header().Get(rangeHeader), fmt.Sprintf("%d-%d/%d", r[0], r[1], size); got != want {
			t.Errorf("range header %q, want %q", got, want)
		}
		opened, err := transport.OpenDownload(secret, path, version, r[0], rec.Body.Bytes())
		if err != nil || !bytes.Equal(opened, data[r[0]:r[1]+1]) {
			t.Errorf("GET %d-%d opened %d bytes, %v; want the uploaded bytes", r[0], r[1], len(opened), err)
		}
	}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}
