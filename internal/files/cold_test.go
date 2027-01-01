package files

import (
	"errors"
	"testing"
	"time"

	"obsignet/internal/index"
	"obsignet/internal/journal"
)

func (f *testFiles) monthsLater(months int) {
	f.now = func() time.Time { return time.Now().AddDate(0, months, 0) }
}

func (f *testFiles) saveOpen(t *testing.T, id journal.EntryID) {
	t.Helper()
	f.Opened(id)
	if err := f.RecordOpened(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (f *testFiles) isCold(t *testing.T, id journal.EntryID) bool {
	t.Helper()
	entry, _ := f.drive.Index.Entry(id)
	return f.Cold(entry)
}

// Files unopened for the cold tier's period move to the archive account,
// counted apart from archived ones, and opening one brings it back
// (#548).
func TestUnopenedFilesGoColdAndComeBackWhenOpened(t *testing.T) {
	f := newFiles(t)
	withArchive(t, f)
	ctx := t.Context()
	docs := f.folder(t, "", "docs")
	file, seed := f.newFile(t, docs, "a.bin", randomText(3<<20)), f.newFile(t, docs, "seed.bin", randomText(1<<10))
	f.storeAll(t)
	if err := f.SetColdTier(ctx, 3, false); err != nil {
		t.Fatal(err)
	}
	f.monthsLater(4)
	if f.isCold(t, file) {
		t.Fatal("cold before any open was saved")
	}
	f.saveOpen(t, seed)
	f.monthsLater(2)
	if f.isCold(t, file) {
		t.Fatal("cold though its clock starts at the first open saved")
	}
	f.monthsLater(4)
	defer func(was int64) { moveBatch = was }(moveBatch)
	moveBatch = 1
	report, err := f.Repair(ctx)
	if err != nil || report.Cooling != 1 || report.Archiving != 1 || report.Archived != 1 || report.LessProtected != 0 {
		t.Fatalf("first pass: %+v, %v", report, err)
	}
	if left := report.Left[ToCold]; left.Versions != 1 || left.Bytes == 0 || report.Left[ToArchive].Versions != 0 {
		t.Errorf("left to move: %+v", report.Left)
	}
	report, err = f.RepairUnlisted(ctx)
	if err != nil || report.Cooling != 0 || report.Archived != 1 {
		t.Fatalf("repair: %+v, %v", report, err)
	}
	if !f.onArchive(t, file) {
		t.Fatalf("the cold file isn't on the archive: %+v", f.chunk(t, file))
	}
	if report, err = f.Repair(ctx); err != nil || report.OnCold.Files != 2 || report.OnArchive.Files != 0 || report.Cooling != 0 {
		t.Errorf("held: %+v, %v", report, err)
	}
	f.Opened(file)
	if f.isCold(t, file) {
		t.Fatal("still cold once opened")
	}
	if _, err := f.Repair(ctx); err != nil || f.onArchive(t, file) {
		t.Errorf("opened file not moved back: %+v, %v", f.chunk(t, file), err)
	}
	if f.read(t, file) == "" {
		t.Error("the file doesn't read back")
	}
}

// Never cold folders, a longer period and turning the cold tier off keep
// files or bring them back; leaving them cold keeps them until opened
// (#548).
func TestWhatKeepsFilesFromGoingCold(t *testing.T) {
	f := newFiles(t)
	withArchive(t, f)
	ctx := t.Context()
	kept, plain := f.folder(t, "", "kept"), f.folder(t, "", "plain")
	inKept, inPlain, other := f.newFile(t, kept, "a.bin", randomText(1<<10)), f.newFile(t, plain, "b.bin", randomText(1<<10)), f.newFile(t, plain, "c.bin", randomText(1<<10))
	f.storeAll(t)
	f.saveOpen(t, inKept)
	if err := f.SetColdTier(ctx, 3, false); err != nil {
		t.Fatal(err)
	}
	if err := f.SetNeverCold(ctx, kept, true); err != nil {
		t.Fatal(err)
	}
	f.monthsLater(4)
	if f.isCold(t, inKept) || !f.isCold(t, inPlain) {
		t.Fatalf("cold: in a Never cold folder %v, elsewhere %v", f.isCold(t, inKept), f.isCold(t, inPlain))
	}
	if err := f.SetColdTier(ctx, 6, false); err != nil || f.isCold(t, inPlain) {
		t.Fatalf("after lengthening the period: cold %v, %v", f.isCold(t, inPlain), err)
	}
	for _, months := range []int{3, 0} {
		if err := f.SetColdTier(ctx, months, true); err != nil {
			t.Fatal(err)
		}
	}
	if !f.isCold(t, inPlain) || !f.isCold(t, other) || f.isCold(t, inKept) {
		t.Fatalf("left cold: %v, %v, kept %v", f.isCold(t, inPlain), f.isCold(t, other), f.isCold(t, inKept))
	}
	f.saveOpen(t, inPlain)
	if f.isCold(t, inPlain) {
		t.Error("a file left cold stays cold once opened")
	}
	for _, months := range []int{3, 0} {
		if err := f.SetColdTier(ctx, months, false); err != nil {
			t.Fatal(err)
		}
	}
	if entry, _ := f.drive.Index.Entry(other); f.isCold(t, other) || !entry.LeftCold.IsZero() {
		t.Errorf("moving back left it cold since %v", entry.LeftCold)
	}
	if err := f.SetColdTier(ctx, 5, false); !errors.Is(err, ErrNoSuchPeriod) {
		t.Errorf("5 months = %v", err)
	}
	if err := f.SetNeverCold(ctx, inPlain, true); !errors.Is(err, index.ErrDoesNotFit) {
		t.Errorf("Never cold on a file = %v", err)
	}
}
