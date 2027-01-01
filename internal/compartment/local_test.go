package compartment

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"obsignet/internal/keys"
	"obsignet/internal/storage/storagetest"
)

func TestACompartmentStagesItsJournalRecordsWhenAsked(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{Password: "2fa"}
	here := local(t)
	here.JournalDir = func(id string) string { return filepath.Join(here.Dir, id, "journal") }
	if _, err := openDrive(ctx, backend, key, nil); err != nil {
		t.Fatal(err)
	}
	created, err := Create(ctx, backend, key, here, "Wedding", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.AddGuest(ctx, "member@example.com"); err != nil {
		t.Fatal(err)
	}
	if staged, _ := os.ReadDir(here.JournalDir(created.ID)); len(staged) == 0 || created.Drive.Journal.Saving().Records == 0 {
		t.Fatalf("staged %v, Saving %+v", staged, created.Drive.Journal.Saving())
	}
	running, stop := context.WithCancel(t.Context())
	defer stop()
	go created.Drive.Journal.Run(running)
	if err := created.Drive.Journal.RecordsSettled(t.Context()); err != nil {
		t.Fatal(err)
	}
	if found, _, err := Find(ctx, backend, key, local(t)); err != nil || len(found) != 1 || len(found[0].Guests()) != 1 {
		t.Errorf("Find = %v, %v", found, err)
	}
}
