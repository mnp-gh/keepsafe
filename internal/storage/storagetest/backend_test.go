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
	second, secondStore, _ := backend.Create(ctx, "Photos")
	if first.ID == second.ID {
		t.Fatal("two Stores with one title share an ID")
	}
	if list, _ := backend.Stores(ctx); len(list) != 3 {
		t.Fatalf("Stores = %v, want the drive's and both created", list)
	}
	if opened, err := backend.Open(ctx, first.ID); err != nil || opened != store {
		t.Fatalf("Open = %v, %v; want the created Store", opened, err)
	}

	if err := backend.Hand(ctx, first.ID, "@guest", []byte("wrong")); !errors.Is(err, storage.ErrRefused) || backend.Owner(first.ID) != "" {
		t.Fatal("Hand with a wrong password succeeded")
	}
	if err := backend.Hand(ctx, first.ID, "@guest", []byte("2fa")); err != nil || backend.Owner(first.ID) != "@guest" {
		t.Fatalf("Hand = %v, owner %q", err, backend.Owner(first.ID))
	}

	if err := backend.Hand(ctx, first.ID, "@other", []byte("2fa")); !errors.Is(err, storage.ErrRefused) {
		t.Fatalf("second Hand = %v, want ErrRefused", err)
	}

	if err := backend.Drop(ctx, first.ID); !errors.Is(err, storage.ErrRefused) {
		t.Fatalf("Drop of a handed Store = %v, want ErrRefused", err)
	}
	if err := backend.Drop(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Open(ctx, second.ID); !errors.Is(err, storage.ErrStoreGone) {
		t.Fatalf("Open after Drop = %v", err)
	}
	if _, err := secondStore.List(ctx); !errors.Is(err, storage.ErrStoreGone) {
		t.Fatalf("List of a removed Store = %v", err)
	}
	backend.Remove(first.ID)
	if _, err := backend.Open(ctx, first.ID); !errors.Is(err, storage.ErrStoreGone) {
		t.Fatalf("Open after Remove = %v, want ErrStoreGone", err)
	}
	if err := backend.Hand(ctx, first.ID, "@other", []byte("2fa")); !errors.Is(err, storage.ErrStoreGone) {
		t.Fatalf("Hand after Remove = %v, want ErrStoreGone", err)
	}
}
