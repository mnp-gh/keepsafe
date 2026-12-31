package mirror

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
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

// hashingStore keeps each object's SHA-256 beside it, as R2 does in its
// metadata, and counts the HEADs.
type hashingStore struct {
	*storagetest.Store
	hashes map[string]string
	heads  int
}

func (store *hashingStore) PutHashed(ctx context.Context, name string, data io.Reader, size int64, sum string) (string, error) {
	ref, err := store.Put(ctx, name, data, size)
	if err == nil {
		store.hashes[ref] = sum
	}
	return ref, err
}

func (store *hashingStore) Hash(_ context.Context, ref string) (string, error) {
	store.heads++
	if store.Data(ref) == nil {
		return "", storage.ErrNotFound
	}
	return store.hashes[ref], nil
}

func sum(data string) string {
	hash := sha256.Sum256([]byte(data))
	return hex.EncodeToString(hash[:])
}

func TestReconcileComparesHashes(t *testing.T) {
	ctx := context.Background()
	from := &storagetest.Store{}
	to := &hashingStore{Store: &storagetest.Store{}, hashes: map[string]string{}}
	good, wrong, old, fresh, plain := put(t, from, "good", "alpha"), put(t, from, "wrong", "bravo"), put(t, from, "old", "charlie"), put(t, from, "fresh", "delta"), put(t, from, "plain", "echo")
	for _, object := range []*Object{&good, &wrong, &old, &fresh} {
		object.SHA256 = sum(string(from.Data(object.Ref)))
	}
	to.PutHashed(ctx, "good", strings.NewReader("alpha"), 5, good.SHA256)
	wrongCopy, _ := to.PutHashed(ctx, "wrong", strings.NewReader("BRAVO"), 5, sum("BRAVO")) // same size, other bytes
	to.Put(ctx, "old", strings.NewReader("charlie"), 7)                                     // put before #228: no hash
	to.Put(ctx, "plain", strings.NewReader("echo"), 4)

	behind, err := Reconcile(ctx, from, to, []Object{good, wrong, old, fresh, plain})
	if err != nil || behind != 0 {
		t.Fatalf("behind %d, %v", behind, err)
	}
	if to.heads != 3 { // good, wrong and old; plain has no known hash
		t.Errorf("%d HEADs, want 3", to.heads)
	}
	if to.Data(wrongCopy) != nil {
		t.Error("kept the copy with the wrong hash")
	}
	listed, _ := to.List(ctx)
	for _, object := range listed {
		if object.Name == "wrong" && string(to.Data(object.Ref)) != "bravo" {
			t.Errorf("wrong copied again as %q", to.Data(object.Ref))
		}
		if (object.Name == "wrong" || object.Name == "fresh") && to.hashes[object.Ref] != sum(string(to.Data(object.Ref))) {
			t.Errorf("%s put without its hash", object.Name)
		}
	}
	if got := names(t, to); !slices.Equal(got, []string{"fresh", "good", "old", "plain", "wrong"}) {
		t.Errorf("Mirror holds %v", got)
	}
}

// A Storage Backend object that doesn't match its recorded hash isn't
// copied: the Mirror keeps waiting for a good one.
func TestReconcileRefusesABadSource(t *testing.T) {
	ctx := context.Background()
	from := &storagetest.Store{}
	to := &hashingStore{Store: &storagetest.Store{}, hashes: map[string]string{}}
	bad := put(t, from, "bad", "rotten")
	bad.SHA256 = sum("pristine")
	behind, err := Reconcile(ctx, from, to, []Object{bad})
	if behind != 1 || err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("behind %d, %v", behind, err)
	}
	if got := names(t, to); len(got) != 0 {
		t.Errorf("copied %v", got)
	}
}
