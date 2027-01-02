package files

import (
	"slices"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
	"obsignet/internal/storage/storagetest"
)

func (f *testFiles) addThumbnail(t *testing.T, id journal.EntryID) content.Chunk {
	t.Helper()
	if err := f.AddThumbnail(t.Context(), f.key, id, f.newest(t, id).ID, []byte("a small JPEG")); err != nil {
		t.Fatal(err)
	}
	return *f.newest(t, id).Thumbnail
}

func (f *testFiles) readThumbnail(t *testing.T, id journal.EntryID) {
	t.Helper()
	if got, err := f.Thumbnail(t.Context(), f.key, id, f.newest(t, id).ID); err != nil || string(got) != "a small JPEG" {
		t.Errorf("the thumbnail reads back %q, %v", got, err)
	}
}

func accountsIn(chunk content.Chunk) []string {
	var on []string
	for _, place := range chunk.Places {
		on = append(on, place.Account)
	}
	return on
}

// A thumbnail on a draining account is counted there, keeps its file
// among those left, and moves as a small file does (#630).
func TestRepairDrainsThumbnails(t *testing.T) {
	f := newFiles(t)
	withoutAccounts := f.newFile(t, "", "old.jpg", randomText(3<<20))
	f.storeAll(t)
	f.addThumbnail(t, withoutAccounts)
	p, stores := withAccounts(f)
	p.overflowFull, p.draining = true, map[string]bool{placement.Overflow: true}
	var first *Report
	f.Counted = func(report Report) {
		if first == nil {
			first = &report
		}
	}
	version := f.newest(t, withoutAccounts)
	held := version.Chunks[0].Size + version.Thumbnail.Size
	report, err := f.Repair(t.Context())
	if err != nil || first.Held[placement.Overflow] != held || first.Left[Onto].Versions != 1 || first.Left[Onto].Bytes != held {
		t.Fatalf("before: %+v, %v, want %d bytes of 1 file on Telegram", first, err, held)
	}
	if len(report.Left) != 0 || report.Held[placement.Overflow] != 0 || objectCount(t, f.drive.Content.Store) != 0 {
		t.Errorf("after: left %v, held %v", report.Left, report.Held)
	}
	if thumbnail := f.newest(t, withoutAccounts).Thumbnail; !thumbnail.Placed() || thumbnail.Scheme.Copies != placement.SmallCopies {
		t.Errorf("moved to %+v", thumbnail)
	}

	on := f.newest(t, withoutAccounts).Thumbnail.Places[0].Account
	p.draining[on] = true
	for range 2 {
		if report, err = f.Repair(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if slices.Contains(accountsIn(*f.newest(t, withoutAccounts).Thumbnail), on) || report.Held[on] != 0 {
		t.Errorf("%s still holds %d bytes", on, report.Held[on])
	}
	f.readThumbnail(t, withoutAccounts)
	f.reopenWith(t, stores)
	f.readThumbnail(t, withoutAccounts)
}

// A file whose thumbnail alone is still on a draining account is left to
// move (#630).
func TestAThumbnailAloneIsLeftToMove(t *testing.T) {
	f := newFiles(t)
	p, _ := withAccounts(f)
	p.overflowFull = true
	id := f.newFile(t, "", "photo.jpg", randomText(3<<20))
	f.storeAll(t)
	f.Placement = nil
	thumbnail := f.addThumbnail(t, id)
	f.Placement = p
	chunks, wanted := f.chunksAndSchemes()
	left := f.countLeft(chunks, wanted, f.storedVersions())
	if got := left[Onto]; len(left) != 1 || got.Versions != 1 || got.Bytes != thumbnail.Size || !slices.Equal(got.From, []string{placement.Overflow}) {
		t.Errorf("left %+v", left)
	}
}

// A thumbnail added to a Stored Version goes where a small new file there
// would: 3 accounts, 1 under One copy, the archive account in an Archive
// folder (#630).
func TestAnAddedThumbnailGoesToTheAccounts(t *testing.T) {
	f := newFiles(t)
	withArchive(t, f)
	ctx := t.Context()
	one, archived := f.folder(t, "", "one"), f.folder(t, "", "archived")
	if err := f.SetOneCopy(ctx, one, true); err != nil {
		t.Fatal(err)
	}
	if err := f.SetArchived(ctx, archived, true, false); err != nil {
		t.Fatal(err)
	}
	plain, inOne, inArchived := f.newFile(t, "", "a.jpg", "a"), f.newFile(t, one, "b.jpg", "b"), f.newFile(t, archived, "c.jpg", "c")
	f.storeAll(t)
	if on := accountsIn(f.addThumbnail(t, plain)); len(on) != 3 {
		t.Errorf("plain: on %q", on)
	}
	if on := accountsIn(f.addThumbnail(t, inOne)); len(on) != 1 || on[0] == "z" {
		t.Errorf("One copy: on %q", on)
	}
	if on := accountsIn(f.addThumbnail(t, inArchived)); !slices.Equal(on, []string{"z"}) {
		t.Errorf("archived: on %q", on)
	}
	for _, id := range []journal.EntryID{plain, inOne, inArchived} {
		f.readThumbnail(t, id)
	}
	if report, err := f.Repair(ctx); err != nil || len(report.Left) != 0 {
		t.Errorf("the pass moves them again: %+v, %v", report.Left, err)
	}
}

// A cold file's thumbnail stays where it is (#548), though it still moves
// off a draining account (#630).
func TestAColdFilesThumbnailStaysOffTheArchive(t *testing.T) {
	f := newFiles(t)
	p := withArchive(t, f)
	f.drive.Content.Accounts.(storagetest.Fixed)["g"] = &storagetest.Named{}
	p.rooms = append(p.rooms, placement.Account{ID: "g", Room: 5 << 30})
	ctx := t.Context()
	id, seed := f.newFile(t, "", "a.jpg", randomText(3<<20)), f.newFile(t, "", "seed", "seed")
	f.storeAll(t)
	before := accountsIn(f.addThumbnail(t, id))
	f.saveOpen(t, seed)
	if err := f.SetColdTier(ctx, 3, false); err != nil {
		t.Fatal(err)
	}
	f.monthsLater(4)
	if _, err := f.Repair(ctx); err != nil || !f.onArchive(t, id) {
		t.Fatalf("not cold on the archive: %v", err)
	}
	if on := accountsIn(*f.newest(t, id).Thumbnail); !slices.Equal(on, before) {
		t.Errorf("the thumbnail went from %q to %q", before, on)
	}
	p.draining[before[0]] = true
	if _, err := f.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if on := accountsIn(*f.newest(t, id).Thumbnail); len(on) != 3 || slices.Contains(on, before[0]) || slices.Contains(on, "z") {
		t.Errorf("draining %s left the thumbnail on %q", before[0], on)
	}
}

// Converting takes a file's thumbnail along, as a small file (#626, #630).
func TestConvertingTakesThumbnailsAlong(t *testing.T) {
	f := newFiles(t)
	_, stores := withAccounts(f)
	f.setScheme(t, placement.OneCopy, false)
	id := f.newFile(t, "", "a.jpg", randomText(3<<20))
	f.storeAll(t)
	if added := f.addThumbnail(t, id); added.Scheme.Copies != 1 {
		t.Fatalf("added with %+v", added.Scheme)
	}
	f.setScheme(t, placement.Default, true)
	report := f.pass(t)
	if got := f.newest(t, id).Thumbnail.Scheme.Copies; got != placement.SmallCopies || *f.chunk(t, id).Scheme != placement.Default {
		t.Errorf("the thumbnail has %d copies, the file %+v", got, f.chunk(t, id).Scheme)
	}
	if len(report.Left) != 0 || f.Converting() {
		t.Errorf("left %v, converting %v", report.Left, f.Converting())
	}
	f.readThumbnail(t, id)
	f.reopenWith(t, stores)
	f.readThumbnail(t, id)
}
