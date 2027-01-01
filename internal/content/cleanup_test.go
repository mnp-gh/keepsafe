package content

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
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

// meeting is a Store whose List returns only once every other meeting
// Store is listing too: it hangs unless they are listed at the same time.
type meeting struct {
	*storagetest.Store
	arrived *sync.WaitGroup
}

func (m meeting) List(ctx context.Context) ([]storage.Object, error) {
	m.arrived.Done()
	m.arrived.Wait()
	return m.Store.List(ctx)
}

// The drive's own Store and every account are listed at once (#455).
func TestListAllListsEveryStoreAtOnce(t *testing.T) {
	var arrived sync.WaitGroup
	arrived.Add(4)
	stores := Stores{Store: meeting{&storagetest.Store{}, &arrived}, Accounts: storagetest.Fixed{
		"a": meeting{&storagetest.Store{}, &arrived},
		"b": meeting{&storagetest.Store{}, &arrived},
		"c": meeting{&storagetest.Store{}, &arrived},
	}}
	done := make(chan []Listed, 1)
	go func() {
		listed, _ := stores.ListAll(context.Background())
		done <- listed
	}()
	select {
	case listed := <-done:
		if len(listed) != 4 {
			t.Errorf("listed %d", len(listed))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("listed one after another")
	}
}
