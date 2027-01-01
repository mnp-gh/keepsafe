package files

import (
	"errors"
	"slices"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
	"obsignet/internal/storage/storagetest"
)

func withArchive(t *testing.T, f *testFiles) *fakePlacement {
	t.Helper()
	p, stores := withAccounts(f)
	stores["z"] = &storagetest.Named{}
	p.archive = &placement.Account{ID: "z", Room: 5 << 30}
	p.draining = map[string]bool{"z": true}
	if err := f.SetArchive(t.Context(), "z", true); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *testFiles) folder(t *testing.T, parent journal.EntryID, name string) journal.EntryID {
	t.Helper()
	id := journal.EntryID(name)
	if err := f.drive.Record(t.Context(), journal.Change{Kind: journal.Create, Entry: id, Parent: parent, Name: name, Folder: true}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *testFiles) onArchive(t *testing.T, id journal.EntryID) bool {
	t.Helper()
	entry, _ := f.drive.Index.Entry(id)
	chunk := entry.Versions[len(entry.Versions)-1].Chunks[0]
	return chunk.Scheme != nil && *chunk.Scheme == placement.OneCopy && len(chunk.Places) == 1 && chunk.Places[0].Account == "z"
}

// New files in an Archive folder go to the archive account as one copy,
// over One copy in the same folder, and a subfolder can choose otherwise
// (#547).
func TestNewFilesInAnArchiveFolderGoToTheArchive(t *testing.T) {
	f := newFiles(t)
	withArchive(t, f)
	ctx := t.Context()
	photos := f.folder(t, "", "photos")
	raw, edited := f.folder(t, photos, "raw"), f.folder(t, photos, "edited")
	for _, err := range []error{f.SetOneCopy(ctx, photos, true), f.SetArchived(ctx, photos, true, false), f.SetArchived(ctx, edited, false, false)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if !f.Archived(raw) || f.Archived(edited) || f.Archived("") {
		t.Fatalf("archived: raw %v, edited %v, root %v", f.Archived(raw), f.Archived(edited), f.Archived(""))
	}
	if entry, _ := f.drive.Index.Entry(raw); entry.Archiving != "" {
		t.Errorf("raw chose %q itself", entry.Archiving)
	}
	inRaw, inEdited := f.newFile(t, raw, "a.bin", randomText(3<<20)), f.newFile(t, edited, "b.bin", randomText(3<<20))
	f.storeAll(t)
	if !f.onArchive(t, inRaw) || f.onArchive(t, inEdited) {
		t.Errorf("raw's on the archive %v, edited's %v", f.onArchive(t, inRaw), f.onArchive(t, inEdited))
	}
	if report, err := f.Repair(ctx); err != nil || report.LessProtected != 0 || report.Archiving != 0 {
		t.Errorf("repair: %+v, %v", report, err)
	}
	if err := f.SetArchived(ctx, inRaw, true, false); !errors.Is(err, index.ErrDoesNotFit) {
		t.Errorf("archiving a file = %v", err)
	}
	if err := f.SetArchive(ctx, "", false); err != nil {
		t.Fatal(err)
	}
	if f.Archived(raw) {
		t.Error("archived with no archive account")
	}
}

// Files already in a folder turned to Archive move to the archive account
// in the background, a batch at a time, and never count as less protected
// (#547).
func TestExistingFilesMoveToTheArchive(t *testing.T) {
	f := newFiles(t)
	withArchive(t, f)
	ctx := t.Context()
	photos := f.folder(t, "", "photos")
	first, second := f.newFile(t, photos, "a.bin", randomText(3<<20)), f.newFile(t, photos, "b.bin", randomText(3<<20))
	f.storeAll(t)
	if err := f.SetArchived(ctx, photos, true, false); err != nil {
		t.Fatal(err)
	}
	defer func(was int64) { moveBatch = was }(moveBatch)
	moveBatch = 1
	report, err := f.Repair(ctx)
	if err != nil || report.Archived != 1 || report.Archiving != 1 || report.LessProtected != 0 {
		t.Fatalf("first pass: %+v, %v", report, err)
	}
	if report, err = f.RepairUnlisted(ctx); err != nil || report.Archived != 1 || report.Archiving != 0 {
		t.Fatalf("second pass: %+v, %v", report, err)
	}
	for _, id := range []journal.EntryID{first, second} {
		if !f.onArchive(t, id) {
			t.Errorf("%s isn't on the archive: %+v", id, f.chunk(t, id))
		}
	}
	if f.read(t, first) == "" {
		t.Error("an archived file doesn't read back")
	}
}

// Turning Archive off moves the archived files back onto the other
// accounts, coded by the folder's protection, or leaves them archived
// while new files stop going there (#547).
func TestTurningArchiveOff(t *testing.T) {
	f := newFiles(t)
	withArchive(t, f)
	ctx := t.Context()
	back, left := f.folder(t, "", "back"), f.folder(t, "", "left")
	for _, folder := range []journal.EntryID{back, left} {
		if err := f.SetArchived(ctx, folder, true, false); err != nil {
			t.Fatal(err)
		}
	}
	inBack, inLeft := f.newFile(t, back, "a.bin", randomText(3<<20)), f.newFile(t, left, "b.bin", randomText(3<<20))
	f.storeAll(t)
	if err := f.SetArchived(ctx, back, false, false); err != nil {
		t.Fatal(err)
	}
	if err := f.SetArchived(ctx, left, false, true); err != nil {
		t.Fatal(err)
	}
	if f.Archived(back) || f.Archived(left) || f.Archived(inBack) || f.Archived(inLeft) {
		t.Fatalf("archived: back %v, left %v, in back %v, in left %v", f.Archived(back), f.Archived(left), f.Archived(inBack), f.Archived(inLeft))
	}
	if report, err := f.Repair(ctx); err != nil || report.LessProtected != 0 {
		t.Fatalf("repair: %+v, %v", report, err)
	}
	if chunk := f.chunk(t, inBack); chunk.Scheme == nil || *chunk.Scheme != placement.Default || slices.ContainsFunc(chunk.Places, func(place content.Place) bool { return place.Account == "z" }) {
		t.Errorf("moved back: %+v", chunk)
	}
	if !f.onArchive(t, inLeft) {
		t.Errorf("left archived: %+v", f.chunk(t, inLeft))
	}
	newer := f.newFile(t, left, "c.bin", randomText(3<<20))
	upload, err := f.NewVersion(f.key, inLeft, "", 3<<20, nil, false, "")
	f.save(t, upload, err, randomText(3<<20))
	f.storeAll(t)
	if f.onArchive(t, newer) || f.onArchive(t, inLeft) {
		t.Errorf("after Archive was turned off, on the archive: a new file %v, a new Version %v", f.onArchive(t, newer), f.onArchive(t, inLeft))
	}
	report, err := f.Repair(ctx)
	if chunk := f.chunk(t, inLeft); err != nil || len(chunk.Places) != 1 || chunk.Places[0].Account != "z" {
		t.Errorf("the Version left archived: %+v, %v", chunk, err)
	}
	if f.onArchive(t, inLeft) {
		t.Error("the repair pass archived the new Version")
	}
	if report.OnArchive.Files != 1 || report.OnArchive.Bytes == 0 || report.LessProtected != 0 {
		t.Errorf("report %+v", report)
	}
}
