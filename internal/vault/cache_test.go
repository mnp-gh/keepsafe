package vault

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"keepsafe/internal/cache"
	"keepsafe/internal/keys"
	"keepsafe/internal/storage"
	"keepsafe/internal/transport"
)

func TestReadsGoThroughTheCacheAndSurviveABadBlock(t *testing.T) {
	v := newVault(t)
	dir := t.TempDir()
	readCache, err := cache.Open(dir, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	v.cache = readCache
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKey) storage.Backend { return fake }
	v.unlock(v.master.RecoveryPhrase(), "a")
	<-fake.connected

	version := v.storeFile(t, "f", "hello, cached world")
	id, secret := v.openSession(t)
	open := func() string {
		got, err := v.download(t, id, "f", version, Range{Start: 0, End: -1})
		if err != nil {
			t.Fatal(err)
		}
		plaintext, err := transport.OpenDownload(secret, "/entries/f/versions/"+version.ID, version.ID, 0, got.Sealed)
		if err != nil {
			t.Fatal(err)
		}
		return string(plaintext)
	}
	if got := open(); got != "hello, cached world" {
		t.Fatalf("first read %q", got)
	}
	cached, _ := filepath.Glob(filepath.Join(dir, "*.data"))
	if len(cached) != 1 {
		t.Fatalf("cached %d Chunks", len(cached))
	}

	os.WriteFile(cached[0], []byte(strings.Repeat("x", 200)), 0o600) // a bad block
	if got := open(); got != "hello, cached world" {
		t.Errorf("read after a bad block %q", got)
	}
}

func TestUnlockDropsCachedChunksNoVersionRefersTo(t *testing.T) {
	v := newVault(t)
	dir := t.TempDir()
	v.cache, _ = cache.Open(dir, 1<<30)
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKey) storage.Backend { return fake }
	v.unlock(v.master.RecoveryPhrase(), "a")
	<-fake.connected

	orphan, _ := v.drive.Content.Put(t.Context(), "orphan", strings.NewReader("sealed"), 6)
	v.drive.Content.Get(t.Context(), orphan, 0, 6)
	if cached, _ := filepath.Glob(filepath.Join(dir, "*.data")); len(cached) != 1 {
		t.Fatalf("cached %d Chunks", len(cached))
	}

	stopped := fake.stopped
	v.Lock()
	<-stopped
	fake.connected, fake.stopped = make(chan struct{}), make(chan struct{})
	v.unlock(v.master.RecoveryPhrase(), "a")
	<-fake.connected
	if cached, _ := filepath.Glob(filepath.Join(dir, "*.data")); len(cached) != 0 {
		t.Errorf("after Unlock, %d unreferenced Chunks still cached", len(cached))
	}
}
