package mirror

import (
	"context"
	"testing"

	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage/storagetest"
)

// A Storage Backend Journal Store the Journal moved away from is emptied
// for the restored one; one still holding the Journal is left alone (#546).
func TestAJournalThatMovedAwayIsReplaced(t *testing.T) {
	ctx := context.Background()
	key := keys.NewMasterKeys()
	backend := &storagetest.Backend{}
	old, err := openDrive(ctx, backend, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Record(ctx, journal.Change{Kind: journal.Create, Entry: "f", Name: "Photos", Folder: true}); err != nil {
		t.Fatal(err)
	}
	store := backend.Named(key.JournalStoreName())
	if err := emptyIfMoved(ctx, store, key); err != nil || len(mirrored(t, store)) == 0 {
		t.Fatalf("a Journal still there was emptied: %v", err)
	}
	moving := journal.Moving{Accounts: []string{"ja", "jb"}, NewState: func() journal.State { built, _ := DriveState(); return built }}
	if err := journal.MoveTo(ctx, store, &storagetest.Named{}, key.JournalKeys(), moving); err != nil {
		t.Fatal(err)
	}
	if err := emptyIfMoved(ctx, store, key); err != nil || len(mirrored(t, store)) != 0 {
		t.Errorf("a Journal that moved away is kept: %v", err)
	}
}

func mirrored(t *testing.T, store *storagetest.Store) []string {
	listed, _ := store.List(t.Context())
	var names []string
	for _, object := range listed {
		names = append(names, object.Name)
	}
	return names
}
