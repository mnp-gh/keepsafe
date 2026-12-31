package storage_test

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"keepsafe/internal/storage"
	"keepsafe/internal/storage/storagetest"
)

func put(t *testing.T, store storage.Store, name, body string) {
	t.Helper()
	if _, err := store.Put(t.Context(), name, strings.NewReader(body), int64(len(body))); err != nil {
		t.Fatal(err)
	}
}

func TestBothHoldsEachObject(t *testing.T) {
	a, b := &storagetest.Named{}, &storagetest.Named{}
	both := storage.Both(a, b)
	put(t, both, "r-1", "one")
	if !slices.Equal(a.Names(), []string{"r-1"}) || !slices.Equal(b.Names(), []string{"r-1"}) {
		t.Fatalf("a %v, b %v", a.Names(), b.Names())
	}

	a.SetDown(true)
	got, err := both.Get(t.Context(), "r-1", 0, 3)
	if err != nil || string(got) != "one" {
		t.Fatalf("Get with one down: %q, %v", got, err)
	}
	listed, err := both.List(t.Context())
	if err != nil || len(listed) != 1 {
		t.Fatalf("List with one down: %v, %v", listed, err)
	}
	if err := both.Reachable(t.Context()); err == nil {
		t.Fatal("Reachable with one down")
	}
}

// A Put waits for an account that can't be reached, rather than leave the
// two different, and gives up only when its context ends.
func TestBothPutWaitsForBoth(t *testing.T) {
	a, b := &storagetest.Named{}, &storagetest.Named{}
	both := storage.Both(a, b)
	b.SetDown(true)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		b.SetDown(false)
	}()
	put(t, both, "r-1", "one")
	if !slices.Equal(b.Names(), []string{"r-1"}) {
		t.Fatalf("b holds %v", b.Names())
	}

	b.SetDown(true)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := both.Put(ctx, "r-2", bytes.NewReader([]byte("two")), 3); err == nil {
		t.Fatal("Put counted with one account down")
	}
}

func TestBothEvensOut(t *testing.T) {
	a, b := &storagetest.Named{}, &storagetest.Named{}
	put(t, a, "r-1", "one")
	put(t, a, "r-2", "two")
	put(t, b, "r-1", "one")
	put(t, b, "s-1", "snap")
	both := storage.Both(a, b)
	listed, err := both.List(t.Context())
	if err != nil || len(listed) != 3 {
		t.Fatalf("List merges by name: %v, %v", listed, err)
	}
	if err := both.Even(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"r-1", "r-2", "s-1"}
	if !slices.Equal(a.Names(), want) || !slices.Equal(b.Names(), want) {
		t.Fatalf("a %v, b %v", a.Names(), b.Names())
	}
}
