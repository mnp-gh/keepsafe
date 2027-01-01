package storagetest

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"obsignet/internal/storage"
)

// TestStore checks that the Stores newStore makes keep the storage.Store
// contract. Each call to newStore must give an empty Store.
func TestStore(t *testing.T, newStore func(t *testing.T) storage.Store) {
	t.Run("PutGet", func(t *testing.T) { testPutGet(t, newStore(t)) })
	t.Run("Missing", func(t *testing.T) { testMissing(t, newStore(t)) })
	t.Run("Delete", func(t *testing.T) { testDelete(t, newStore(t)) })
	t.Run("List", func(t *testing.T) { testList(t, newStore(t)) })
	t.Run("OutOfRange", func(t *testing.T) { testOutOfRange(t, newStore(t)) })
}

// TestNamedStore checks, beyond TestStore, that the Stores newStore makes
// ref each object by its name and replace an object put again under it.
func TestNamedStore(t *testing.T, newStore func(t *testing.T) storage.NamedStore) {
	TestStore(t, func(t *testing.T) storage.Store { return newStore(t) })
	t.Run("RefIsName", func(t *testing.T) {
		if ref := putString(t, newStore(t), "a-name", "data"); ref != "a-name" {
			t.Fatalf("Put gave ref %q, want the name", ref)
		}
	})
	t.Run("PutReplaces", func(t *testing.T) {
		store := newStore(t)
		putString(t, store, "a-name", "first")
		ref := putString(t, store, "a-name", "second!")
		listed := mustList(t, store)
		if len(listed) != 1 || listed[0].Size != 7 {
			t.Fatalf("List after a second Put = %+v, want the one object of 7 bytes", listed)
		}
		if got := mustGet(t, store, ref, 0, 7); string(got) != "second!" {
			t.Fatalf("Get = %q, want the second Put's", got)
		}
	})
}

const contractData = "0123456789"

func putString(t *testing.T, store storage.Store, name, data string) string {
	t.Helper()
	ref, err := store.Put(t.Context(), name, strings.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("Put %q: %v", name, err)
	}
	return ref
}

func mustGet(t *testing.T, store storage.Store, ref string, offset, length int64) []byte {
	t.Helper()
	data, err := store.Get(t.Context(), ref, offset, length)
	if err != nil {
		t.Fatalf("Get %q [%d, +%d): %v", ref, offset, length, err)
	}
	return data
}

func mustList(t *testing.T, store storage.Store) []storage.Object {
	t.Helper()
	listed, err := store.List(t.Context())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return listed
}

func testPutGet(t *testing.T, store storage.Store) {
	ref := putString(t, store, "object", contractData)
	for _, read := range []struct{ offset, length int64 }{{0, 10}, {3, 4}, {0, 1}, {9, 1}, {6, 4}} {
		want := contractData[read.offset : read.offset+read.length]
		if got := mustGet(t, store, ref, read.offset, read.length); !bytes.Equal(got, []byte(want)) {
			t.Errorf("Get [%d, +%d) = %q, want %q", read.offset, read.length, got, want)
		}
	}
}

func testMissing(t *testing.T, store storage.Store) {
	ref := putString(t, store, "object", contractData)
	for _, missing := range []string{ref + "0", "missing", "not a ref"} {
		if _, err := store.Get(t.Context(), missing, 0, 1); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Get %q = %v, want ErrNotFound", missing, err)
		}
	}
}

func testDelete(t *testing.T, store storage.Store) {
	ref := putString(t, store, "object", contractData)
	kept := putString(t, store, "kept", "kept")
	if err := store.Delete(t.Context(), ref); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get(t.Context(), ref, 0, 1); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := store.Delete(t.Context(), ref, "missing", "not a ref"); err != nil {
		t.Errorf("Delete of gone and malformed refs = %v, want them ignored", err)
	}
	if listed := mustList(t, store); len(listed) != 1 || listed[0].Ref != kept {
		t.Errorf("List after Delete = %+v, want only %q", listed, kept)
	}
}

func testList(t *testing.T, store storage.Store) {
	if listed := mustList(t, store); len(listed) != 0 {
		t.Fatalf("List of a new Store = %+v", listed)
	}
	data := map[string]string{"one": "1", "two": "22"}
	refs := map[string]string{}
	for name, body := range data {
		refs[name] = putString(t, store, name, body)
	}
	listed := mustList(t, store)
	if len(listed) != 2 {
		t.Fatalf("List = %+v, want 2 objects", listed)
	}
	for _, object := range listed {
		if refs[object.Name] != object.Ref || object.Size != int64(len(data[object.Name])) {
			t.Errorf("listed %+v, put as %v", object, refs)
		}
	}
}

func testOutOfRange(t *testing.T, store storage.Store) {
	ref := putString(t, store, "object", contractData)
	for _, read := range []struct{ offset, length int64 }{{9, 2}, {0, 11}, {10, 1}, {20, 5}, {-1, 2}, {2, -1}} {
		if data, err := store.Get(t.Context(), ref, read.offset, read.length); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("Get [%d, +%d) = %q, %v; want io.ErrUnexpectedEOF", read.offset, read.length, data, err)
		}
	}
}
