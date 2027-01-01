package vault

import (
	"errors"
	"strings"
	"testing"
	"time"

	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

func TestBadNamesAreRefused(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	for _, bad := range []string{"", "..", "a/b", strings.Repeat("x", 256)} {
		if _, err := b.create(t, map[string]any{"name": bad, "size": 0}); !errors.Is(err, ErrInvalidName) {
			t.Errorf("upload %q: %v", bad, err)
		}
		err := b.call(t, "POST", "/entries/root/folders", map[string]any{"name": bad}, func(r Request) ([]byte, error) {
			return v.MakeFolder(t.Context(), r, "root")
		}, nil)
		if !errors.Is(err, ErrInvalidName) {
			t.Errorf("folder %q: %v", bad, err)
		}
	}
}

func TestNamesClashIgnoringCaseAndForm(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	b.create(t, map[string]any{"name": "été.txt", "size": 0})
	if _, err := b.create(t, map[string]any{"name": "ÉTÉ.TXT", "size": 0}); !errors.Is(err, ErrConflict) {
		t.Errorf("same name in another case and form: %v", err)
	}
}

func (b browser) rename(t *testing.T, entry, newName, onClash string) (entryBody, error) {
	var answer entryBody
	err := b.call(t, "POST", "/entries/"+entry+"/rename", map[string]any{"name": newName, "on_clash": onClash}, func(r Request) ([]byte, error) {
		return b.v.Rename(t.Context(), r, entry)
	}, &answer)
	return answer, err
}

func TestRenameAndMoveClashes(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	docs := b.mkdir(t, "root", "Docs")
	notes := b.mkdir(t, "root", "Notes")
	inDocs := b.mkdir(t, docs, "Notes")

	if _, err := b.rename(t, notes, "docs", ""); !errors.Is(err, ErrConflict) {
		t.Errorf("no choice: %v", err)
	}
	if _, err := b.rename(t, notes, "docs", "replace"); !errors.Is(err, ErrConflict) {
		t.Errorf("replace: %v", err)
	}
	if skipped, err := b.rename(t, notes, "docs", "skip"); err != nil || !skipped.Skipped || string(skipped.Entry) != docs {
		t.Errorf("skip: %+v, %v", skipped, err)
	}
	if renamed, err := b.rename(t, notes, "NOTES", ""); err != nil || renamed.Name != "NOTES" {
		t.Errorf("rename to its own name in another case: %+v, %v", renamed, err)
	}

	var moved entryBody
	err := b.call(t, "POST", "/entries/"+notes+"/move", map[string]any{"parent": docs, "on_clash": "keep_both"}, func(r Request) ([]byte, error) {
		return v.Move(t.Context(), r, notes)
	}, &moved)
	if err != nil || moved.Name != "NOTES (2)" {
		t.Fatalf("move keeping both: %+v, %v", moved, err)
	}
	if entry, _ := v.current().drive.Index.Entry(journal.EntryID(notes)); entry.Parent != journal.EntryID(docs) || entry.Name != "NOTES (2)" {
		t.Errorf("after move: %+v", entry)
	}
	if entry, _ := v.current().drive.Index.Entry(journal.EntryID(inDocs)); entry.Name != "Notes" {
		t.Errorf("the folder that had the name: %+v", entry)
	}
}

// upload sends a whole file in one Part.
func (b browser) upload(t *testing.T, body map[string]any, text string) createdBody {
	t.Helper()
	body["size"] = len(text)
	created, err := b.create(t, body)
	if err != nil {
		t.Fatal(err)
	}
	if text != "" {
		if _, err := b.part(created.Upload, 0, text); err != nil {
			t.Fatal(err)
		}
	}
	return created
}

func TestAStaleSaveBecomesAConflictCopyAtCreation(t *testing.T) {
	v := newVault(t)
	v.now = func() time.Time { return time.Date(2026, 12, 14, 15, 30, 0, 0, time.UTC) } // before Unlock starts the background work
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	v.unlock(v.master.RecoveryPhrases(), "a")
	<-fake.connected
	b := v.browser(t)
	original := b.upload(t, map[string]any{"name": "a.txt"}, "one")
	base := v.waitStored(t, original.Entry, 1)[0].ID
	b.upload(t, map[string]any{"entry": original.Entry, "base": base}, "two")

	stale := b.upload(t, map[string]any{"entry": original.Entry, "base": base}, "three")
	if !stale.Conflict || stale.Entry == original.Entry {
		t.Fatalf("stale save: %+v", stale)
	}
	copied, _ := v.current().files.Entry(stale.Entry)
	if copied.Name != "a (conflict 2026-12-14 15.30).txt" {
		t.Errorf("Conflict Copy named %q", copied.Name)
	}
	v.waitStored(t, original.Entry, 2)
}

func TestTwoSavesFromOneBaseRacingThroughStagingKeepBoth(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	original := b.upload(t, map[string]any{"name": "a.txt"}, "one")
	base := v.waitStored(t, original.Entry, 1)[0].ID

	// Both created before either has all its bytes, so both pass the check
	// at creation; Storing keeps the second as a Conflict Copy.
	first, _ := b.create(t, map[string]any{"entry": original.Entry, "base": base, "size": 3})
	second, _ := b.create(t, map[string]any{"entry": original.Entry, "base": base, "size": 3})
	b.part(first.Upload, 0, "two")
	b.part(second.Upload, 0, "TWO")

	versions := v.waitStored(t, original.Entry, 2)
	if got := v.read(t, versions[1]); got != "two" {
		t.Errorf("newest Version = %q", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, entry := range v.current().drive.Index.Entries() {
			if strings.HasPrefix(entry.Name, "a (conflict ") && len(entry.Versions) == 1 && v.read(t, entry.Versions[0].Version) == "TWO" {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("no Conflict Copy holding the second save")
}
