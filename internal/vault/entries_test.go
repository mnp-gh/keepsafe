package vault

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"obsignet/internal/content/contenttest"
	"strings"
	"testing"

	"obsignet/internal/drive"
	"obsignet/internal/journal"
	"obsignet/internal/transport"
)

// call sends one Files API request with body (nil for none) sealed, and
// opens the answer into out, unless out is nil.
func (b browser) call(t *testing.T, method, path string, body any, do func(Request) ([]byte, error), out any) error {
	t.Helper()
	request := Request{Session: b.id, Email: b.as, Owner: b.as == owner, Compartment: b.in, Secure: b.secure, ID: rand.Text(), Method: method, Path: path}
	if body != nil {
		plaintext, _ := json.Marshal(body)
		request.Body, _ = transport.SealRequest(b.secret, request.ID, method, path, plaintext)
	}
	sealed, err := do(request)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	plaintext, err := transport.OpenResponse(b.secret, request.ID, method, path, sealed)
	if err != nil {
		t.Fatal(err)
	}
	return json.Unmarshal(plaintext, out)
}

func (b browser) mkdir(t *testing.T, parent, name string) string {
	t.Helper()
	var made entryBody
	err := b.call(t, "POST", "/entries/"+parent+"/folders", map[string]any{"name": name}, func(r Request) ([]byte, error) {
		return b.v.MakeFolder(t.Context(), r, parent)
	}, &made)
	if err != nil {
		t.Fatal(err)
	}
	return string(made.Entry)
}

func (b browser) list(t *testing.T, parent string, cursor any, limit int) pageBody {
	t.Helper()
	var page pageBody
	err := b.call(t, "POST", "/entries/"+parent+"/children", map[string]any{"cursor": cursor, "limit": limit}, func(r Request) ([]byte, error) {
		return b.v.ListChildren(r, parent)
	}, &page)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestListingPagesAndShowsStagedAndStored(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	docs := b.mkdir(t, "root", "Docs")
	b.mkdir(t, "root", "Archive")
	b.create(t, map[string]any{"name": "a.txt", "size": 0})

	first := b.list(t, "root", nil, 2)
	if len(first.Entries) != 2 || first.Entries[0].Name != "Archive" || first.Entries[1].ID != journalID(docs) || first.Cursor == nil {
		t.Fatalf("first page: %+v", first)
	}
	second := b.list(t, "root", first.Cursor, 2)
	if len(second.Entries) != 1 || second.Entries[0].Name != "a.txt" || second.Cursor != nil {
		t.Fatalf("second page: %+v", second)
	}
	if file := second.Entries[0]; file.Folder || file.Version == "" || file.Modified.IsZero() || (file.State != "staged" && file.State != "stored") {
		t.Errorf("file: %+v", file)
	}
}

func TestOrganisingGoesThroughTheJournal(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	docs := b.mkdir(t, "root", "Docs")
	old := b.mkdir(t, "root", "Old")
	none := func(do func(Request) ([]byte, error), method, path string, body any) error {
		return b.call(t, method, path, body, do, nil)
	}

	if err := none(func(r Request) ([]byte, error) { return v.Rename(t.Context(), r, old) }, "POST", "/entries/"+old+"/rename", map[string]any{"name": "Older"}); err != nil {
		t.Fatal(err)
	}
	if err := none(func(r Request) ([]byte, error) { return v.Move(t.Context(), r, old) }, "POST", "/entries/"+old+"/move", map[string]any{"parent": docs}); err != nil {
		t.Fatal(err)
	}
	if err := none(func(r Request) ([]byte, error) { return v.Move(t.Context(), r, docs) }, "POST", "/entries/"+docs+"/move", map[string]any{"parent": old}); !errors.Is(err, ErrRefused) {
		t.Errorf("move into its own folder: %v", err)
	}
	if err := none(func(r Request) ([]byte, error) { return v.Delete(t.Context(), r, docs) }, "DELETE", "/entries/"+docs, nil); err != nil {
		t.Fatal(err)
	}

	var trash pageBody
	b.call(t, "POST", "/trash", map[string]any{}, func(r Request) ([]byte, error) { return v.ListTrash(r) }, &trash)
	if len(trash.Entries) != 1 || trash.Entries[0].Name != "Docs" || trash.Entries[0].Trashed.IsZero() {
		t.Fatalf("Trash: %+v", trash.Entries)
	}
	if inside := b.list(t, docs, nil, 0); len(inside.Entries) != 1 || inside.Entries[0].Name != "Older" {
		t.Errorf("inside the deleted folder: %+v", inside.Entries)
	}
	if err := none(func(r Request) ([]byte, error) { return v.EmptyTrash(t.Context(), r) }, "DELETE", "/trash", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := v.current().drive.Index.Entry(journalID(old)); ok {
		t.Error("Empty Trash left what was inside the folder")
	}
	if err := none(func(r Request) ([]byte, error) { return v.Purge(t.Context(), r, docs) }, "POST", "/entries/"+docs+"/purge", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("Purge of what is gone: %v", err)
	}
}

func TestMakeFolderClashes(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	docs := b.mkdir(t, "root", "Docs")
	mk := func(choice string) (entryBody, error) {
		var made entryBody
		err := b.call(t, "POST", "/entries/root/folders", map[string]any{"name": "Docs", "on_clash": choice}, func(r Request) ([]byte, error) {
			return v.MakeFolder(t.Context(), r, "root")
		}, &made)
		return made, err
	}
	if _, err := mk(""); !errors.Is(err, ErrConflict) {
		t.Errorf("no choice: %v", err)
	}
	if _, err := mk("replace"); !errors.Is(err, ErrConflict) {
		t.Errorf("replace on a folder: %v", err)
	}
	if made, err := mk("skip"); err != nil || !made.Skipped || string(made.Entry) != docs {
		t.Errorf("skip: %+v, %v", made, err)
	}
	if _, err := mk("keep_both"); err != nil {
		t.Fatal(err)
	}
	if _, ok := v.current().files.Child("", "Docs (2)"); !ok {
		t.Error("Keep Both did not make Docs (2)")
	}
}

func TestVersionsAndMirror(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	created, _ := b.create(t, map[string]any{"name": "a.txt", "size": 0})
	v.waitStored(t, created.Entry, 1)
	b.create(t, map[string]any{"name": "a.txt", "size": 0, "on_clash": "replace"})
	stored := v.waitStored(t, created.Entry, 2)

	var versions struct{ Versions []versionItem }
	path := "/entries/" + string(created.Entry) + "/versions"
	b.call(t, "GET", path, nil, func(r Request) ([]byte, error) { return v.ListVersions(r, string(created.Entry)) }, &versions)
	if len(versions.Versions) != 2 || versions.Versions[0].ID != stored[0].ID {
		t.Fatalf("versions: %+v", versions)
	}
	err := b.call(t, "POST", path+"/"+stored[0].ID+"/restore", nil, func(r Request) ([]byte, error) {
		return v.RestoreVersion(t.Context(), r, string(created.Entry), stored[0].ID)
	}, nil)
	if err != nil || len(v.waitStored(t, created.Entry, 3)) != 3 {
		t.Errorf("restore Version: %v", err)
	}

	photos := b.mkdir(t, "root", "Photos")
	mirror := func(marked bool) error {
		return b.call(t, "PUT", "/entries/"+photos+"/mirror", nil, func(r Request) ([]byte, error) {
			return v.Mirror(t.Context(), r, photos, marked)
		}, nil)
	}
	if err := mirror(true); err != nil {
		t.Fatal(err)
	}
	if listed := b.list(t, "root", nil, 0); !listed.Entries[0].Mirror {
		t.Errorf("Photos not marked: %+v", listed.Entries[0])
	}
	if err := mirror(true); !errors.Is(err, ErrRefused) {
		t.Errorf("marking twice: %v", err)
	}
}

func journalID(id string) journal.EntryID { return journal.EntryID(id) }

func TestListingsCarryFolderAndDriveTotals(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	docs := b.mkdir(t, "root", "Docs")
	stored := func(d *drive.Drive, id journal.EntryID, parent string, text string) {
		t.Helper()
		version, err := contenttest.Store(t.Context(), d.Content, v.master, strings.NewReader(text), int64(len(text)))
		if err == nil {
			err = d.Record(t.Context(),
				journal.Change{Kind: journal.Create, Entry: id, Parent: journal.EntryID(parent), Name: string(id)},
				journal.Change{Kind: journal.NewVersion, Entry: id, Version: &version})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	stored(v.current().drive, "inside", docs, "hello")
	stored(v.current().drive, "outside", "", "hi")

	root := b.list(t, "root", nil, 0)
	if root.Size == nil || *root.Size != 7 || *root.VersionsSize != 7 {
		t.Errorf("root page: %v / %v", root.Size, root.VersionsSize)
	}
	folder := b.listed(t, docs)
	if folder.Size != 5 || folder.VersionsSize == nil || *folder.VersionsSize != 5 {
		t.Errorf("Docs: %d / %v", folder.Size, folder.VersionsSize)
	}
	if file := b.listed(t, "outside"); file.VersionsSize != nil {
		t.Errorf("a file got versions_size %d", *file.VersionsSize)
	}

	id := shareWith(t, v, "Album", "guest@example.com")
	v.mu.Lock()
	album := v.current().compartments[0]
	v.mu.Unlock()
	stored(album.Drive, "photo", "", "a photo")
	var listed struct{ Compartments []compartmentItem }
	if err := b.call(t, "POST", "/compartments/list", nil, func(r Request) ([]byte, error) { return v.ListCompartments(r) }, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Compartments) != 1 || listed.Compartments[0].ID != id || listed.Compartments[0].Size != 7 || listed.Compartments[0].VersionsSize != 7 {
		t.Errorf("Compartments: %+v", listed.Compartments)
	}
}
