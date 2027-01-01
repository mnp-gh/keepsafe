package content_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"obsignet/internal/cache"
	"obsignet/internal/content"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// slow is a Store whose Get waits until ctx ends: an account that never answers.
type slow struct{ *storagetest.Named }

func (slow) Get(ctx context.Context, _ string, _, _ int64) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// gathering is a Store whose Get returns only once n Gets are waiting at once.
type gathering struct {
	*storagetest.Named
	arrived *sync.WaitGroup
}

func (g gathering) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	g.arrived.Done()
	g.arrived.Wait()
	return g.Named.Get(ctx, ref, offset, length)
}

// counting counts Gets.
type counting struct {
	storage.NamedStore
	gets *atomic.Int64
}

func (c counting) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	c.gets.Add(1)
	return c.NamedStore.Get(ctx, ref, offset, length)
}

func placed(t *testing.T, stores content.Stores, scheme *content.Scheme, accounts []string) ([]byte, content.Chunk) {
	t.Helper()
	sealed := make([]byte, 3000)
	rand.Read(sealed)
	chunk := content.Chunk{ID: "c", Size: int64(len(sealed))}
	if err := content.PutPlaced(t.Context(), stores, &chunk, bytes.NewReader(sealed), scheme, accounts, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	return sealed, chunk
}

// A copy that doesn't answer doesn't hold up one that does (#463).
func TestCopiesAreRaced(t *testing.T) {
	a := &storagetest.Named{}
	stores := content.Stores{Store: &storagetest.Store{}, Accounts: storagetest.Fixed{"a": a, "b": &storagetest.Named{}}}
	sealed, chunk := placed(t, stores, &content.Scheme{Copies: 2}, []string{"a", "b"})
	stores.Accounts = storagetest.Fixed{"a": slow{a}, "b": stores.Accounts.Store("b")}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if got, err := stores.GetChunk(ctx, chunk, 0, chunk.Size); err != nil || !bytes.Equal(got, sealed) {
		t.Fatalf("read %d bytes, %v", len(got), err)
	}
}

// A coded Chunk's data pieces are fetched at the same time (#463).
func TestPiecesAreFetchedAtOnce(t *testing.T) {
	plain := storagetest.Fixed{}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		plain[id] = &storagetest.Named{}
	}
	stores := content.Stores{Store: &storagetest.Store{}, Accounts: plain}
	sealed, chunk := placed(t, stores, &content.Scheme{Data: 4, Parity: 2}, []string{"a", "b", "c", "d", "e", ""})
	var arrived sync.WaitGroup
	arrived.Add(4)
	meeting := storagetest.Fixed{}
	for id, store := range plain {
		meeting[id] = gathering{store.(*storagetest.Named), &arrived}
	}
	stores.Accounts = meeting
	done := make(chan error, 1)
	go func() {
		got, err := stores.GetChunk(context.Background(), chunk, 0, chunk.Size)
		if err == nil && !bytes.Equal(got, sealed) {
			err = context.Canceled
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pieces fetched one after another")
	}
}

// What is read from the accounts is read from the cache the next time (#463).
func TestAccountReadsAreCached(t *testing.T) {
	c, err := cache.Open(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	var gets atomic.Int64
	plain := storagetest.Fixed{}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		plain[id] = counting{&storagetest.Named{}, &gets}
	}
	stores := content.Stores{Store: &storagetest.Store{}, Accounts: content.CachedAccounts(plain, "drive", c.Store)}
	sealed, chunk := placed(t, stores, &content.Scheme{Data: 4, Parity: 2}, []string{"a", "b", "c", "d", "e", ""})
	for range 2 {
		if got, err := stores.GetChunk(t.Context(), chunk, 0, chunk.Size); err != nil || !bytes.Equal(got, sealed) {
			t.Fatalf("read %d bytes, %v", len(got), err)
		}
	}
	if n := gets.Load(); n != 4 {
		t.Errorf("%d Gets from the accounts for two reads; want 4, the first only", n)
	}
	var held int64
	for _, key := range content.CacheKeys(chunk, "home", "drive", cache.Key) {
		held += c.Cached(key)
	}
	if held < chunk.Size {
		t.Errorf("cache holds %d of %d", held, chunk.Size)
	}
}
