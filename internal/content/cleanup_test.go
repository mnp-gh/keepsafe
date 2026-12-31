package content

import (
	"bytes"
	"testing"
	"time"

	"keepsafe/internal/keys"
	"keepsafe/internal/storage/storagetest"
)

func TestCleanupDeletesOldOrphansOnly(t *testing.T) {
	now := time.Now()
	contentStore, key := &storagetest.Store{Now: func() time.Time { return now }}, keys.NewMasterKeys()
	kept := store(t, contentStore, key, pattern(100))
	// An upload interrupted before its Journal Record was written.
	interrupted, _ := contentStore.Put(ctx, "orphan", bytes.NewReader([]byte("sealed")), 6)

	now = now.Add(time.Hour)
	if _, err := Cleanup(ctx, Stores{Store: contentStore}, []Version{kept}, now); err != nil {
		t.Fatal(err)
	}
	if contentStore.Data(interrupted) == nil {
		t.Fatal("deleted an orphan that may still get its record")
	}

	now = now.Add(OrphanAge)
	if _, err := Cleanup(ctx, Stores{Store: contentStore}, []Version{kept}, now); err != nil {
		t.Fatal(err)
	}
	if contentStore.Data(interrupted) != nil {
		t.Error("orphan older than a day kept")
	}
	if contentStore.Data(kept.Chunks[0].Ref) == nil {
		t.Error("deleted a Chunk a Version refers to")
	}
}

func TestCleanupReportsDamagedVersionsAndDeletesNothing(t *testing.T) {
	smallChunks(t)
	now := time.Now()
	contentStore, key := &storagetest.Store{Now: func() time.Time { return now }}, keys.NewMasterKeys()
	healthy := store(t, contentStore, key, pattern(10))
	broken := store(t, contentStore, key, pattern(int(2*chunkPlaintext)))
	contentStore.Delete(ctx, broken.Chunks[0].Ref) // deleted by hand in the backend

	damaged, err := Cleanup(ctx, Stores{Store: contentStore}, []Version{healthy, broken}, now.Add(2*OrphanAge))
	if err != nil {
		t.Fatal(err)
	}
	if len(damaged) != 1 || damaged[0].ID != broken.ID {
		t.Errorf("damaged = %v, want only the Version with the missing Chunk", damaged)
	}
	if contentStore.Data(broken.Chunks[1].Ref) == nil {
		t.Error("deleted the damaged Version's remaining Chunk")
	}
}

func TestCleanupKeepsChunksOnlyARestoredVersionUses(t *testing.T) {
	now := time.Now()
	contentStore, key := &storagetest.Store{Now: func() time.Time { return now }}, keys.NewMasterKeys()
	original := store(t, contentStore, key, pattern(100))

	// The original has Expired; only its restored copy is left in the Index.
	if _, err := Cleanup(ctx, Stores{Store: contentStore}, []Version{original.Restored()}, now.Add(2*OrphanAge)); err != nil {
		t.Fatal(err)
	}
	if contentStore.Data(original.Chunks[0].Ref) == nil {
		t.Error("deleted a Chunk a restored Version shares")
	}
}
