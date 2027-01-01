package files

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"obsignet/internal/index"
	"obsignet/internal/journal"
)

// ColdPeriods are the months the cold tier can be set to; 0 turns it off
// (#548).
var ColdPeriods = []int{0, 3, 6, 12}

// ErrNoSuchPeriod means the cold tier can't be set to that many months.
var ErrNoSuchPeriod = fmt.Errorf("files: the cold tier takes one of %v months", ColdPeriods)

// ColdMonths is the drive's cold tier period, 0 while it is off (#548).
func (files *Files) ColdMonths() int { return files.drive.Index.ColdTier().Months }

// Cold says whether a file is cold (#548), so all its Versions go to the
// archive account: the drive has one, no Never cold folder holds the
// file, it hasn't been opened since it was last saved, and either it has
// been unopened for the cold tier's period or it was left cold and
// hasn't been opened or given a new Version since. A file's clock starts
// at the latest of its last open, its newest Version, and the first open
// saved.
func (files *Files) Cold(entry index.Entry) bool {
	_, chosen := files.Archive()
	if !chosen || entry.Folder || len(entry.Versions) == 0 || files.drive.Index.NeverCold(entry.ID) || files.openedNow(entry.ID) {
		return false
	}
	newest := entry.Versions[len(entry.Versions)-1].Added
	if left := entry.LeftCold; !left.IsZero() && !entry.Opened.After(left) && !newest.After(left) {
		return true
	}
	tier := files.drive.Index.ColdTier()
	if tier.Months == 0 || tier.Since.IsZero() {
		return false
	}
	clock := slices.MaxFunc([]time.Time{entry.Opened, newest, tier.Since}, time.Time.Compare)
	return clock.AddDate(0, tier.Months, 0).Before(files.now())
}

// NeverCold says whether folder id's files, in it and below, are kept
// from going cold (#548).
func (files *Files) NeverCold(id journal.EntryID) bool { return files.drive.Index.NeverCold(id) }

// SetNeverCold keeps the files in folder id and below from going cold, or
// not (#548): it follows its folder when that already gives what is
// asked, and says so itself otherwise. Its cold files move back.
func (files *Files) SetNeverCold(ctx context.Context, id journal.EntryID, on bool) error {
	return files.stored(id, func() error {
		entry, _ := files.drive.Index.Entry(id)
		if !entry.Folder {
			return fmt.Errorf("%w: only a folder is Never cold", index.ErrDoesNotFit)
		}
		own := ""
		switch inherited := files.drive.Index.NeverCold(entry.Parent); {
		case on && !inherited:
			own = journal.ColdNever
		case !on && inherited:
			own = journal.ColdAllowed
		}
		if own == entry.Cold {
			return nil
		}
		return files.drive.Record(ctx, journal.Change{Kind: journal.Cold, Entry: id, Cold: own})
	})
}

// SetColdTier sets the drive's cold tier period, 0 to turn it off (#548).
// Turning it off with leave keeps the cold files where they are until
// each is opened or gets a new Version; without leave the repair pass
// moves every cold file back, those left cold before too.
func (files *Files) SetColdTier(ctx context.Context, months int, leave bool) error {
	if !slices.Contains(ColdPeriods, months) {
		return ErrNoSuchPeriod
	}
	if months == files.ColdMonths() {
		return nil
	}
	var changes []journal.Change
	if months == 0 {
		for _, entry := range files.drive.Index.Entries() {
			switch {
			case leave && files.Cold(entry):
				changes = append(changes, journal.Change{Kind: journal.Cold, Entry: entry.ID, Cold: journal.ColdLeft})
			case !leave && !entry.LeftCold.IsZero():
				changes = append(changes, journal.Change{Kind: journal.Cold, Entry: entry.ID})
			}
		}
		slices.SortFunc(changes, func(a, b journal.Change) int { return cmp.Compare(a.Entry, b.Entry) })
	}
	return files.drive.Record(ctx, append(changes, journal.Change{Kind: journal.ColdTier, Months: months})...)
}
