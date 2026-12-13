package content

import (
	"bytes"
	"testing"
	"time"

	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/storage/storagetest"
)

func TestCleanupDeletesOldOrphansOnly(t *testing.T) {
	now := time.Now()
	channel, key := &storagetest.Channel{Now: func() time.Time { return now }}, keys.NewMasterKey()
	kept := store(t, channel, key, pattern(100))
	// An upload interrupted before its Journal Record was written.
	interrupted, _ := channel.Send(ctx, "orphan", bytes.NewReader([]byte("sealed")), 6)

	now = now.Add(time.Hour)
	if _, err := Cleanup(ctx, channel, []Version{kept}, now); err != nil {
		t.Fatal(err)
	}
	if channel.Data(interrupted) == nil {
		t.Fatal("deleted an orphan that may still get its record")
	}

	now = now.Add(OrphanAge)
	if _, err := Cleanup(ctx, channel, []Version{kept}, now); err != nil {
		t.Fatal(err)
	}
	if channel.Data(interrupted) != nil {
		t.Error("orphan older than a day kept")
	}
	if channel.Data(kept.Chunks[0].MessageID) == nil {
		t.Error("deleted a Chunk a Version refers to")
	}
}

func TestCleanupReportsDamagedVersionsAndDeletesNothing(t *testing.T) {
	smallChunks(t)
	now := time.Now()
	channel, key := &storagetest.Channel{Now: func() time.Time { return now }}, keys.NewMasterKey()
	healthy := store(t, channel, key, pattern(10))
	broken := store(t, channel, key, pattern(int(2*chunkPlaintext)))
	channel.Delete(ctx, broken.Chunks[0].MessageID) // deleted by hand in Telegram

	damaged, err := Cleanup(ctx, channel, []Version{healthy, broken}, now.Add(2*OrphanAge))
	if err != nil {
		t.Fatal(err)
	}
	if len(damaged) != 1 || damaged[0].ID != broken.ID {
		t.Errorf("damaged = %v, want only the Version with the missing Chunk", damaged)
	}
	if channel.Data(broken.Chunks[1].MessageID) == nil {
		t.Error("deleted the damaged Version's remaining Chunk")
	}
}

func TestCleanupKeepsChunksOnlyARestoredVersionUses(t *testing.T) {
	now := time.Now()
	channel, key := &storagetest.Channel{Now: func() time.Time { return now }}, keys.NewMasterKey()
	original := store(t, channel, key, pattern(100))

	// The original has Expired; only its restored copy is left in the Index.
	if _, err := Cleanup(ctx, channel, []Version{original.Restored()}, now.Add(2*OrphanAge)); err != nil {
		t.Fatal(err)
	}
	if channel.Data(original.Chunks[0].MessageID) == nil {
		t.Error("deleted a Chunk a restored Version shares")
	}
}
