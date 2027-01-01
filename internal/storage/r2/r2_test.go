package r2

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

func TestConfigure(t *testing.T) {
	for section, ok := range map[string]bool{
		`{"account_id":"abc","bucket":"drive"}`: true,
		`{"account_id":"abc"}`:                  false,
		`{"bucket":"drive"}`:                    false,
		`[]`:                                    false,
	} {
		if _, err := Configure(t.TempDir(), json.RawMessage(section)); (err == nil) != ok {
			t.Errorf("%s: err = %v, want ok=%v", section, err, ok)
		}
	}
}

func TestLoginThenStore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bucket := &fakeBucket{name: "drive", objects: map[string][]byte{}}
	server := httptest.NewServer(bucket)
	defer server.Close()
	settings := Settings{dataDir: t.TempDir(), endpoint: strings.TrimPrefix(server.URL, "http://"), bucket: "drive"}
	credentialKey := keys.NewMasterKeys().BackendKeys("r2")
	backend, _ := settings.New(credentialKey)

	if err := backend.Run(ctx, func(string) {}); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("Run before login: %v", err)
	}
	secret := func() (string, error) { return "the secret", nil }
	if err := backend.Login(ctx, strings.NewReader("key-id\n"), io.Discard, secret); err != nil {
		t.Fatal(err)
	}
	onDisk, _ := os.ReadFile(filepath.Join(settings.dataDir, "r2-access-key"))
	if bytes.Contains(onDisk, []byte("the secret")) {
		t.Error("access key stored in plaintext")
	}

	connected := make(chan struct{})
	go backend.Run(ctx, func(string) { close(connected) })
	<-connected
	content, err := backend.Store(ctx, "content")
	if err != nil {
		t.Fatal(err)
	}
	journal, _ := backend.Store(ctx, "journal")

	ref, err := content.Put(ctx, "chunk-1", strings.NewReader("0123456789"), 10)
	if err != nil || ref != "chunk-1" {
		t.Fatalf("Put: %q, %v", ref, err)
	}
	journal.Put(ctx, "r-1", strings.NewReader("record"), 6)
	if got, err := content.Get(ctx, ref, 3, 4); err != nil || string(got) != "3456" {
		t.Errorf("Get range: %q, %v", got, err)
	}
	if _, err := content.Get(ctx, "missing", 0, 1); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("Get missing: %v", err)
	}
	if list, err := content.List(ctx); err != nil || len(list) != 1 || list[0].Name != "chunk-1" || list[0].Ref != ref || list[0].Size != 10 {
		t.Errorf("List keeps to its Store: %+v, %v", list, err)
	}
	hashing := content.(storage.Hashing)
	if sum, err := hashing.Hash(ctx, ref); err != nil || sum != "" {
		t.Errorf("Hash of an object put without one: %q, %v", sum, err)
	}
	if _, err := hashing.PutHashed(ctx, "chunk-2", strings.NewReader("abc"), 3, "c0ffee"); err != nil {
		t.Fatal(err)
	}
	if sum, err := hashing.Hash(ctx, "chunk-2"); err != nil || sum != "c0ffee" {
		t.Errorf("Hash = %q, %v", sum, err)
	}
	if _, err := hashing.Hash(ctx, "missing"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("Hash missing: %v", err)
	}
	content.Delete(ctx, "chunk-2")
	if err := content.Delete(ctx, ref, "already-gone"); err != nil {
		t.Fatal(err)
	}
	if list, _ := content.List(ctx); len(list) != 0 {
		t.Errorf("after Delete: %+v", list)
	}

	other, _ := Settings{dataDir: settings.dataDir}.New(keys.NewMasterKeys().BackendKeys("r2"))
	if err := other.Run(ctx, func(string) {}); err == nil {
		t.Error("another drive's key opened the access key")
	}
}

// fakeBucket answers the path-style S3 calls the adapter makes, for one bucket.
type fakeBucket struct {
	name    string
	mu      sync.Mutex
	objects map[string][]byte
	hashes  map[string]string // x-amz-meta-sha256
}

func (bucket *fakeBucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bucket.mu.Lock()
	defer bucket.mu.Unlock()
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=key-id/") {
		http.Error(w, "unsigned", http.StatusForbidden)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	name, key, _ := strings.Cut(path, "/")
	if name != bucket.name {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch {
	case key == "" && r.Method == http.MethodHead:
	case key == "" && r.URL.Query().Get("list-type") == "2":
		prefix := r.URL.Query().Get("prefix")
		var keys []string
		for key := range bucket.objects {
			if strings.HasPrefix(key, prefix) {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		fmt.Fprintf(w, `<ListBucketResult><Name>%s</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>`, bucket.name, prefix, len(keys))
		for _, key := range keys {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>2026-12-15T00:00:00.000Z</LastModified><ETag>"x"</ETag><Size>%d</Size></Contents>`, key, len(bucket.objects[key]))
		}
		fmt.Fprint(w, `</ListBucketResult>`)
	case r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
			body = unchunk(body)
		}
		bucket.objects[key] = body
		if bucket.hashes == nil {
			bucket.hashes = map[string]string{}
		}
		bucket.hashes[key] = r.Header.Get("X-Amz-Meta-Sha256")
		w.Header().Set("ETag", `"x"`)
	case r.Method == http.MethodHead:
		data, ok := bucket.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if sum := bucket.hashes[key]; sum != "" {
			w.Header().Set("X-Amz-Meta-Sha256", sum)
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Header().Set("ETag", `"x"`)
		w.Header().Set("Last-Modified", "Tue, 15 Dec 2026 00:00:00 GMT")
	case r.Method == http.MethodGet:
		data, ok := bucket.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`)
			return
		}
		var start, end int
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end)
		if start >= len(data) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			fmt.Fprint(w, `<Error><Code>InvalidRange</Code><Message>not satisfiable</Message></Error>`)
			return
		}
		end = min(end, len(data)-1)
		w.Header().Set("Last-Modified", "Tue, 15 Dec 2026 00:00:00 GMT")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[start : end+1])
	case r.Method == http.MethodDelete:
		delete(bucket.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

// unchunk strips the aws-chunked framing minio-go uses when signing a
// streamed upload over plain HTTP: "<hex size>;chunk-signature=...\r\n<data>\r\n".
func unchunk(body []byte) []byte {
	var data []byte
	for len(body) > 0 {
		header, rest, _ := bytes.Cut(body, []byte("\r\n"))
		var size int
		fmt.Sscanf(string(header), "%x", &size)
		if size == 0 {
			break
		}
		data = append(data, rest[:size]...)
		body = rest[size+2:]
	}
	return data
}
