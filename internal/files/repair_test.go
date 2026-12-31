package files

import (
	"context"
	"errors"
	"testing"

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
	stores["g"] = &storagetest.Store{}
	p.rooms = append(p.rooms, placement.Account{ID: "g", Room: 5 << 30})
	f.repair(t, 0)
	after := f.chunk(t, id)
	if to := after.Places[3].Account; to != "f" && to != "g" { // f held none: Telegram took its piece (#438)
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
	f.repair(t, 1) // nowhere to spread to yet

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
	if held[placement.Overflow] != 1 { // Telegram keeps the last parity piece (#438)
		t.Errorf("Telegram: %d pieces", held[placement.Overflow])
	}
}

// A Chunk put on Telegram for want of room is coded onto the accounts once
// they have room, and its Telegram object deleted; one from before accounts
// stays.
func TestRepairRecodesOverflow(t *testing.T) {
	f := newFiles(t)
	old := f.newFile(t, "", "old.bin", randomText(2<<20))
	f.storeAll(t) // no accounts yet: whole, as before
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
	if chunk := f.chunk(t, id); chunk.Scheme.Data != 4 || len(chunk.Places) != 6 || chunk.Places[5].Account != placement.Overflow {
		t.Errorf("recoded, Telegram taking the last parity piece: %+v", chunk)
	}
	if f.read(t, id) != text {
		t.Error("reads back different")
	}
	if chunk := f.chunk(t, old); chunk.Placed() {
		t.Errorf("the whole Chunk from before accounts moved: %+v", chunk)
	}
	if n := objectCount(t, f.drive.Content.Store); n != 2 {
		t.Errorf("Telegram holds %d objects, want the old Chunk and the new parity piece", n)
	}
}

type unlistable struct{ *storagetest.Store }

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
	stores["b"] = unlistable{stores["b"].(*storagetest.Store)}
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
	stores["g"] = &storagetest.Store{}
	p.rooms = append(p.rooms, placement.Account{ID: "g", Room: 5 << 30})
	text := randomText(3 << 20)
	id := f.newFile(t, "", "big.bin", text)
	f.storeAll(t)
	on := f.chunk(t, id).Places[0].Account // any account holding a piece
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
