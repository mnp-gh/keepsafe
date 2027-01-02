package files

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
	"obsignet/internal/storage/storagetest"
)

type fakePlacement struct {
	rooms        []placement.Account
	used         map[string]int64
	delisted     map[string]bool
	draining     map[string]bool
	overflowFull bool
	order        []string
	archive      *placement.Account
}

func (p *fakePlacement) ArchiveRoom() (placement.Account, bool) {
	if p.archive == nil {
		return placement.Account{}, false
	}
	return *p.archive, p.archive.Room > 0
}

func (p *fakePlacement) Draining(account string) bool { return p.draining[account] }
func (p *fakePlacement) Any() bool                    { return true }

func (p *fakePlacement) Listed(account string) bool { return !p.delisted[account] }

func (p *fakePlacement) Rooms() []placement.Account {
	rooms := slices.Clone(p.rooms)
	if !p.overflowFull {
		rooms = append(rooms, placement.Account{ID: placement.Overflow, Room: placement.Unlimited})
	}
	return placement.Ordered(rooms, p.order)
}
func (p *fakePlacement) Used() map[string]int64 { return maps.Clone(p.used) }
func (p *fakePlacement) Use(account string, bytes int64) {
	p.used[account] += bytes
}

func withAccounts(f *testFiles) (*fakePlacement, storagetest.Fixed) {
	stores := storagetest.Fixed{}
	p := &fakePlacement{used: map[string]int64{}}
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		stores[id] = &storagetest.Named{}
		p.rooms = append(p.rooms, placement.Account{ID: id, Room: 5 << 30})
	}
	f.drive.Content.Accounts = stores
	f.Placement = p
	return p, stores
}

func randomText(n int) string {
	data := make([]byte, n)
	rand.Read(data)
	return string(data)
}

// With Storage Accounts, a Version is coded over them, or copied when it
// is small, and reads back the same (#359).
func TestStoringPlacesVersionsOnTheAccounts(t *testing.T) {
	f := newFiles(t)
	p, _ := withAccounts(f)
	big, small := randomText(3<<20), "a small note"
	bigID, smallID := f.newFile(t, "", "big.bin", big), f.newFile(t, "", "note.txt", small)
	f.storeAll(t)

	entry, _ := f.drive.Index.Entry(bigID)
	chunk := entry.Versions[0].Chunks[0]
	if chunk.Scheme == nil || chunk.Scheme.Data != 4 || chunk.Scheme.Parity != 2 || len(chunk.Places) != 6 || chunk.Ref != "" {
		t.Fatalf("big file's Chunk: %+v", chunk)
	}
	if f.read(t, bigID) != big {
		t.Error("the big file reads back different")
	}
	entry, _ = f.drive.Index.Entry(smallID)
	if chunk := entry.Versions[0].Chunks[0]; chunk.Scheme == nil || chunk.Scheme.Copies != 3 {
		t.Fatalf("small file's Chunk: %+v", chunk)
	}
	if f.read(t, smallID) != small {
		t.Error("the small file reads back different")
	}
	if p.used["a"] == 0 {
		t.Errorf("room not counted: %v", p.used)
	}
	if len(f.staging.Versions()) != 0 {
		t.Error("still Staged")
	}

	f.reopenWith(t, f.drive.Content.Accounts)
	if err := f.drive.Check(t.Context()); err != nil || len(f.drive.Damaged()) != 0 || f.read(t, bigID) != big {
		t.Errorf("after reopening: %d damaged, %v", len(f.drive.Damaged()), err)
	}
}

type refusing struct{ *storagetest.Named }

func (refusing) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", errors.New("account suspended")
}

// An upload that fails before anything of its Version is stored chooses
// its accounts again next time.
func TestAFailedPlacementIsChosenAgain(t *testing.T) {
	f := newFiles(t)
	p, stores := withAccounts(f)
	stores["c"] = refusing{&storagetest.Named{}}
	id := f.newFile(t, "", "big.bin", randomText(2<<20))
	version := f.staging.Versions()[0]
	if err := f.store(t.Context(), version); err == nil {
		t.Fatal("stored over a refusing account")
	}
	if f.staging.Versions()[0].Plan != nil {
		t.Error("the plan was kept after a failure")
	}
	p.rooms = p.rooms[:2]
	if err := f.store(t.Context(), f.staging.Versions()[0]); err != nil {
		t.Fatal(err)
	}
	entry, _ := f.drive.Index.Entry(id)
	if chunk := entry.Versions[0].Chunks[0]; chunk.Scheme == nil || chunk.Scheme.Data != 4 || slices.ContainsFunc(chunk.Places, func(place content.Place) bool { return place.Account == "c" }) {
		t.Errorf("chosen again: %+v", chunk)
	}
}

// New files follow the scheme set (#362); files already stored stay.
func TestStoringFollowsTheScheme(t *testing.T) {
	f := newFiles(t)
	withAccounts(f)
	before := f.newFile(t, "", "before.bin", randomText(3<<20))
	f.storeAll(t)
	if err := f.SetScheme(t.Context(), content.Scheme{Data: 3, Parity: 3}, false); err != nil {
		t.Fatal(err)
	}
	if got := f.Scheme(); got != (content.Scheme{Data: 3, Parity: 3}) {
		t.Fatalf("Scheme = %v", got)
	}
	coded := f.newFile(t, "", "coded.bin", randomText(3<<20))
	f.storeAll(t)
	if err := f.SetScheme(t.Context(), placement.OneCopy, false); err != nil {
		t.Fatal(err)
	}
	small := f.newFile(t, "", "note.txt", "a small note")
	f.storeAll(t)

	for id, want := range map[journal.EntryID]content.Scheme{before: placement.Default, coded: {Data: 3, Parity: 3}, small: placement.OneCopy} {
		entry, _ := f.drive.Index.Entry(id)
		if chunk := entry.Versions[0].Chunks[0]; chunk.Scheme == nil || *chunk.Scheme != want {
			t.Errorf("%s: %+v, want %v", entry.Name, chunk.Scheme, want)
		}
	}
	if f.read(t, coded) == "" {
		t.Error("the 3+3 file doesn't read back")
	}
}

// A folder can keep one copy of new files in it and below, and a subfolder
// can go back to coding (#362).
func TestFoldersKeepingOneCopy(t *testing.T) {
	f := newFiles(t)
	withAccounts(f)
	ctx := t.Context()
	folder := func(parent journal.EntryID, name string) journal.EntryID {
		t.Helper()
		id := journal.EntryID(name)
		if err := f.drive.Record(ctx, journal.Change{Kind: journal.Create, Entry: id, Parent: parent, Name: name, Folder: true}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	photos := folder("", "photos")
	raw := folder(photos, "raw")
	edited := folder(photos, "edited")
	if err := f.SetOneCopy(ctx, photos, true); err != nil {
		t.Fatal(err)
	}
	if err := f.SetOneCopy(ctx, edited, false); err != nil {
		t.Fatal(err)
	}
	if !f.OneCopy(raw) || f.OneCopy(edited) || f.OneCopy("") {
		t.Fatalf("one copy: raw %v, edited %v, root %v", f.OneCopy(raw), f.OneCopy(edited), f.OneCopy(""))
	}
	if entry, _ := f.drive.Index.Entry(raw); entry.Keep != "" {
		t.Errorf("raw chose %q itself", entry.Keep)
	}
	if entry, _ := f.drive.Index.Entry(edited); entry.Keep != journal.KeepCoded {
		t.Errorf("edited chose %q", entry.Keep)
	}

	inRaw := f.newFile(t, raw, "a.bin", randomText(3<<20))
	inEdited := f.newFile(t, edited, "b.bin", randomText(3<<20))
	f.storeAll(t)
	for id, want := range map[journal.EntryID]content.Scheme{inRaw: placement.OneCopy, inEdited: placement.Default} {
		entry, _ := f.drive.Index.Entry(id)
		if chunk := entry.Versions[0].Chunks[0]; chunk.Scheme == nil || *chunk.Scheme != want {
			t.Errorf("%s: %+v, want %v", entry.Name, chunk.Scheme, want)
		}
	}

	if err := f.SetOneCopy(ctx, photos, false); err != nil {
		t.Fatal(err)
	}
	if f.OneCopy(raw) || f.OneCopy(photos) {
		t.Error("still one copy after turning it off")
	}
	if err := f.SetOneCopy(ctx, "missing", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing folder = %v", err)
	}
}

// A One copy folder can send its files to the accounts it ticks, in the
// account order or spread to the one holding the least (#482, #550).
func TestOneCopyFilesGoWhereTheFolderSays(t *testing.T) {
	f := newFiles(t)
	p, _ := withAccounts(f)
	ctx := t.Context()
	if err := f.drive.Record(ctx, journal.Change{Kind: journal.Create, Entry: "photos", Name: "photos", Folder: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.SetOneCopy(ctx, "photos", true); err != nil {
		t.Fatal(err)
	}
	on := func(spread bool, ticked ...string) string {
		t.Helper()
		if err := f.SetOneCopyWhere(ctx, "photos", ticked, spread); err != nil {
			t.Fatal(err)
		}
		id := f.newFile(t, "photos", fmt.Sprint(ticked, spread, ".bin"), randomText(3<<20))
		f.storeAll(t)
		return f.chunk(t, id).Places[0].Account
	}
	if got := on(false, "e", "d"); got != "d" {
		t.Errorf("ticked accounts: on %s, want d", got)
	}
	if got := on(false, placement.Overflow); got != placement.Overflow {
		t.Errorf("Telegram ticked: on %q", got)
	}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		p.used[id] += 1 << 30
	}
	if got := on(true); got != "f" {
		t.Errorf("spread: on %s, want f, the one holding least", got)
	}
	if got := on(true, "b", "c"); got != "b" && got != "c" {
		t.Errorf("spread over ticked: on %s", got)
	}
	if ticked, spread := f.OneCopyWhere("photos"); !spread || len(ticked) != 2 {
		t.Errorf("where %v %v", ticked, spread)
	}
}

// A coded folder's files go first to the accounts it ticked, the others
// taking what they can't (#573).
func TestCodedFilesGoFirstWhereTheFolderSays(t *testing.T) {
	f := newFiles(t)
	withAccounts(f)
	ctx := t.Context()
	if err := f.SetScheme(ctx, content.Scheme{Data: 4, Parity: 1}, false); err != nil {
		t.Fatal(err)
	}
	if err := f.drive.Record(ctx, journal.Change{Kind: journal.Create, Entry: "docs", Name: "docs", Folder: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.SetOneCopyWhere(ctx, "docs", []string{"f", "e", "d", "c", "b"}, false); err != nil {
		t.Fatal(err)
	}
	id := f.newFile(t, "docs", "big.bin", randomText(3<<20))
	f.storeAll(t)
	var on []string
	for _, place := range f.chunk(t, id).Places {
		on = append(on, place.Account)
	}
	if slices.Sort(on); !slices.Equal(on, []string{"b", "c", "d", "e", "f"}) {
		t.Errorf("pieces on %v, want the ticked b to f", on)
	}
}

// Coded files spread over the accounts holding the least when their folder,
// or the Compartment where no folder chose, says so, and go in the account
// order until then; the repair pass does the same (#664).
func TestCodedFilesSpreadEvenly(t *testing.T) {
	f := newFiles(t)
	p, _ := withAccounts(f)
	ctx := t.Context()
	p.overflowFull = true
	if err := f.SetScheme(ctx, content.Scheme{Data: 3, Parity: 2}, false); err != nil {
		t.Fatal(err)
	}
	if err := f.drive.Record(ctx, journal.Change{Kind: journal.Create, Entry: "docs", Name: "docs", Folder: true}); err != nil {
		t.Fatal(err)
	}
	p.used["a"] = 1 << 30
	left := func(chunk content.Chunk) string {
		for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
			if !slices.ContainsFunc(chunk.Places, func(place content.Place) bool { return place.Account == id }) {
				return id
			}
		}
		return ""
	}
	stored := func(folder journal.EntryID, name string) content.Chunk {
		t.Helper()
		id := f.newFile(t, folder, name, randomText(3<<20))
		f.storeAll(t)
		return f.chunk(t, id)
	}
	if got := left(stored("docs", "before.bin")); got != "f" {
		t.Errorf("in the account order: left out %q, want f", got)
	}
	if err := f.SetOneCopyWhere(ctx, "docs", nil, true); err != nil {
		t.Fatal(err)
	}
	spread := stored("docs", "spread.bin")
	if got := left(spread); got != "a" {
		t.Errorf("spread by the folder: left out %q, want a, holding the most", got)
	}

	p.draining = map[string]bool{"b": true}
	p.rooms = slices.DeleteFunc(p.rooms, func(account placement.Account) bool { return account.ID == "b" })
	p.rooms = append(p.rooms, placement.Account{ID: "g", Room: 5 << 30})
	seen := seen{delisted: func(string) bool { return false }, draining: p.Draining}
	for folder, want := range map[journal.EntryID]string{"docs": "g", "": "a"} {
		_, targets, _, ok := f.layout(spread, folder, content.Scheme{Data: 3, Parity: 2}, false, seen)
		if !ok || !slices.Contains(targets, want) {
			t.Errorf("draining b from %q: %v, want %s in its place", folder, targets, want)
		}
	}
	p.draining, p.rooms = nil, append([]placement.Account{{ID: "b", Room: 5 << 30}}, p.rooms[:len(p.rooms)-1]...)

	if err := f.SetChosen(ctx, nil, true); err != nil {
		t.Fatal(err)
	}
	if got := left(stored("", "whole.bin")); got != "a" {
		t.Errorf("spread by the Compartment: left out %q, want a", got)
	}
}
