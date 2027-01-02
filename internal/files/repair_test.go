package files

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

func (f *testFiles) chunk(t *testing.T, id journal.EntryID) content.Chunk {
	t.Helper()
	entry, _ := f.drive.Index.Entry(id)
	return entry.Versions[0].Chunks[0]
}

func (f *testFiles) repair(t *testing.T, want int) {
	t.Helper()
	if report, err := f.Repair(t.Context()); err != nil || report.LessProtected != want {
		t.Fatalf("Repair: %d less protected, %v; want %d", report.LessProtected, err, want)
	}
}

func objectCount(t *testing.T, store storage.Store) int {
	t.Helper()
	objects, err := store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return len(objects)
}

// A piece gone from an account that answers is put back, and one on an
// account removed from the config is rebuilt on another (#362).
func TestRepairRebuildsLostPieces(t *testing.T) {
	f := newFiles(t)
	p, stores := withAccounts(f)
	text := randomText(3 << 20)
	id := f.newFile(t, "", "big.bin", text)
	f.storeAll(t)
	f.repair(t, 0)

	before := f.chunk(t, id)
	stores["c"].Delete(t.Context(), before.Places[2].Ref)
	f.repair(t, 0)
	if after := f.chunk(t, id); after.Places[2].Account != "c" || objectCount(t, stores["c"]) != 1 {
		t.Errorf("the lost piece: %+v", after.Places[2])
	}

	p.delisted = map[string]bool{"d": true}
	stores["g"] = &storagetest.Named{}
	p.rooms = append(p.rooms, placement.Account{ID: "g", Room: 5 << 30})
	f.repair(t, 0)
	after := f.chunk(t, id)
	if to := after.Places[3].Account; to != "f" && to != "g" {
		t.Errorf("the delisted account's piece: %+v", after.Places[3])
	}
	for _, i := range []int{0, 1} {
		stores[after.Places[i].Account].Delete(t.Context(), after.Places[i].Ref)
	}
	if f.read(t, id) != text {
		t.Error("doesn't read back after losing two more")
	}
}

// Pieces doubled up for want of accounts spread once there are more, and
// the objects left behind are deleted.
func TestRepairSpreadsDoubledPieces(t *testing.T) {
	f := newFiles(t)
	p, stores := withAccounts(f)
	all := p.rooms
	p.rooms = all[:3]
	id := f.newFile(t, "", "big.bin", randomText(3<<20))
	f.storeAll(t)
	f.repair(t, 1)

	p.rooms = all
	f.repair(t, 0)
	held := map[string]int{}
	for _, place := range f.chunk(t, id).Places {
		held[place.Account]++
	}
	for _, account := range []string{"a", "b", "c", "d", "e"} {
		if held[account] != 1 || objectCount(t, stores[account]) != 1 {
			t.Errorf("%s: %d pieces recorded, %d objects", account, held[account], objectCount(t, stores[account]))
		}
	}
	if held[placement.Overflow] != 1 {
		t.Errorf("Telegram: %d pieces", held[placement.Overflow])
	}
}

// A Chunk put on Telegram for want of room is coded onto the accounts once
// they have room, and its Telegram object deleted; so is one from before
// accounts (#445).
func TestRepairRecodesOverflow(t *testing.T) {
	f := newFiles(t)
	old := f.newFile(t, "", "old.bin", randomText(2<<20))
	f.storeAll(t)
	p, _ := withAccounts(f)
	all := p.rooms
	p.rooms = nil
	text := randomText(3 << 20)
	id := f.newFile(t, "", "big.bin", text)
	f.storeAll(t)
	if chunk := f.chunk(t, id); chunk.Scheme == nil || chunk.Scheme.Copies != 1 || chunk.Places[0].Account != placement.Overflow {
		t.Fatalf("on Telegram: %+v", chunk)
	}
	f.repair(t, 1)

	p.rooms = all
	f.repair(t, 0)
	if chunk := f.chunk(t, id); chunk.Scheme.Data != 4 || len(chunk.Places) != 6 || chunk.Places[5].Account != "f" {
		t.Errorf("recoded onto the six accounts, Telegram last taking none: %+v", chunk)
	}
	if f.read(t, id) != text {
		t.Error("reads back different")
	}
	if chunk := f.chunk(t, old); !chunk.Placed() || chunk.Scheme.Data != 4 {
		t.Errorf("the whole Chunk from before accounts stayed: %+v", chunk)
	}
	if n := objectCount(t, f.drive.Content.Store); n != 0 {
		t.Errorf("Telegram holds %d objects, want none", n)
	}
}

type unlistable struct{ *storagetest.Named }

func (unlistable) List(context.Context) ([]storage.Object, error) {
	return nil, errors.New("account suspended")
}

// What is on an account that can't be listed is waited for, not rebuilt.
func TestRepairWaitsForAFailingAccount(t *testing.T) {
	f := newFiles(t)
	_, stores := withAccounts(f)
	id := f.newFile(t, "", "big.bin", randomText(3<<20))
	f.storeAll(t)
	before := f.chunk(t, id)
	stores["b"] = unlistable{stores["b"].(*storagetest.Named)}
	f.repair(t, 0)
	if after := f.chunk(t, id); after.Places[1] != before.Places[1] {
		t.Errorf("moved off a failing account: %+v", after.Places[1])
	}
}

// A draining account's pieces move to accounts that aren't, and the report
// says it holds nothing more (#363).
func TestRepairDrainsAnAccount(t *testing.T) {
	f := newFiles(t)
	p, stores := withAccounts(f)
	stores["g"] = &storagetest.Named{}
	p.rooms = append(p.rooms, placement.Account{ID: "g", Room: 5 << 30})
	text := randomText(3 << 20)
	id := f.newFile(t, "", "big.bin", text)
	f.storeAll(t)
	on := f.chunk(t, id).Places[0].Account
	p.draining = map[string]bool{on: true}
	report, err := f.Repair(t.Context())
	if err != nil || report.LessProtected != 0 || report.Held[on] != 0 {
		t.Fatalf("Repair: %+v, %v", report, err)
	}
	for _, place := range f.chunk(t, id).Places {
		if place.Account == on {
			t.Errorf("a piece is still on draining %s", on)
		}
	}
	if objectCount(t, stores[on]) != 0 || f.read(t, id) != text {
		t.Error("the draining account wasn't emptied, or the file reads back different")
	}
}

// What a draining account and accounts a space left still hold show as
// Movements before the pass moves them, and each Chunk moved is told as
// the Movement it was for (#574).
func TestRepairCountsWhatEachMovementHasLeft(t *testing.T) {
	f := newFiles(t)
	p, stores := withAccounts(f)
	stores["g"] = &storagetest.Named{}
	p.rooms = append(p.rooms, placement.Account{ID: "g", Room: 5 << 30})
	id := f.newFile(t, "", "big.bin", randomText(3<<20))
	f.storeAll(t)
	var first *Report
	f.Counted = func(report Report) {
		if first == nil {
			first = &report
		}
	}
	moved := map[Movement]int64{}
	f.Moved = func(kind Movement, bytes int64, _ time.Duration) { moved[kind] += bytes }
	pass := func(kind Movement, from string) {
		t.Helper()
		first, moved = nil, map[Movement]int64{}
		piece := f.chunk(t, id).PieceSize()
		report, err := f.Repair(t.Context())
		if err != nil || first == nil {
			t.Fatalf("Repair: %v, counted %v", err, first)
		}
		if got := first.Left[kind]; !slices.Equal(got.From, []string{from}) || got.Versions != 1 || got.Bytes != piece {
			t.Errorf("%s before: %+v, want %s, 1 Version, %d bytes", kind, got, from, piece)
		}
		if moved[kind] != piece || len(report.Left) != 0 {
			t.Errorf("%s: moved %v, left after %+v", kind, moved, report.Left)
		}
	}
	draining := f.chunk(t, id).Places[0].Account
	p.draining = map[string]bool{draining: true}
	pass(Drain, draining)

	p.draining = nil
	left := f.chunk(t, id).Places[1].Account
	var chosen []string
	for _, room := range f.Rooms() {
		if room.ID != left {
			chosen = append(chosen, room.ID)
		}
	}
	if err := f.SetChosen(t.Context(), chosen, false); err != nil {
		t.Fatal(err)
	}
	pass(Leave, left)
}

// Files from before accounts move a batch a pass, and the report counts
// what is left (#445).
func TestRepairMovesOldFilesInBatches(t *testing.T) {
	f := newFiles(t)
	var ids []journal.EntryID
	for _, name := range []string{"a.bin", "b.bin", "c.bin"} {
		ids = append(ids, f.newFile(t, "", name, randomText(2<<20)))
	}
	f.storeAll(t)
	withAccounts(f)
	defer func(was int64) { moveBatch = was }(moveBatch)
	moveBatch = 1

	for left := 2; left >= 0; left-- {
		report, err := f.Repair(t.Context())
		if err != nil || report.Moved != 1 || report.Old != left || report.Versions != 3 {
			t.Fatalf("pass leaving %d: %+v, %v", left, report, err)
		}
	}
	for _, id := range ids {
		if !f.chunk(t, id).Placed() {
			t.Errorf("%s didn't move", id)
		}
	}
	if n := objectCount(t, f.drive.Content.Store); n != 0 {
		t.Errorf("Telegram holds %d objects, want none: the accounts above it had room", n)
	}
}

// An old Chunk no account has room for doesn't use up a pass's batch, so
// the old Chunks after it still move (#603).
func TestRepairMovesPastOldFilesWithNoRoom(t *testing.T) {
	f := newFiles(t)
	big := f.newFile(t, "", "big.bin", randomText(2<<20))
	small := f.newFile(t, "", "small.txt", randomText(10<<10))
	for big > small {
		big = f.newFile(t, "", "big.bin", randomText(2<<20))
	}
	f.storeAll(t)
	p, _ := withAccounts(f)
	for i := range p.rooms {
		p.rooms[i].Room = 300 << 10
	}
	p.overflowFull = true
	defer func(was int64) { moveBatch = was }(moveBatch)
	moveBatch = 1

	report, err := f.Repair(t.Context())
	if err != nil || report.Moved != 1 || !f.chunk(t, small).Placed() {
		t.Fatalf("Repair: %+v, %v; the small file placed: %v", report, err, f.chunk(t, small).Placed())
	}
	if f.chunk(t, big).Placed() {
		t.Error("the big file moved without room")
	}
	if len(report.Stuck) != 0 {
		t.Errorf("stuck though the pass moved some: %v", report.Stuck)
	}
}

// A pass that moves nothing of a Movement says why: no room, or the last
// failure (#603).
func TestRepairSaysWhyAMovementIsStuck(t *testing.T) {
	f := newFiles(t)
	f.newFile(t, "", "old.bin", randomText(2<<20))
	f.storeAll(t)
	p, stores := withAccounts(f)
	rooms := p.rooms
	p.rooms, p.overflowFull = nil, true
	report, err := f.Repair(t.Context())
	if err != nil || report.Stuck[Onto] != noRoom {
		t.Fatalf("no room: %+v, %v", report.Stuck, err)
	}
	p.rooms = rooms
	stores["a"] = corrupting{stores["a"].(*storagetest.Named)}
	report, err = f.Repair(t.Context())
	if err != nil || report.Stuck[Onto] == "" || report.Stuck[Onto] == noRoom {
		t.Fatalf("failing: %+v, %v", report.Stuck, err)
	}
	stores["a"] = stores["a"].(corrupting).Named
	if report, err = f.Repair(t.Context()); err != nil || report.Stuck != nil || report.Moved != 1 {
		t.Errorf("moved: %+v, %v", report, err)
	}
}

type corrupting struct{ *storagetest.Named }

func (c corrupting) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	data, err := c.Named.Get(ctx, ref, offset, length)
	if len(data) > 0 {
		data[0] ^= 1
	}
	return data, err
}

// An old Chunk's Telegram copy stays when a new piece doesn't read back
// sound (#445).
func TestRepairKeepsAnOldChunkWhoseNewPiecesFail(t *testing.T) {
	f := newFiles(t)
	id := f.newFile(t, "", "old.bin", randomText(2<<20))
	f.storeAll(t)
	_, stores := withAccounts(f)
	stores["a"] = corrupting{stores["a"].(*storagetest.Named)}
	before := f.chunk(t, id)
	if report, err := f.Repair(t.Context()); err != nil || report.Moved != 0 || report.Old != 1 {
		t.Fatalf("Repair: %+v, %v", report, err)
	}
	if after := f.chunk(t, id); after.Placed() || after.Ref != before.Ref {
		t.Errorf("moved anyway: %+v", after)
	}
	if objectCount(t, stores["b"]) != 0 {
		t.Error("the pieces put weren't deleted")
	}
}

// The report counts old whole Chunks as Telegram's, and what the files
// take before coding (#445).
func TestRepairCountsOldFilesOnTelegram(t *testing.T) {
	f := newFiles(t)
	id := f.newFile(t, "", "old.bin", randomText(2<<20))
	f.storeAll(t)
	withAccounts(f)
	defer func(was int64) { moveBatch = was }(moveBatch)
	moveBatch = 0
	size := f.chunk(t, id).Size
	report, err := f.Repair(t.Context())
	if err != nil || report.Held[placement.Overflow] != size || report.Bytes != size {
		t.Fatalf("Repair: %+v, %v; want %d on Telegram", report, err, size)
	}
}

// A space limited to some accounts puts new files only there, and the
// repair pass moves what it had elsewhere onto them (#424).
func TestRepairKeepsASpaceOnItsChosenAccounts(t *testing.T) {
	f := newFiles(t)
	p, stores := withAccounts(f)
	stores["g"] = &storagetest.Named{}
	p.rooms = append(p.rooms, placement.Account{ID: "g", Room: 5 << 30})
	id := f.newFile(t, "", "big.bin", randomText(3<<20))
	f.storeAll(t)
	chosen := []string{"a", "b", "c", "d", "e", placement.Overflow}
	if err := f.SetChosen(t.Context(), chosen, false); err != nil {
		t.Fatal(err)
	}
	if rooms := f.Rooms(); len(rooms) != 6 {
		t.Errorf("rooms %+v", rooms)
	}
	if report, err := f.Repair(t.Context()); err != nil || report.LessProtected != 0 {
		t.Fatalf("Repair: %+v, %v", report, err)
	}
	for _, place := range f.chunk(t, id).Places {
		if !slices.Contains(chosen, place.Account) {
			t.Errorf("a piece is still on %s", place.Account)
		}
	}
	for _, account := range []string{"f", "g"} {
		if n := objectCount(t, stores[account]); n != 0 {
			t.Errorf("%s still holds %d objects", account, n)
		}
	}
	if err := f.SetChosen(t.Context(), nil, false); err != nil || f.Chosen() != nil {
		t.Errorf("every account again: %v, %v", f.Chosen(), err)
	}
}

// Telegram at its limit takes nothing: coded Chunks go wholly on the
// accounts, and with no account left a Version waits in Staging (#451).
func TestTelegramAtItsLimitTakesNothing(t *testing.T) {
	f := newFiles(t)
	p, _ := withAccounts(f)
	p.overflowFull = true
	id := f.newFile(t, "", "big.bin", randomText(3<<20))
	f.storeAll(t)
	for _, place := range f.chunk(t, id).Places {
		if place.Account == placement.Overflow {
			t.Fatalf("a piece went on Telegram at its limit: %+v", f.chunk(t, id))
		}
	}
	p.rooms = nil
	f.newFile(t, "", "waits.bin", randomText(3<<20))
	versions := f.staging.Versions()
	if err := f.store(t.Context(), versions[len(versions)-1]); !errors.Is(err, placement.ErrNoRoom) || len(f.staging.Versions()) != 1 {
		t.Errorf("stored with nowhere to go: %v", err)
	}
}

// A repair pass gives its figures before it moves anything and again after
// each batch it records (#461, #574), then returns them as they are after.
func TestRepairCountsBeforeItMoves(t *testing.T) {
	f := newFiles(t)
	f.newFile(t, "", "old.bin", randomText(2<<20))
	f.storeAll(t)
	withAccounts(f)
	var before []Report
	f.Counted = func(report Report) { before = append(before, report) }
	after, err := f.Repair(t.Context())
	if err != nil || len(before) != 2 {
		t.Fatalf("Repair: %d counts, %v", len(before), err)
	}
	if before[0].Old != 1 || before[0].Moved != 0 || before[1].Old != 0 || after.Old != 0 || after.Moved != 1 {
		t.Errorf("before %+v, after the batch %+v, after %+v", before[0], before[1], after)
	}
	if left := before[0].Left[Onto]; left.Versions != 1 || left.Bytes == 0 || !slices.Equal(left.From, []string{placement.Overflow}) {
		t.Errorf("onto the accounts before: %+v", left)
	}
}

// What is left goes down after each Chunk, before the batch is recorded,
// and a Movement is being worked from the start of a Chunk to its end
// (#617).
func TestRepairTellsWhatIsLeftAfterEachChunk(t *testing.T) {
	f := newFiles(t)
	for _, name := range []string{"a.bin", "b.bin", "c.bin"} {
		f.newFile(t, "", name, randomText(2<<20))
	}
	f.storeAll(t)
	withAccounts(f)
	var counted int
	var began, ended atomic.Int64
	f.Moving = func(kind Movement) func() {
		if kind != Onto {
			t.Errorf("began %s", kind)
		}
		began.Add(1)
		return func() { ended.Add(1) }
	}
	f.Counted = func(Report) { counted++ }
	var left []int
	var bytes []int64
	f.Left = func(each map[Movement]Left) {
		if counted != 1 {
			t.Errorf("recorded before the batch was full: counted %d times", counted)
		}
		left, bytes = append(left, each[Onto].Versions), append(bytes, each[Onto].Bytes)
	}
	if _, err := f.Repair(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(left, []int{2, 1, 0}) || bytes[0] != 2*bytes[1] || bytes[2] != 0 {
		t.Errorf("left %v files, %v bytes", left, bytes)
	}
	if began.Load() != 3 || ended.Load() != 3 {
		t.Errorf("began %d, ended %d", began.Load(), ended.Load())
	}
}

// A pass records the Chunks it moves together, not a record each (#479).
func TestRepairRecordsItsMovesTogether(t *testing.T) {
	f := newFiles(t)
	var ids []journal.EntryID
	for _, name := range []string{"a.bin", "b.bin", "c.bin", "d.bin"} {
		ids = append(ids, f.newFile(t, "", name, randomText(2<<20)))
	}
	f.storeAll(t)
	withAccounts(f)
	records := 0
	f.drive.Recorded = func() { records++ }
	report, err := f.Repair(t.Context())
	if err != nil || report.Moved != 4 {
		t.Fatalf("Repair: %+v, %v", report, err)
	}
	if records != 1 {
		t.Errorf("%d records for 4 moves, want 1", records)
	}
	for _, id := range ids {
		if !f.chunk(t, id).Placed() {
			t.Errorf("%s didn't move", id)
		}
	}
}

// When a batch can't be recorded whole, as one of its files went
// meanwhile, the rest are still recorded one by one (#479).
func TestRepairRecordsTheRestOfABadBatch(t *testing.T) {
	f := newFiles(t)
	keep := f.newFile(t, "", "keep.bin", randomText(2<<20))
	gone := f.newFile(t, "", "gone.bin", randomText(2<<20))
	f.storeAll(t)
	withAccounts(f)
	batch := []putAnew{}
	for _, id := range []journal.EntryID{keep, gone} {
		chunk := f.chunk(t, id)
		moved := chunk
		moved.Ref = "elsewhere"
		batch = append(batch, putAnew{change: journal.Change{Kind: journal.Replace, Chunk: &moved}, old: true})
	}
	if err := f.drive.Record(t.Context(), journal.Change{Kind: journal.Delete, Entry: gone}, journal.Change{Kind: journal.Purge, Entry: gone}); err != nil {
		t.Fatal(err)
	}
	if got := f.recordReplaced(t.Context(), batch); got != 1 {
		t.Errorf("recorded %d old Chunks, want 1", got)
	}
	if f.chunk(t, keep).Ref != "elsewhere" {
		t.Error("the file still there wasn't recorded")
	}
}

// Draining Telegram moves its pieces onto the accounts, and it takes no
// new ones (#438).
func TestRepairDrainsTelegram(t *testing.T) {
	f := newFiles(t)
	p, stores := withAccounts(f)
	stores["g"] = &storagetest.Named{}
	p.rooms = append(p.rooms, placement.Account{ID: "g", Room: 5 << 30})
	p.order = []string{placement.Overflow, "a", "b", "c", "d", "e", "f", "g"}
	text := randomText(3 << 20)
	id := f.newFile(t, "", "big.bin", text)
	f.storeAll(t)
	if !slices.ContainsFunc(f.chunk(t, id).Places, func(place content.Place) bool { return place.Account == placement.Overflow }) {
		t.Fatal("Telegram holds no piece to drain")
	}
	p.draining = map[string]bool{placement.Overflow: true}
	p.overflowFull = true
	report, err := f.Repair(t.Context())
	if err != nil || report.Held[placement.Overflow] != 0 {
		t.Fatalf("Repair: %+v, %v", report, err)
	}
	for _, place := range f.chunk(t, id).Places {
		if place.Account == placement.Overflow {
			t.Error("a piece is still on Telegram")
		}
	}
	if f.read(t, id) != text {
		t.Error("the file reads back different")
	}
}

type listCounting struct {
	storage.Store
	lists *int
}

func (l listCounting) List(ctx context.Context) ([]storage.Object, error) {
	*l.lists++
	return l.Store.List(ctx)
}

type namedListCounting struct {
	*storagetest.Named
	lists *int
}

func (l namedListCounting) List(ctx context.Context) ([]storage.Object, error) {
	*l.lists++
	return l.Named.List(ctx)
}

// A pass that only goes on moving lists no account, and still moves old
// Chunks a batch at a time and empties a draining account (#538).
func TestRepairUnlistedMovesWithoutListing(t *testing.T) {
	f := newFiles(t)
	var ids []journal.EntryID
	for _, name := range []string{"a.bin", "b.bin"} {
		ids = append(ids, f.newFile(t, "", name, randomText(2<<20)))
	}
	f.storeAll(t)
	p, stores := withAccounts(f)
	lists := 0
	f.drive.Content.Store = listCounting{f.drive.Content.Store, &lists}
	for id, store := range stores {
		stores[id] = namedListCounting{store.(*storagetest.Named), &lists}
	}
	defer func(was int64) { moveBatch = was }(moveBatch)
	moveBatch = 1

	for left := 1; left >= 0; left-- {
		report, err := f.RepairUnlisted(t.Context())
		if err != nil || report.Moved != 1 || report.Old != left {
			t.Fatalf("pass leaving %d: %+v, %v", left, report, err)
		}
	}
	p.draining = map[string]bool{f.chunk(t, ids[0]).Places[0].Account: true}
	if _, err := f.RepairUnlisted(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, place := range f.chunk(t, ids[0]).Places {
		if p.draining[place.Account] {
			t.Errorf("a piece is still on draining %s", place.Account)
		}
	}
	if lists != 0 {
		t.Errorf("listed %d times", lists)
	}
}

func (f *testFiles) choose(t *testing.T, accounts ...string) {
	t.Helper()
	if err := f.SetChosen(t.Context(), accounts, false); err != nil {
		t.Fatal(err)
	}
}

// A space on one account says it needs more, and once it keeps One copy
// everything moves there as one copy: old Chunks of any size, pieces and
// small files' copies (#607).
func TestRepairMovesEverythingOntoOneAccountAsOneCopy(t *testing.T) {
	f := newFiles(t)
	texts := map[journal.EntryID]string{}
	add := func(name string, size int) {
		text := randomText(size)
		texts[f.newFile(t, "", name, text)] = text
	}
	add("old.bin", 3<<20)
	add("old.txt", 10<<10)
	f.storeAll(t)
	_, stores := withAccounts(f)
	add("coded.bin", 3<<20)
	add("copied.txt", 20<<10)
	f.storeAll(t)
	f.choose(t, "d")

	for range 2 {
		f.Repair(t.Context())
	}
	report, err := f.Repair(t.Context())
	if want := "needs 3 accounts, only 1 chosen"; err != nil || report.Stuck[Onto] != want || report.Stuck[Leave] != want {
		t.Fatalf("under 4+2: %+v, %v", report.Stuck, err)
	}

	if err := f.SetScheme(t.Context(), placement.OneCopy, false); err != nil {
		t.Fatal(err)
	}
	if report, err = f.Repair(t.Context()); err != nil || len(report.Left) != 0 || report.LessProtected != 0 || report.Stuck != nil {
		t.Fatalf("under One copy: %+v, %v", report, err)
	}
	for id, text := range texts {
		if chunk := f.chunk(t, id); *chunk.Scheme != placement.OneCopy || chunk.Places[0].Account != "d" {
			t.Errorf("%s: %+v", id, chunk)
		}
		if f.read(t, id) != text {
			t.Errorf("%s reads back different", id)
		}
	}
	for account, store := range stores {
		want := 0
		if account == "d" {
			want = len(texts)
		}
		if n := objectCount(t, store); n != want {
			t.Errorf("%s holds %d objects, want %d", account, n, want)
		}
	}
}

// Under One copy, pieces that needn't move, or still fit, stay pieces; a
// draining or lost account that leaves too few makes them one copy (#607).
func TestRepairMergesOnlyWhatCannotBePlaced(t *testing.T) {
	for name, leave := range map[string]func(*fakePlacement, ...string){
		"draining": func(p *fakePlacement, ids ...string) {
			p.draining = map[string]bool{}
			for _, id := range ids {
				p.draining[id] = true
			}
		},
		"lost": func(p *fakePlacement, ids ...string) {
			p.delisted = map[string]bool{}
			for _, id := range ids {
				p.delisted[id] = true
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFiles(t)
			p, _ := withAccounts(f)
			p.overflowFull = true
			text := randomText(3 << 20)
			id := f.newFile(t, "", "big.bin", text)
			f.storeAll(t)
			if err := f.SetScheme(t.Context(), placement.OneCopy, false); err != nil {
				t.Fatal(err)
			}
			leave(p, "a")
			f.repair(t, 1)
			if chunk := f.chunk(t, id); chunk.Scheme.Data != 4 {
				t.Fatalf("merged though its pieces fit: %+v", chunk)
			}
			p.rooms = p.rooms[:2]
			leave(p, "a", "c")
			f.repair(t, 0)
			if chunk := f.chunk(t, id); *chunk.Scheme != placement.OneCopy || chunk.Places[0].Account != "b" {
				t.Errorf("not one copy on the account left: %+v", chunk)
			}
			if f.read(t, id) != text {
				t.Error("reads back different")
			}
		})
	}
}

// Enough accounts chosen but too few with room says that, not that too few
// are chosen (#607).
func TestRepairSaysTooFewAccountsHaveRoom(t *testing.T) {
	f := newFiles(t)
	f.newFile(t, "", "old.bin", randomText(2<<20))
	f.storeAll(t)
	p, _ := withAccounts(f)
	f.choose(t, "a", "b", "c")
	for room, want := range map[int]string{0: noRoom, 1: "needs 3 accounts with room, only 1 has it", 2: "needs 3 accounts with room, only 2 have it"} {
		for i := range p.rooms {
			p.rooms[i].Room = 0
			if i < room {
				p.rooms[i].Room = 5 << 30
			}
		}
		if report, err := f.Repair(t.Context()); err != nil || report.Stuck[Onto] != want {
			t.Errorf("%d with room: %v, %v; want %q", room, report.Stuck, err, want)
		}
	}
}
