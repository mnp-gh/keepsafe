package vault

import (
	"obsignet/internal/content/contenttest"
	"slices"
	"strings"
	"testing"
	"time"

	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// mirrored lists the names in one of the Mirror's Stores.
func mirrored(t *testing.T, store *storagetest.Store) []string {
	listed, _ := store.List(t.Context())
	var names []string
	for _, object := range listed {
		names = append(names, object.Name)
	}
	slices.Sort(names)
	return names
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 500 {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestMirrorFollowsMirroredFolders(t *testing.T) {
	v := newVault(t)
	fake := newFakeBackend()
	mirror := &storagetest.Backend{}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	v.newMirror = func(keys.MasterKeys) storage.Backend { return mirror }
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	<-fake.connected
	toContent, toJournal := mirror.Named(v.master.ContentStoreName()), mirror.Named(v.master.JournalStoreName())
	journalStore := fake.Named(v.master.JournalStoreName())

	text := "in a Mirrored Folder"
	version, err := contenttest.Store(t.Context(), v.current().drive.Content, v.master, strings.NewReader(text), int64(len(text)))
	if err != nil {
		t.Fatal(err)
	}
	v.storeFile(t, "outside", "not Mirrored")
	err = v.current().drive.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: "photos", Name: "Photos", Folder: true},
		journal.Change{Kind: journal.Create, Entry: "a", Parent: "photos", Name: "a.jpg"},
		journal.Change{Kind: journal.NewVersion, Entry: "a", Version: &version},
		journal.Change{Kind: journal.Mirror, Entry: "photos"})
	if err != nil {
		t.Fatal(err)
	}

	var chunks []string
	for _, chunk := range version.Objects() {
		chunks = append(chunks, chunk.ID)
	}
	slices.Sort(chunks)
	eventually(t, "the Mirror to hold the Mirrored Chunks and the whole Journal", func() bool {
		journalObjects, _ := journalStore.List(t.Context())
		return slices.Equal(mirrored(t, toContent), chunks) && len(mirrored(t, toJournal)) == len(journalObjects) &&
			v.Status().Mirror == "up to date"
	})

	if err := v.current().drive.Record(t.Context(), journal.Change{Kind: journal.Unmirror, Entry: "photos"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "unmarking to empty the Mirror's Content Store", func() bool { return len(mirrored(t, toContent)) == 0 })

	v.Lock()
	if status := v.Status(); status.Mirror != "disconnected" {
		t.Errorf("Locked Mirror status = %q", status.Mirror)
	}
}

func TestAMirrorAheadOfTheDriveIsLeftAlone(t *testing.T) {
	v := newVault(t)
	fake := newFakeBackend()
	mirror := &storagetest.Backend{}
	toContent, toJournal := mirror.Named(v.master.ContentStoreName()), mirror.Named(v.master.JournalStoreName())
	put := func(store *storagetest.Store, name string) {
		if _, err := store.Put(t.Context(), name, strings.NewReader("sealed"), 6); err != nil {
			t.Fatal(err)
		}
	}
	put(toJournal, "s-00000000000000000042") // the lost Storage Account's Journal
	put(toContent, "chunk")
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	v.newMirror = func(keys.MasterKeys) storage.Backend { return mirror }
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	<-fake.connected

	eventually(t, "the Mirror to report it is ahead", func() bool { return strings.Contains(v.Status().Mirror, "obsignet restore") })
	if got := mirrored(t, toContent); !slices.Equal(got, []string{"chunk"}) {
		t.Errorf("Mirror's Content Store now holds %v", got)
	}
	if got := mirrored(t, toJournal); len(got) != 1 {
		t.Errorf("Mirror's Journal Store now holds %v", got)
	}
}

func TestAMirrorOfAnotherDriveIsLeftAloneOnceTheJournalCatchesUp(t *testing.T) {
	v := newVault(t)
	fake := newFakeBackend()
	mirror := &storagetest.Backend{}
	toContent, toJournal := mirror.Named(v.master.ContentStoreName()), mirror.Named(v.master.JournalStoreName())
	put := func(store *storagetest.Store, name string) {
		if _, err := store.Put(t.Context(), name, strings.NewReader("sealed"), 6); err != nil {
			t.Fatal(err)
		}
	}
	put(toJournal, "r-00000000000000000001") // the lost Storage Account's Journal
	put(toContent, "chunk")
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	v.newMirror = func(keys.MasterKeys) storage.Backend { return mirror }
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	<-fake.connected
	eventually(t, "the Mirror to report it is ahead", func() bool { return strings.Contains(v.Status().Mirror, "ahead") })

	if err := v.current().drive.Record(t.Context(), journal.Change{Kind: journal.Create, Entry: "a", Name: "a"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the Mirror to report it doesn't match", func() bool { return strings.Contains(v.Status().Mirror, "doesn't match") })
	if got := mirrored(t, toContent); !slices.Equal(got, []string{"chunk"}) {
		t.Errorf("Mirror's Content Store now holds %v", got)
	}
	listed, _ := toJournal.List(t.Context())
	if len(listed) != 1 || string(toJournal.Data(listed[0].Ref)) != "sealed" {
		t.Errorf("Mirror's Journal Store now holds %v", listed)
	}
}
