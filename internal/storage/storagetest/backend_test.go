package storagetest

import (
	"context"
	"errors"
	"testing"

	"keepsafe/internal/storage"
)

func TestSharing(t *testing.T) {
	ctx := context.Background()
	backend := &Backend{Password: "2fa"}
	backend.Named("drive")

	first, store, err := backend.Create(ctx, "Photos")
	if err != nil {
		t.Fatal(err)
	}
	second, _, _ := backend.Create(ctx, "Photos")
	if first.ID == second.ID {
		t.Fatal("two Stores with one title share an ID")
	}
	if list, _ := backend.Stores(ctx); len(list) != 3 {
		t.Fatalf("Stores = %v, want the drive's and both created", list)
	}
	if opened, err := backend.Open(ctx, first.ID); err != nil || opened != store {
		t.Fatalf("Open = %v, %v; want the created Store", opened, err)
	}

	if err := backend.Hand(ctx, first.ID, "@guest", "wrong"); !errors.Is(err, storage.ErrRefused) || backend.Owner(first.ID) != "" {
		t.Fatal("Hand with a wrong password succeeded")
	}
	if err := backend.Hand(ctx, first.ID, "@guest", "2fa"); err != nil || backend.Owner(first.ID) != "@guest" {
		t.Fatalf("Hand = %v, owner %q", err, backend.Owner(first.ID))
	}

	if err := backend.Hand(ctx, first.ID, "@other", "2fa"); !errors.Is(err, storage.ErrRefused) {
		t.Fatalf("second Hand = %v, want ErrRefused", err)
	}

	backend.Drop(first.ID)
	if _, err := backend.Open(ctx, first.ID); !errors.Is(err, storage.ErrStoreGone) {
		t.Fatalf("Open after Drop = %v, want ErrStoreGone", err)
	}
	if err := backend.Hand(ctx, first.ID, "@other", "2fa"); !errors.Is(err, storage.ErrStoreGone) {
		t.Fatalf("Hand after Drop = %v, want ErrStoreGone", err)
	}
}
