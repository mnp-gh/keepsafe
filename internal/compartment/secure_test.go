package compartment

import (
	"context"
	"errors"
	"testing"

	"keepsafe/internal/drive"
	"keepsafe/internal/keys"
	"keepsafe/internal/seal"
	"keepsafe/internal/storage/storagetest"
)

// A secure Compartment is found Closed without C, its name unreadable, and
// opens with C, sealed in suite 2 throughout.
func TestSecureCompartmentIsClosedWithoutC(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	withC := key.WithC(keys.NewMasterKeyC())
	backend := &storagetest.Backend{}
	if _, err := drive.Open(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(ctx, backend, key, local(t), "Diaries", true); !errors.Is(err, ErrNeedsC) {
		t.Fatalf("secure without C = %v", err)
	}
	if _, err := Create(ctx, backend, withC, local(t), "Photos", false); !errors.Is(err, ErrNeedsC) {
		t.Fatalf("ordinary with C = %v", err)
	}
	created, err := Create(ctx, backend, withC, local(t), "Diaries", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Rename(ctx, key, "Journals"); !errors.Is(err, ErrNeedsC) {
		t.Fatalf("Rename of a secure one without C = %v", err)
	}
	if err := created.Rename(ctx, withC, "Diaries"); err != nil {
		t.Fatal(err)
	}
	if !created.Secure() || created.Name() != "Diaries" {
		t.Fatalf("Secure %v, name %q", created.Secure(), created.Name())
	}
	if err := created.AddGuest(ctx, "member@example.com"); err != nil {
		t.Fatal(err)
	}
	objects, _ := created.journal.List(ctx)
	for _, object := range objects {
		sealed, _ := created.journal.Get(ctx, object.Ref, 0, 2)
		want := uint8(seal.SuiteKeccak)
		if object.Name == headerName {
			want = seal.SuiteAESGCMXChaCha // found without C
		}
		if sealed[1] != want {
			t.Errorf("%q sealed in suite %d, want %d", object.Name, sealed[1], want)
		}
	}

	found, closed, err := Find(ctx, backend, key, local(t))
	if err != nil || len(found) != 0 || len(closed) != 1 || closed[0].ID != created.ID {
		t.Fatalf("Find = %d open, %d closed, %v", len(found), len(closed), err)
	}
	if _, err := OpenClosed(ctx, key, local(t), closed[0]); !errors.Is(err, ErrNeedsC) {
		t.Errorf("opened without C: %v", err)
	}
	if _, err := OpenClosed(ctx, key.WithC(keys.NewMasterKeyC()), local(t), closed[0]); err == nil {
		t.Error("opened with another C")
	}
	opened, err := OpenClosed(ctx, withC, local(t), closed[0])
	if err != nil {
		t.Fatal(err)
	}
	if opened.Name() != "Diaries" || !opened.Secure() || !opened.HasGuest("member@example.com") || opened.Closed().ID != created.ID {
		t.Fatalf("reopened as %q, Secure %v", opened.Name(), opened.Secure())
	}
}
