package vault

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obsignet/internal/cache"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/transport"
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
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	v.unlock(v.master.RecoveryPhrases(), "a")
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
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	v.unlock(v.master.RecoveryPhrases(), "a")
	<-fake.connected
	v.waitOpen(t)

	orphan, _ := v.current().drive.Content.Put(t.Context(), "orphan", strings.NewReader("sealed"), 6)
	v.current().drive.Content.Get(t.Context(), orphan, 0, 6)
	if cached, _ := filepath.Glob(filepath.Join(dir, "*.data")); len(cached) != 1 {
		t.Fatalf("cached %d Chunks", len(cached))
	}

	stopped := fake.stopped
	v.Lock()
	<-stopped
	fake.connected, fake.stopped = make(chan struct{}), make(chan struct{})
	v.unlock(v.master.RecoveryPhrases(), "a")
	<-fake.connected
	v.waitOpen(t)
	if cached, _ := filepath.Glob(filepath.Join(dir, "*.data")); len(cached) != 0 {
		t.Errorf("after Unlock, %d unreferenced Chunks still cached", len(cached))
	}
}

func TestListingSaysHowMuchIsCached(t *testing.T) {
	v := newVault(t)
	readCache, err := cache.Open(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	v.cache = readCache
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	v.unlock(v.master.RecoveryPhrases(), "a")
	<-fake.connected

	version := v.storeFile(t, "f", "hello, cached world")
	v.storeFile(t, "empty", "")
	b := v.browser(t)
	b.mkdir(t, "root", "Docs")
	hold := make(chan struct{})
	fake.hold.Store(&hold)
	defer close(hold)
	staged := b.upload(t, map[string]any{"name": "s.txt"}, "staged")
	cached := func(entry string) *float64 { return b.listed(t, entry).Cached }

	if got := cached("f"); got == nil || *got != 0 {
		t.Errorf("before a read: %v", got)
	}
	if _, err := v.download(t, b.id, "f", version, Range{Start: 0, End: -1}); err != nil {
		t.Fatal(err)
	}
	if got := cached("f"); got == nil || *got != 1 {
		t.Errorf("after a read: %v", got)
	}
	if got := cached("empty"); got == nil || *got != 1 {
		t.Errorf("empty file: %v", got)
	}
	if got := cached(string(staged.Entry)); got == nil || *got != 1 {
		t.Errorf("staged file: %v", got)
	}
	for _, listed := range b.list(t, "root", nil, 0).Entries {
		if listed.Folder && listed.Cached != nil {
			t.Errorf("folder: %v", *listed.Cached)
		}
	}
}
