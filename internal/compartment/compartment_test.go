package compartment

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"keepsafe/internal/drive"
	"keepsafe/internal/journal"
	"keepsafe/internal/keys"
	"keepsafe/internal/seal"
	"keepsafe/internal/staging"
	"keepsafe/internal/storage"
	"keepsafe/internal/storage/storagetest"
)

func TestCreateFindAndHand(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	here := local(t)
	if _, err := drive.Open(ctx, backend, key, nil); err != nil {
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
	if err := created.Hand(ctx, backend, "Keeper@example.com", "@guest", []byte("wrong")); !errors.Is(err, storage.ErrRefused) {
		t.Fatalf("Hand with a wrong password = %v", err)
	}
	if err := created.Hand(ctx, backend, "keeper@example.com", "@guest", []byte("2fa")); err != nil {
		t.Fatal(err)
	}
	if err := created.Hand(ctx, backend, "member@example.com", "@other", []byte("2fa")); !errors.Is(err, ErrOwned) {
		t.Fatalf("second Hand = %v, want ErrOwned", err)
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
	keeper, kept := found[0].Keeper()
	if !kept || keeper.Email != "Keeper@example.com" || keeper.Telegram != "@guest" || len(found[0].Guests()) != 2 {
		t.Fatalf("Keeper = %+v %v, Guests = %+v", keeper, kept, found[0].Guests())
	}
	for _, info := range mustStores(t, backend) {
		if want := "@guest"; (info.ID == content.ID || info.ID == journal.ID) && backend.Owner(info.ID) != want {
			t.Errorf("%s owner = %q, want %q", info.Title, backend.Owner(info.ID), want)
		}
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

func TestHandRetriesOnlyWhatIsLeft(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	created, err := Create(ctx, backend, key, local(t), "Album", false)
	if err != nil {
		t.Fatal(err)
	}
	// The Content Store was handed but the Journal Store's Hand never ran.
	if err := backend.Hand(ctx, created.content, "@guest", []byte("2fa")); err != nil {
		t.Fatal(err)
	}
	if err := created.Drive.Journal.Append(ctx, journal.Change{Kind: journal.Handed, Email: "guest@example.com", Store: created.content, To: "@guest"}); err != nil {
		t.Fatal(err)
	}
	if _, kept := created.Keeper(); kept {
		t.Fatal("a Keeper after half a Hand")
	}
	if err := created.Hand(ctx, backend, "guest@example.com", "@guest", []byte("2fa")); err != nil { // handing the Content Store again would be refused
		t.Fatal(err)
	}
	if _, kept := created.Keeper(); !kept {
		t.Fatal("no Keeper after the retry")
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

	// Without a Keeper, the Storage Account deletes both channels.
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

	// With a Keeper, both channels stay, emptied.
	kept, err := Create(ctx, backend, key, here, "Kept", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := kept.Hand(ctx, backend, "keeper@example.com", "@keeper", []byte("2fa")); err != nil {
		t.Fatal(err)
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

	backend.Remove(opened.journalID) // the Keeper deletes the Journal channel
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
