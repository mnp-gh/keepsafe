package compartment

import (
	"context"
	"fmt"
	"testing"

	"obsignet/internal/index"
	"obsignet/internal/keys"
	"obsignet/internal/progress"
	"obsignet/internal/storage/storagetest"
)

// A Compartment renamed and changed while its Journal is copied keeps both
// at its new home (#612).
func TestAJournalMoveKeepsARenameMadeMeanwhile(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	if _, err := openDrive(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}
	here, accounts := withAccounts(t)
	created, err := Create(ctx, backend, key, here, "Wedding", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.AddGuest(ctx, "before@example.com"); err != nil {
		t.Fatal(err)
	}
	names := 0
	moving := progress.With(ctx, func(string, int, int) {
		names++
		if err := created.Rename(ctx, key, fmt.Sprint("Wedding ", names)); err != nil {
			t.Error(err)
		}
		if names > 1 {
			return
		}
		if err := created.AddGuest(ctx, "during@example.com"); err != nil {
			t.Error(err)
		}
	})
	var home index.Home
	if err := created.MoveJournal(moving, backend, accounts, []string{"p1", ""}, func(_ context.Context, to index.Home) error { home = to; return nil }); err != nil {
		t.Fatal(err)
	}
	if names < 4 {
		t.Fatalf("renamed only %d times during the move", names)
	}
	here.Homes = map[string]index.Home{created.ID: home}
	found, _, err := Find(ctx, backend, key, here)
	if err != nil || len(found) != 1 {
		t.Fatalf("Find = %d, %v", len(found), err)
	}
	if found[0].Name() != fmt.Sprint("Wedding ", names) || len(found[0].Guests()) != 2 {
		t.Errorf("found %q with %d Guests", found[0].Name(), len(found[0].Guests()))
	}
}
