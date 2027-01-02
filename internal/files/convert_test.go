package files

import (
	"slices"
	"testing"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
	"obsignet/internal/storage/storagetest"
)

var wider = content.Scheme{Data: 3, Parity: 3}

func (f *testFiles) setScheme(t *testing.T, scheme content.Scheme, convert bool) {
	t.Helper()
	if err := f.SetScheme(t.Context(), scheme, convert); err != nil {
		t.Fatal(err)
	}
}

func (f *testFiles) pass(t *testing.T) Report {
	t.Helper()
	report, err := f.Repair(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// A changed scheme leaves stored files as they are, until they are
// converted: then each is coded anew, the old pieces go, and converting
// turns itself off. There and back, so each scheme follows the other (#626).
func TestConvertingStoredFiles(t *testing.T) {
	f := newFiles(t)
	_, stores := withAccounts(f)
	text, note := randomText(3<<20), randomText(20<<10)
	id, small := f.newFile(t, "", "big.bin", text), f.newFile(t, "", "note.txt", note)
	f.storeAll(t)

	f.setScheme(t, wider, false)
	if f.pass(t); *f.chunk(t, id).Scheme != placement.Default {
		t.Fatalf("converted without being asked: %+v", f.chunk(t, id))
	}
	for _, to := range []content.Scheme{wider, placement.Default, wider} {
		if bytes := f.ConvertBytes([]content.Scheme{to, *f.chunk(t, id).Scheme}); bytes[0] != f.chunk(t, id).Size || bytes[1] != 0 {
			t.Errorf("to %+v: %v bytes to convert", to, bytes)
		}
		f.setScheme(t, to, true)
		report := f.pass(t)
		if *f.chunk(t, id).Scheme != to || len(report.Left) != 0 || f.Converting() || f.Scheme() != to {
			t.Errorf("to %+v: %+v, left %+v, converting %v", to, f.chunk(t, id).Scheme, report.Left, f.Converting())
		}
		if f.read(t, id) != text || f.read(t, small) != note {
			t.Errorf("to %+v: reads back different", to)
		}
		objects := objectCount(t, f.drive.Content.Store)
		for _, store := range stores {
			objects += objectCount(t, store)
		}
		if want := to.Data + to.Parity + placement.SmallCopies; objects != want {
			t.Errorf("to %+v: %d objects, want %d", to, objects, want)
		}
	}
	if f.chunk(t, small).Scheme.Copies != placement.SmallCopies {
		t.Errorf("the small file: %+v", f.chunk(t, small))
	}
}

// New pieces never overwrite the old, which stay whole and recorded when a
// new one doesn't read back sound (#626).
func TestConvertingKeepsTheOldPiecesUntilTheNewAreSound(t *testing.T) {
	f := newFiles(t)
	_, stores := withAccounts(f)
	id := f.newFile(t, "", "big.bin", randomText(3<<20))
	f.storeAll(t)
	before := f.chunk(t, id)
	sound := stores["a"].(*storagetest.Named)
	stores["a"] = corrupting{sound}
	f.setScheme(t, wider, true)
	report, err := f.RepairUnlisted(t.Context())
	if err != nil || report.Stuck[Convert] == "" || report.Left[Convert].Versions != 1 || !f.Converting() {
		t.Fatalf("with a failing account: %+v, %v", report, err)
	}
	stores["a"] = sound
	if after := f.chunk(t, id); *after.Scheme != placement.Default {
		t.Fatalf("recorded anyway: %+v", after)
	}
	if err := f.drive.Content.Check(t.Context(), before); err != nil {
		t.Errorf("an old piece was lost: %v", err)
	}
	if n := objectCount(t, stores["b"]); n != 1 {
		t.Errorf("b holds %d objects, want only the old piece", n)
	}
}

// Stopped, what is converted keeps the new scheme and the rest the old;
// each pass converts a batch and says how much is left of how much (#626).
func TestConvertingStops(t *testing.T) {
	f := newFiles(t)
	withAccounts(f)
	ids := []journal.EntryID{f.newFile(t, "", "a.bin", randomText(2<<20)), f.newFile(t, "", "b.bin", randomText(2<<20))}
	f.storeAll(t)
	defer func(was int64) { moveBatch = was }(moveBatch)
	moveBatch = 1
	f.setScheme(t, wider, true)
	if left := f.pass(t).Left[Convert]; left.Versions != 1 || left.Of != 2*left.Bytes {
		t.Errorf("after one batch: %+v", left)
	}
	f.setScheme(t, wider, false)
	if report := f.pass(t); len(report.Left) != 0 {
		t.Errorf("stopped: %+v left", report.Left)
	}
	data := []int{f.chunk(t, ids[0]).Scheme.Data, f.chunk(t, ids[1]).Scheme.Data}
	if slices.Sort(data); !slices.Equal(data, []int{3, 4}) {
		t.Errorf("data pieces %v, want one of each scheme", data)
	}
}

// Without room a conversion waits, saying so, and goes on once there is
// some (#626).
func TestConvertingWaitsForRoom(t *testing.T) {
	f := newFiles(t)
	p, _ := withAccounts(f)
	id := f.newFile(t, "", "big.bin", randomText(3<<20))
	f.storeAll(t)
	rooms := p.rooms
	p.rooms, p.overflowFull = nil, true
	f.setScheme(t, wider, true)
	if report := f.pass(t); report.Stuck[Convert] != noRoom || !f.Converting() {
		t.Fatalf("no room: %+v, converting %v", report.Stuck, f.Converting())
	}
	p.rooms = rooms
	if f.pass(t); *f.chunk(t, id).Scheme != wider || f.Converting() {
		t.Errorf("with room: %+v, converting %v", f.chunk(t, id).Scheme, f.Converting())
	}
}

// A folder with its own choice, and archived files, are left alone (#626).
func TestConvertingLeavesOwnChoicesAndArchivedFiles(t *testing.T) {
	f := newFiles(t)
	p, _ := withAccounts(f)
	p.rooms, p.archive = p.rooms[:5], &placement.Account{ID: "f", Room: 5 << 30}
	if err := f.SetArchive(t.Context(), "f", true); err != nil {
		t.Fatal(err)
	}
	for _, change := range []journal.Change{
		{Kind: journal.Create, Entry: "single", Name: "single", Folder: true},
		{Kind: journal.Keep, Entry: "single", Keep: journal.KeepOneCopy},
		{Kind: journal.Create, Entry: "coded", Name: "coded", Folder: true},
		{Kind: journal.Keep, Entry: "coded", Keep: journal.KeepCoded},
		{Kind: journal.Create, Entry: "kept", Name: "kept", Folder: true},
		{Kind: journal.Archiving, Entry: "kept", Archiving: journal.ArchiveOn},
	} {
		if err := f.drive.Record(t.Context(), change); err != nil {
			t.Fatal(err)
		}
	}
	want := map[journal.EntryID]content.Scheme{}
	for folder, scheme := range map[journal.EntryID]content.Scheme{"single": placement.OneCopy, "coded": placement.Default, "kept": placement.OneCopy, "": wider} {
		want[f.newFile(t, folder, "big.bin", randomText(2<<20))] = scheme
	}
	f.storeAll(t)
	f.setScheme(t, wider, true)
	if f.pass(t); f.Converting() {
		t.Error("still converting")
	}
	for id, scheme := range want {
		if got := f.chunk(t, id).Scheme; *got != scheme {
			t.Errorf("%s is %+v, want %+v", id, got, scheme)
		}
	}
}

// Leaving One copy for a coded scheme leaves stored files as one copy,
// Telegram's too, counted less protected, until converted; one on a
// draining account is coded as it moves (#626).
func TestLeavingOneCopy(t *testing.T) {
	for _, on := range []string{"a", placement.Overflow} {
		f := newFiles(t)
		p, _ := withAccounts(f)
		p.order = []string{on, "a", "b", "c", "d", "e", "f"}
		f.setScheme(t, placement.OneCopy, false)
		id := f.newFile(t, "", "big.bin", randomText(3<<20))
		f.storeAll(t)
		f.setScheme(t, placement.Default, false)
		f.repair(t, 1)
		if chunk := f.chunk(t, id); *chunk.Scheme != placement.OneCopy || chunk.Places[0].Account != on {
			t.Fatalf("on %q: converted without being asked: %+v", on, chunk)
		}
		f.setScheme(t, placement.Default, true)
		f.repair(t, 0)
		if chunk := f.chunk(t, id); *chunk.Scheme != placement.Default {
			t.Errorf("on %q: %+v", on, chunk)
		}
		f.setScheme(t, placement.OneCopy, true)
		f.repair(t, 0)
		if chunk := f.chunk(t, id); *chunk.Scheme != placement.OneCopy || chunk.Places[0].Account != on {
			t.Errorf("back on %q: %+v", on, chunk)
		}
		f.setScheme(t, placement.Default, false)
		p.draining = map[string]bool{on: true}
		if on == placement.Overflow {
			p.overflowFull = true
		} else {
			p.rooms = p.rooms[1:]
		}
		f.repair(t, 0)
		if chunk := f.chunk(t, id); *chunk.Scheme != placement.Default {
			t.Errorf("drained off %q: %+v", on, chunk)
		}
	}
}
