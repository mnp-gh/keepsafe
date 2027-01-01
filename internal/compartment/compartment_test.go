package compartment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

func TestCreateAndFind(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	here := local(t)
	if _, err := openDrive(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}

	created, err := Create(ctx, backend, key, here, "Wedding", false)
	if err != nil {
		t.Fatal(err)
	}
	content, journal := created.Stores()
	if names := backend.Names(); !slices.Contains(names, content.Title) || journal.Title != content.Title+JournalSuffix ||
		len(content.Title) != 16 || slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "Wedding") }) {
		t.Fatalf("Stores = %q", names)
	}
	if err := created.AddGuest(ctx, "member@example.com"); err != nil {
		t.Fatal(err)
	}

	// Another Unlock finds the same Compartment, Guests and all, and skips a
	// header sealed under another Master Key.
	if _, err := Create(ctx, backend, keys.NewMasterKeys(), local(t), "Not ours", false); err != nil {
		t.Fatal(err)
	}
	found, _, err := Find(ctx, backend, key, here)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].ID != created.ID || found[0].Name() != "Wedding" {
		t.Fatalf("Find = %v", found)
	}
	if guests := found[0].Guests(); len(guests) != 1 || guests[0].Email != "member@example.com" {
		t.Fatalf("Guests = %+v", guests)
	}
}

func TestName(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{}
	created, err := Create(ctx, backend, key, local(t), "Wedding", false)
	if err != nil {
		t.Fatal(err)
	}
	content, journal := created.Stores()
	store, err := backend.Open(ctx, journal.ID)
	if err != nil {
		t.Fatal(err)
	}
	replaceName := func(sealed []byte) {
		t.Helper()
		objects, _ := store.List(ctx)
		for _, object := range objects {
			if object.Name == nameName {
				if err := store.Delete(ctx, object.Ref); err != nil {
					t.Fatal(err)
				}
			}
		}
		if sealed != nil {
			if _, err := store.Put(ctx, nameName, bytes.NewReader(sealed), int64(len(sealed))); err != nil {
				t.Fatal(err)
			}
		}
	}

	// A name sealed for another Compartment doesn't open: it is left out.
	other, _ := seal.Seal(key.CompartmentHeaderKeys(), keys.Epoch, nameContext("other"), []byte("Planted"))
	replaceName(other)
	if found, _, err := Find(ctx, backend, key, local(t)); err != nil || len(found) != 0 {
		t.Fatalf("Find with a foreign name = %v, %v", found, err)
	}

	// One made before ADR-0015 has no "n" and is named by its title.
	replaceName(nil)
	found, _, err := Find(ctx, backend, key, local(t))
	if err != nil || len(found) != 1 || found[0].Name() != content.Title {
		t.Fatalf("Find without a name = %v, %v", found, err)
	}
}

func TestRename(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{}
	created, err := Create(ctx, backend, key, local(t), "Wedding", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Rename(ctx, key, "Holidays"); err != nil || created.Name() != "Holidays" {
		t.Fatalf("Rename = %v, name %q", err, created.Name())
	}
	_, journal := created.Stores()
	store, _ := backend.Open(ctx, journal.ID)
	names := func() (n int) {
		objects, _ := store.List(ctx)
		for _, object := range objects {
			if object.Name == nameName {
				n++
			}
		}
		return n
	}
	if n := names(); n != 1 {
		t.Fatalf("%d names after Rename, want the new one only", n)
	}
	if found, _, err := Find(ctx, backend, key, local(t)); err != nil || len(found) != 1 || found[0].Name() != "Holidays" {
		t.Fatalf("Find after Rename = %v, %v", found, err)
	}

	// A rename that broke off before deleting the old name: the newest wins.
	clock := time.Now().Add(time.Hour)
	store.(*storagetest.Store).Now = func() time.Time { return clock }
	if err := put(ctx, store, key.CompartmentNameKeys(), nameName, nameContext(created.ID), []byte("Newest")); err != nil {
		t.Fatal(err)
	}
	if found, _, err := Find(ctx, backend, key, local(t)); err != nil || len(found) != 1 || found[0].Name() != "Newest" || names() != 2 {
		t.Fatalf("Find with two names = %v, %v", found, err)
	}

	// One made before ADR-0015 gets its first sealed name.
	objects, _ := store.List(ctx)
	for _, object := range objects {
		if object.Name == nameName {
			store.Delete(ctx, object.Ref)
		}
	}
	found, _, _ := Find(ctx, backend, key, local(t))
	if err := found[0].Rename(ctx, key, "Sealed now"); err != nil || names() != 1 {
		t.Fatalf("Rename of an older one = %v, %d names", err, names())
	}
	if found, _, _ := Find(ctx, backend, key, local(t)); found[0].Name() != "Sealed now" {
		t.Fatalf("older one after Rename = %q", found[0].Name())
	}
}

// local keeps Staging in the test's temporary directory.
func local(t *testing.T) Local {
	dir := t.TempDir()
	return Local{Dir: dir, Staging: func(id string) (*staging.Staging, error) {
		return staging.Open(filepath.Join(dir, id, "staging"), 1<<30, keys.MasterKeys{})
	}}
}

func mustStores(t *testing.T, backend *storagetest.Backend) []storage.StoreInfo {
	infos, err := backend.Stores(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return infos
}

func TestShred(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	here := local(t)

	// The Storage Account deletes both channels.
	unshared, err := Create(ctx, backend, key, here, "Unshared", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := unshared.Shred(ctx, backend, here.Dir); err != nil {
		t.Fatal(err)
	}
	if names := backend.Names(); len(names) != 0 {
		t.Errorf("Stores left: %q", names)
	}
	if _, err := os.Stat(filepath.Join(here.Dir, unshared.ID)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("local directory left: %v", err)
	}

	// Channels handed over before Keepers were removed (#485) stay, emptied.
	kept, err := Create(ctx, backend, key, here, "Kept", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{kept.content, kept.journalID} {
		if err := backend.Hand(ctx, id, "@keeper", []byte("2fa")); err != nil {
			t.Fatal(err)
		}
	}
	if err := kept.Shred(ctx, backend, here.Dir); err != nil {
		t.Fatal(err)
	}
	keptContent, keptJournal := kept.Stores()
	for _, info := range []storage.StoreInfo{keptContent, keptJournal} {
		store, err := backend.Open(ctx, info.ID)
		if err != nil {
			t.Fatal(err)
		}
		if objects, _ := store.List(ctx); len(objects) != 0 {
			t.Errorf("%s holds %d objects", info.Title, len(objects))
		}
	}
	if found, _, _ := Find(ctx, backend, key, here); len(found) != 0 {
		t.Errorf("found after a Shred: %v", found)
	}
}

func TestAShredInTheStorageBackendIsNoticed(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	here := local(t)
	opened, err := Create(ctx, backend, key, here, "Album", false)
	if err != nil {
		t.Fatal(err)
	}
	contentStore, _ := backend.Open(ctx, opened.content)
	contentStore.Put(ctx, "chunk", strings.NewReader("x"), 1)

	backend.Remove(opened.journalID) // someone deletes the Journal channel
	if gone, err := opened.Gone(ctx, backend); !gone || err != nil {
		t.Fatalf("Gone = %v, %v", gone, err)
	}
	if err := opened.AddGuest(ctx, "late@example.com"); err == nil {
		t.Fatal("writing to a deleted Journal succeeded")
	}
	select {
	case <-opened.Failed():
	default:
		t.Error("a failed write wasn't signalled")
	}

	// A later Unlock finds nothing, and cleans up what is left.
	found, _, err := Find(ctx, backend, key, here)
	if err != nil || len(found) != 0 {
		t.Fatalf("Find = %v, %v", found, err)
	}
	if err := Vanished(ctx, backend, key, here, found); err != nil {
		t.Fatal(err)
	}
	if names := backend.Names(); len(names) != 0 {
		t.Errorf("Stores left: %q", names)
	}
	if _, err := os.Stat(filepath.Join(here.Dir, opened.ID)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("local directory left: %v", err)
	}
}

func TestGuestReadsTheOldBackendIDName(t *testing.T) {
	var guest Guest
	if err := json.Unmarshal([]byte(`{"email":"a@example.com","telegram":"42","handed":["s1"]}`), &guest); err != nil {
		t.Fatal(err)
	}
	if guest.Email != "a@example.com" || guest.BackendID != "42" || !slices.Equal(guest.Handed, []string{"s1"}) {
		t.Errorf("old JSON read as %+v", guest)
	}
	written, err := json.Marshal(guest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), `"backend_id":"42"`) || strings.Contains(string(written), "telegram") {
		t.Errorf("written as %s", written)
	}
	if err := json.Unmarshal([]byte(`{"email":"a@example.com","backend_id":"7"}`), &guest); err != nil || guest.BackendID != "7" {
		t.Errorf("new JSON read as %+v, %v", guest, err)
	}
}
