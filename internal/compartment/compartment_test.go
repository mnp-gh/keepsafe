package compartment

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"keepsafe/internal/drive"
	"keepsafe/internal/journal"
	"keepsafe/internal/keys"
	"keepsafe/internal/staging"
	"keepsafe/internal/storage"
	"keepsafe/internal/storage/storagetest"
)

func TestCreateFindAndHand(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKey()
	backend := &storagetest.Backend{Password: "2fa"}
	if _, err := drive.Open(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}

	created, err := Create(ctx, backend, key, local(t), "Wedding")
	if err != nil {
		t.Fatal(err)
	}
	if names := backend.Names(); !slices.Contains(names, "Wedding") || !slices.Contains(names, "Wedding · Journal") {
		t.Fatalf("Stores = %q", names)
	}
	if err := created.AddGuest(ctx, "member@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := created.Hand(ctx, backend, "Keeper@example.com", "@guest", "wrong"); !errors.Is(err, storage.ErrRefused) {
		t.Fatalf("Hand with a wrong password = %v", err)
	}
	if err := created.Hand(ctx, backend, "keeper@example.com", "@guest", "2fa"); err != nil {
		t.Fatal(err)
	}
	if err := created.Hand(ctx, backend, "member@example.com", "@other", "2fa"); !errors.Is(err, ErrOwned) {
		t.Fatalf("second Hand = %v, want ErrOwned", err)
	}

	// Another Unlock finds the same Compartment, Guests and all, and skips a
	// header sealed under another Master Key.
	if _, err := Create(ctx, backend, keys.NewMasterKey(), local(t), "Not ours"); err != nil {
		t.Fatal(err)
	}
	found, err := Find(ctx, backend, key, local(t))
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
		if want := "@guest"; (info.Title == "Wedding" || info.Title == "Wedding · Journal") && backend.Owner(info.ID) != want {
			t.Errorf("%s owner = %q, want %q", info.Title, backend.Owner(info.ID), want)
		}
	}
}

func TestHandRetriesOnlyWhatIsLeft(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKey()
	backend := &storagetest.Backend{Password: "2fa"}
	created, err := Create(ctx, backend, key, local(t), "Album")
	if err != nil {
		t.Fatal(err)
	}
	// The Content Store was handed but the Journal Store's Hand never ran.
	if err := backend.Hand(ctx, created.content, "@guest", "2fa"); err != nil {
		t.Fatal(err)
	}
	if err := created.Drive.Journal.Append(ctx, journal.Change{Kind: journal.Handed, Email: "guest@example.com", Store: created.content, To: "@guest"}); err != nil {
		t.Fatal(err)
	}
	if _, kept := created.Keeper(); kept {
		t.Fatal("a Keeper after half a Hand")
	}
	if err := created.Hand(ctx, backend, "guest@example.com", "@guest", "2fa"); err != nil { // handing the Content Store again would be refused
		t.Fatal(err)
	}
	if _, kept := created.Keeper(); !kept {
		t.Fatal("no Keeper after the retry")
	}
}

// local keeps Staging in the test's temporary directory.
func local(t *testing.T) Local {
	dir := t.TempDir()
	return Local{Staging: func(id string) (*staging.Staging, error) {
		return staging.Open(filepath.Join(dir, id), 1<<30, keys.MasterKey{})
	}}
}

func mustStores(t *testing.T, backend *storagetest.Backend) []storage.StoreInfo {
	infos, err := backend.Stores(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return infos
}
