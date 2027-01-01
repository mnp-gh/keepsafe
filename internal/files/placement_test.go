package files

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

type fakePlacement struct {
	rooms    []placement.Account
	used     map[string]int64
	delisted map[string]bool
	draining map[string]bool
	full     bool // Telegram at its limit
}

func (p *fakePlacement) Telegram() bool { return !p.full }

func (p *fakePlacement) Draining(account string) bool { return p.draining[account] }
func (p *fakePlacement) Any() bool                    { return true }

func (p *fakePlacement) Listed(account string) bool { return !p.delisted[account] }

func (p *fakePlacement) Rooms() []placement.Account { return p.rooms }
func (p *fakePlacement) Used() map[string]int64     { return maps.Clone(p.used) }
func (p *fakePlacement) Use(account string, bytes int64) {
	p.used[account] += bytes
}

// withAccounts gives f six empty Storage Accounts with room.
func withAccounts(f *testFiles) (*fakePlacement, map[string]storage.Store) {
	stores := map[string]storage.Store{}
	p := &fakePlacement{used: map[string]int64{}}
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		stores[id] = &storagetest.Store{}
		p.rooms = append(p.rooms, placement.Account{ID: id, Room: 5 << 30})
	}
	f.drive.Content.Accounts = storagetest.Fixed(stores)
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

	// A drive reopened over the same accounts finds every piece: nothing
	// damaged, nothing deleted as an orphan.
	accounts := f.drive.Content.Accounts.All()
	f.reopenWith(t, accounts)
	if err := f.drive.Check(t.Context()); err != nil || len(f.drive.Damaged()) != 0 || f.read(t, bigID) != big {
		t.Errorf("after reopening: %d damaged, %v", len(f.drive.Damaged()), err)
	}
}

type refusing struct{ *storagetest.Store }

func (refusing) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", errors.New("account suspended")
}

// An upload that fails before anything of its Version is stored chooses
// its accounts again next time.
func TestAFailedPlacementIsChosenAgain(t *testing.T) {
	f := newFiles(t)
	p, stores := withAccounts(f)
	stores["c"] = refusing{&storagetest.Store{}}
	id := f.newFile(t, "", "big.bin", randomText(2<<20))
	version := f.staging.Versions()[0]
	if err := f.store(t.Context(), version); err == nil {
		t.Fatal("stored over a refusing account")
	}
	if f.staging.Versions()[0].Plan != nil {
		t.Error("the plan was kept after a failure")
	}
	p.rooms = p.rooms[:2] // c and the rest are gone: 2 accounts, so copies plus Telegram
	if err := f.store(t.Context(), f.staging.Versions()[0]); err != nil {
		t.Fatal(err)
	}
	entry, _ := f.drive.Index.Entry(id)
	if chunk := entry.Versions[0].Chunks[0]; chunk.Scheme == nil || chunk.Scheme.Copies != 3 || chunk.Places[2].Account != "" {
		t.Errorf("chosen again: %+v", chunk)
	}
}

// New files follow the scheme set (#362); files already stored stay.
func TestStoringFollowsTheScheme(t *testing.T) {
	f := newFiles(t)
	withAccounts(f)
	before := f.newFile(t, "", "before.bin", randomText(3<<20))
	f.storeAll(t)
	if err := f.SetScheme(t.Context(), content.Scheme{Data: 3, Parity: 3}); err != nil {
		t.Fatal(err) // Files records any scheme; the vault checks it's offered
	}
	if got := f.Scheme(); got != (content.Scheme{Data: 3, Parity: 3}) {
		t.Fatalf("Scheme = %v", got)
	}
	coded := f.newFile(t, "", "coded.bin", randomText(3<<20))
	f.storeAll(t)
	if err := f.SetScheme(t.Context(), placement.OneCopy); err != nil {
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

	// Turned off at photos, edited's own "coded" is now what it would follow
	// anyway, but stays; raw follows photos back to coding.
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

// A One copy folder can send its files to a chosen account, or spread them
// to the account holding the least (#482).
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
	on := func(where string) string {
		t.Helper()
		if err := f.SetOneCopyWhere(ctx, "photos", where); err != nil {
			t.Fatal(err)
		}
		id := f.newFile(t, "photos", fmt.Sprint(where, ".bin"), randomText(3<<20))
		f.storeAll(t)
		return f.chunk(t, id).Places[0].Account
	}
	if got := on("account:d"); got != "d" {
		t.Errorf("chosen account: on %s, want d", got)
	}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		p.used[id] += 1 << 30
	}
	if got := on("spread"); got != "f" {
		t.Errorf("spread: on %s, want f, the one holding least", got)
	}
	if f.OneCopyWhere("photos") != "spread" {
		t.Errorf("where %q", f.OneCopyWhere("photos"))
	}
}
