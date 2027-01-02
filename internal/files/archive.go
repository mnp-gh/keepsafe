package files

import (
	"context"
	"fmt"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
	"obsignet/internal/staging"
)

// Archived says whether Entry id's files go to the archive account
// (#547): the drive has one, and it, or the nearest folder above it that
// chose, is archived.
func (files *Files) Archived(id journal.EntryID) bool {
	_, chosen := files.Archive()
	return chosen && files.drive.Index.Archived(id)
}

// ArchivedVersion says whether a Version of a file goes to the archive
// account: it is archived by choice, or the file is cold (#548).
func (files *Files) ArchivedVersion(entry index.Entry, version index.Version) bool {
	return files.ArchivedByChoice(entry, version) || files.Cold(entry)
}

// ArchivedByChoice says whether a Version of a file is archived (#547):
// the file is, or it was left archived with that Version when Archive
// was turned off around it.
func (files *Files) ArchivedByChoice(entry index.Entry, version index.Version) bool {
	_, chosen := files.Archive()
	return files.Archived(entry.ID) || chosen && !entry.ArchivedUntil.IsZero() && !version.Added.After(entry.ArchivedUntil)
}

// SetArchived makes the files in folder id and below archived, or not
// (#547): it follows its folder when that already gives what is asked,
// and says so itself otherwise. Turning it off with leave keeps the
// Versions archived now where they are, so new files and new Versions go
// to the other accounts; without leave the repair pass moves them back
// onto the other accounts.
func (files *Files) SetArchived(ctx context.Context, id journal.EntryID, on, leave bool) error {
	return files.stored(id, func() error {
		entry, _ := files.drive.Index.Entry(id)
		if !entry.Folder {
			return fmt.Errorf("%w: only a folder is archived", index.ErrDoesNotFit)
		}
		own := ""
		switch inherited := files.drive.Index.Archived(entry.Parent); {
		case on && !inherited:
			own = journal.ArchiveOn
		case !on && inherited:
			own = journal.ArchiveOff
		}
		if own == entry.Archiving {
			return nil
		}
		var changes []journal.Change
		if !on && leave {
			for _, file := range files.drive.Index.ArchivedBy(id) {
				changes = append(changes, journal.Change{Kind: journal.Archiving, Entry: file, Archiving: journal.ArchiveOn})
			}
		}
		return files.drive.Record(ctx, append(changes, journal.Change{Kind: journal.Archiving, Entry: id, Archiving: own})...)
	})
}

func (files *Files) archivedFor(version staging.Version) bool {
	if version.New {
		return files.Archived(version.Parent)
	}
	return files.Archived(version.Entry)
}

func (files *Files) onArchive(sizes []int64) (placement.Plan, error) {
	room, ok := files.Placement.ArchiveRoom()
	if !ok {
		return placement.Plan{}, placement.ErrNoRoom
	}
	return placement.OneCopyOn(sizes, []placement.Account{room}, nil, false, nil)
}

func (files *Files) archived(chunk content.Chunk) bool {
	archive, chosen := files.Archive()
	return chosen && chunk.Placed() && len(chunk.Places) == 1 && chunk.Places[0].Account == archive
}

func (files *Files) archiveLayout(chunk content.Chunk) (scheme content.Scheme, targets []string, from []int, ok bool) {
	room, can := files.Placement.ArchiveRoom()
	if !can || room.Room < chunk.Size || !chunk.Placed() && !old(chunk) {
		return
	}
	return placement.OneCopy, []string{room.ID}, []int{-1}, true
}

func (files *Files) placeAnew(chunk content.Chunk, folder journal.EntryID, target content.Scheme, archive, left bool, seen seen) (scheme content.Scheme, targets []string, from []int, ok bool) {
	if archive && files.archived(chunk) {
		return
	}
	if archive {
		if scheme, targets, from, ok = files.archiveLayout(chunk); ok {
			return
		}
	}
	return files.layout(chunk, folder, target, left, seen)
}

func (files *Files) archivedHeld(entries []index.Entry) (chosen, cold Archived) {
	counted := map[string]bool{}
	for _, entry := range entries {
		isCold := files.Cold(entry)
		on, onCold := false, false
		for _, version := range entry.Versions {
			byChoice := files.ArchivedByChoice(entry, version)
			if !byChoice && !isCold {
				continue
			}
			held := &chosen
			if !byChoice {
				held = &cold
			}
			for _, chunk := range version.Chunks {
				if !files.archived(chunk) {
					continue
				}
				on, onCold = on || byChoice, onCold || !byChoice
				if !counted[chunk.ID] {
					counted[chunk.ID], held.Bytes = true, held.Bytes+chunk.Size
				}
			}
		}
		if on {
			chosen.Files++
		} else if onCold {
			cold.Files++
		}
	}
	return chosen, cold
}

// Archived is what the archive account holds of archived files (#547):
// how many have a Version there, and the bytes of their Chunks there.
type Archived struct {
	Files int
	Bytes int64
}
