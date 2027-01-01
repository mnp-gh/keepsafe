package drive

import (
	"context"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage/storagetest"
)

func TestAPurgeDeletesChunksOnlyOnceItsRecordIsUp(t *testing.T) {
	backend, key := &storagetest.Backend{}, keys.NewMasterKeys()
	contentStore, _ := backend.Store(ctx, key.ContentStoreName())
	journalStore, _ := backend.Store(ctx, key.JournalStoreName())
	built := index.New()
	drive, err := OpenStores(ctx, content.Stores{Store: contentStore}, journalStore, t.TempDir(), key.JournalKeys(), built, built, nil)
	if err != nil {
		t.Fatal(err)
	}
	storeFile(t, drive, key, "f", "f.txt", "text")
	change(t, drive, trash("f"))
	if err := drive.Purge(ctx, "f"); err != nil {
		t.Fatal(err)
	}
	stored := backend.Named(key.ContentStoreName())
	if chunks, _ := stored.List(ctx); len(chunks) != 1 {
		t.Fatalf("%d Chunks before the Purge's record is up, want 1", len(chunks))
	}

	running, stop := context.WithCancel(t.Context())
	defer stop()
	go drive.Journal.Run(running)
	settled, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := drive.Journal.RecordsSettled(settled); err != nil {
		t.Fatal(err)
	}
	for chunks, _ := stored.List(ctx); len(chunks) != 0; chunks, _ = stored.List(ctx) {
		select {
		case <-settled.Done():
			t.Fatalf("%d Chunks left after the Purge's record went up", len(chunks))
		case <-time.After(10 * time.Millisecond):
		}
	}
	if journals, _ := journalStore.List(ctx); journal.Newest(journals) != 3 {
		t.Errorf("Journal Store ends at %d, want 3", journal.Newest(journals))
	}
}
