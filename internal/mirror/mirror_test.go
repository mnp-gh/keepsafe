package mirror

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"keepsafe/internal/storage"
	"keepsafe/internal/storage/storagetest"
)

func put(t *testing.T, store storage.Store, name, data string) Object {
	t.Helper()
	ref, err := store.Put(context.Background(), name, strings.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return Object{Name: name, Ref: ref, Size: int64(len(data))}
}

func names(t *testing.T, store storage.Store) []string {
	t.Helper()
	listed, err := store.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, object := range listed {
		names = append(names, object.Name)
	}
	slices.Sort(names)
	return names
}

func TestReconcileCopiesMissingAndDeletesUnwanted(t *testing.T) {
	ctx := context.Background()
	from, to := &storagetest.Store{}, &storagetest.Store{}
	a, b := put(t, from, "a", "alpha"), put(t, from, "b", "bravo")
	put(t, to, "a", "alpha")
	stale := put(t, to, "gone", "purged")

	behind, err := Reconcile(ctx, from, to, []Object{a, b, b})
	if err != nil || behind != 0 {
		t.Fatalf("behind %d, %v", behind, err)
	}
	if got := names(t, to); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("Mirror holds %v", got)
	}
	if to.Data(stale.Ref) != nil {
		t.Error("unwanted object kept")
	}
	listed, _ := to.List(ctx)
	for _, object := range listed {
		if object.Name == "b" && string(to.Data(object.Ref)) != "bravo" {
			t.Errorf("copied %q", to.Data(object.Ref))
		}
	}

	if _, err := Reconcile(ctx, from, to, nil); err != nil || len(names(t, to)) != 0 {
		t.Errorf("unmarking everything left %v, %v", names(t, to), err)
	}
}

func TestReconcileSkipsWhatTheStorageBackendLost(t *testing.T) {
	ctx := context.Background()
	from, to := &storagetest.Store{}, &storagetest.Store{}
	a := put(t, from, "a", "alpha")
	lost := Object{Name: "lost", Ref: "999", Size: 4}
	b := put(t, from, "b", "bravo")
	put(t, to, "old", "unwanted")

	behind, err := Reconcile(ctx, from, to, []Object{a, lost, b})
	if !errors.Is(err, storage.ErrNotFound) || behind != 1 {
		t.Errorf("behind %d, %v; want 1 and ErrNotFound", behind, err)
	}
	if got := names(t, to); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("Mirror holds %v", got)
	}
}

func TestReconcileReplacesATornCopy(t *testing.T) {
	ctx := context.Background()
	from, to := &storagetest.Store{}, &storagetest.Store{}
	a := put(t, from, "a", "alpha")
	torn := put(t, to, "a", "al")

	behind, err := Reconcile(ctx, from, to, []Object{a})
	if err != nil || behind != 0 {
		t.Fatalf("behind %d, %v", behind, err)
	}
	listed, _ := to.List(ctx)
	if len(listed) != 1 || string(to.Data(listed[0].Ref)) != "alpha" || to.Data(torn.Ref) != nil {
		t.Errorf("Mirror holds %v", listed)
	}
}
