package storage_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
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

type meetingStore struct {
	*storagetest.Named
	here, other chan struct{}
}

func (store meetingStore) List(ctx context.Context) ([]storage.Object, error) {
	close(store.here)
	select {
	case <-store.other:
	case <-time.After(time.Second):
		return nil, errors.New("listed alone")
	}
	return store.Named.List(ctx)
}

// Both Lists run at once: the Journal lists before every record, so one
// after the other would add the slower account's List to every Change (#577).
func TestBothListsBothAtOnce(t *testing.T) {
	inA, inB := make(chan struct{}), make(chan struct{})
	a := meetingStore{&storagetest.Named{}, inA, inB}
	b := meetingStore{&storagetest.Named{}, inB, inA}
	put(t, a.Named, "r-1", "one")
	put(t, b.Named, "r-2", "two")
	listed, err := storage.Both(a, b).List(t.Context())
	if err != nil || len(listed) != 2 {
		t.Fatalf("listed %v, %v", listed, err)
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

// A dropped Store is waited for no more, even by a Put under way, and one
// that joins gets what comes after (#554).
func TestCopiesJoinAndDrop(t *testing.T) {
	a, b, c := &storagetest.Named{}, &storagetest.Named{}, &storagetest.Named{}
	copies := storage.CopiesOn(map[string]storage.NamedStore{"a": a, "b": b, "c": c})
	c.SetDown(true)
	stored := make(chan error, 1)
	go func() {
		_, err := copies.Put(t.Context(), "r-1", strings.NewReader("one"), 3)
		stored <- err
	}()
	select {
	case err := <-stored:
		t.Fatalf("stored with one account down: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	copies.Drop("c")
	if err := <-stored; err != nil {
		t.Fatal(err)
	}
	d := &storagetest.Named{}
	copies.Join("d", d)
	put(t, copies, "r-2", "two")
	if !slices.Equal(a.Names(), []string{"r-1", "r-2"}) || !slices.Equal(d.Names(), []string{"r-2"}) {
		t.Fatalf("a %v, d %v", a.Names(), d.Names())
	}
	c.SetDown(false)
	if len(c.Names()) != 0 {
		t.Errorf("the dropped Store holds %v", c.Names())
	}
}

func TestThreeCopiesEvenOut(t *testing.T) {
	stores := map[string]storage.NamedStore{}
	for _, id := range []string{"a", "b", "c"} {
		stores[id] = &storagetest.Named{}
		put(t, stores[id], "only-"+id, id)
	}
	if err := storage.CopiesOn(stores).Even(t.Context()); err != nil {
		t.Fatal(err)
	}
	for id, store := range stores {
		if objects, _ := store.List(t.Context()); len(objects) != 3 {
			t.Errorf("%s holds %v", id, objects)
		}
	}
}
