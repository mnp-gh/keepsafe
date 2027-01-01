package vault

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

func TestAChangeAnswersAtOnceAndLockSavesIt(t *testing.T) {
	v := newVault(t)
	v.journalDir = filepath.Join(stagingDir(t), "journal")
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	<-fake.connected
	hold := make(chan struct{})
	fake.hold.Store(&hold)

	answered := make(chan error, 1)
	go func() {
		answered <- v.current().drive.Record(t.Context(), journal.Change{Kind: journal.Create, Entry: "docs", Name: "Docs", Folder: true})
	}()
	select {
	case err := <-answered:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the change waited for the Journal Store")
	}
	if saving := v.Status().Saving; saving.Records != 1 {
		t.Errorf("Saving = %+v, want 1 record", saving)
	}

	fake.hold.Store(nil)
	close(hold)
	stopped := fake.stopped
	v.Lock()
	<-stopped
	if left, _ := os.ReadDir(v.journalDir); len(left) != 0 {
		t.Errorf("still staged after Lock: %v", left)
	}
	journalStore := fake.Named(v.master.JournalStoreName())
	if objects, _ := journalStore.List(t.Context()); journal.Newest(objects) == 0 {
		t.Error("nothing in the Journal Store after Lock")
	}
}
