package vault

import (
	"errors"
	"obsignet/internal/content/contenttest"
	"strings"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
)

func TestCopyIntoACompartment(t *testing.T) {
	v, fake := unlockWithDrive(t)
	id := shareWith(t, v, "Album", "guest@example.com")
	b := v.browser(t)

	// The drive: a Stored file, and a folder holding a Stored file and one
	// that is only Staged.
	v.storeFile(t, "photo", "sealed bytes")
	docs := journalID(b.mkdir(t, "root", "Docs"))
	inside, err := contenttest.Store(t.Context(), v.current().drive.Content, v.master, strings.NewReader("inside"), 6)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.current().drive.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: "inside", Parent: docs, Name: "inside.txt"},
		journal.Change{Kind: journal.NewVersion, Entry: "inside", Version: &inside}); err != nil {
		t.Fatal(err)
	}
	hold := make(chan struct{})
	fake.hold.Store(&hold)
	defer close(hold)
	pending, err := b.create(t, map[string]any{"parent": docs, "name": "pending.txt", "size": 0})
	if err != nil {
		t.Fatal(err)
	}

	copyTo := func(entry string, toCompartment string) (copiedBody, error) {
		var answer copiedBody
		body := map[string]any{"from": map[string]any{"entry": entry}, "to": map[string]any{"compartment": toCompartment, "parent": ""}, "on_clash": "keep_both"}
		err := b.call(t, "POST", "/copies", body, func(r Request) ([]byte, error) { return v.Copy(t.Context(), r) }, &answer)
		return answer, err
	}
	if _, err := copyTo("photo", ""); !errors.Is(err, ErrBadRequest) {
		t.Errorf("a copy within the drive = %v", err)
	}
	photo, err := copyTo("photo", id)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := copyTo(string(docs), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(folder.LeftOut) != 1 || folder.LeftOut[0] != pending.Entry {
		t.Errorf("left out %v, want the Staged file", folder.LeftOut)
	}

	v.mu.Lock()
	album := v.current().compartments[0]
	v.mu.Unlock()
	readBack := func(entry journal.EntryID) string {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if stored, _ := album.Drive.Index.Entry(entry); len(stored.Versions) == 1 {
				version := stored.Versions[0].Version
				plaintext, err := content.ReadFrom(content.FromStore(t.Context(), album.Drive.Content), v.master, version, 0, version.Size)
				if err != nil {
					t.Fatal(err)
				}
				return string(plaintext)
			}
		}
		t.Fatalf("%s was never Stored in the Compartment", entry)
		return ""
	}
	if got := readBack(photo.Entry); got != "sealed bytes" {
		t.Errorf("copied photo = %q", got)
	}
	children, _ := album.files.Children(folder.Entry)
	if len(children) != 1 || children[0].Name != "inside.txt" || readBack(children[0].ID) != "inside" {
		t.Errorf("copied folder holds %+v", children)
	}
}
