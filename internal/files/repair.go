package files

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
)

// Repair is one run of the repair pass (#362), reconciled from the Index
// and a listing of every account, as the Mirror is (ADR-0011). It
// rebuilds pieces and copies lost with an account onto other accounts,
// spreads coded Chunks that had to put more than one piece on an account
// once others have room, and codes Chunks kept as fallback copies for want
// of room by the scheme of where they are now. Where One copy is wanted,
// pieces and copies that must move but can't all be placed become one copy
// (#607). Each
// Chunk moved is a Replace Change, after which the objects it no longer
// uses are deleted. It returns how many Versions are still less protected
// than their scheme. A draining account's pieces and copies are moved to
// other accounts too (#363).
func (files *Files) Repair(ctx context.Context) (Report, error) {
	return files.pass(ctx, true)
}

// RepairUnlisted is a repair pass that lists no account, so every piece
// counts as there: for the passes that only go on moving old Chunks and
// draining accounts, which need no listing (#538).
func (files *Files) RepairUnlisted(ctx context.Context) (Report, error) {
	return files.pass(ctx, false)
}

func (files *Files) pass(ctx context.Context, list bool) (Report, error) {
	if !files.Placing() {
		return Report{}, nil
	}
	seen, err := files.listed(ctx, list)
	if err != nil {
		return Report{}, err
	}
	if files.Counted != nil {
		files.Counted(files.count(seen))
	}
	movedOld := 0
	var batch []putAnew
	flush := func(ctx context.Context) {
		if len(batch) == 0 {
			return
		}
		movedOld += files.recordReplaced(ctx, batch)
		batch = nil
		if files.Counted != nil {
			files.Counted(files.count(seen))
		}
	}
	defer func() { flush(context.WithoutCancel(ctx)) }()
	chunks, targets, archive := files.chunksAndSchemes()
	versions := files.storedVersions()
	var moving int64
	archived := 0
	var tried tries
	for i, chunk := range chunks {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		toArchive := archive[chunk.ID] != "" && !files.archived(chunk)
		batched := old(chunk) || toArchive
		if batched && moving >= moveBatch {
			continue
		}
		kind, _, _ := files.movement(chunk, toArchive, archive[chunk.ID])
		done, err := files.moveChunk(ctx, chunk, kind, targets[chunk.ID], archive[chunk.ID], seen)
		if batched && (done != nil || err != nil) {
			moving += chunk.Size
		}
		tried.note(kind, done != nil, func() string { return files.whyUnmoved(chunk, targets[chunk.ID], toArchive) }, err)
		if done != nil && toArchive {
			archived++
		}
		if done != nil {
			if batch = append(batch, *done); len(batch) >= replaceBatch {
				flush(ctx)
			}
			chunks[i] = *done.change.Chunk
			if files.Left != nil {
				files.Left(files.countLeft(chunks, archive, versions))
			}
		}
	}
	flush(ctx)

	report := files.count(seen)
	report.Moved, report.Archived, report.Stuck = movedOld, archived, tried.stuck()
	return report, nil
}

func (files *Files) moveChunk(ctx context.Context, chunk content.Chunk, kind Movement, target content.Scheme, archive Movement, seen seen) (*putAnew, error) {
	scheme, targets, from, ok := files.placeAnew(chunk, target, archive != "", seen)
	if !ok {
		return nil, nil
	}
	free, err := files.Memory.hold(ctx, content.MoveMemory(chunk, scheme))
	if err != nil {
		return nil, err
	}
	defer free()
	if kind != "" && files.Moving != nil {
		defer files.Moving(kind)()
	}
	began := time.Now()
	done, err := files.repairChunk(ctx, chunk, scheme, targets, from, seen)
	if err != nil {
		log.Printf("Repair: Chunk %s: %v", chunk.ID, err)
	}
	if done != nil && kind != "" && files.Moved != nil {
		files.Moved(kind, done.bytes, time.Since(began))
	}
	return done, err
}

func (files *Files) listed(ctx context.Context, list bool) (seen, error) {
	var listed []content.Listed
	if list {
		var err error
		if listed, err = files.drive.Content.ListAll(ctx); err != nil {
			return seen{}, err
		}
	}
	found := seen{stored: map[content.Place]bool{}, answered: map[string]bool{}, delisted: func(account string) bool {
		return account != placement.Overflow && !files.Placement.Listed(account)
	}, draining: files.draining}
	for _, each := range listed {
		if each.Err != nil {
			log.Printf("Repair: %v; its pieces count as there until it can be listed", each.Err)
			continue
		}
		found.answered[each.Account] = true
		for _, object := range each.Objects {
			found.stored[content.Place{Account: each.Account, Ref: object.Ref}] = true
		}
	}
	return found, nil
}

func (files *Files) count(seen seen) Report {
	report := Report{Held: map[string]int64{}}
	for _, entry := range files.drive.Index.Entries() {
		target, cold := files.schemeIn(entry.Parent), files.Cold(entry)
		for _, version := range entry.Versions {
			chosen := files.ArchivedByChoice(entry, version)
			archive := chosen || cold
			switch {
			case archive && slices.ContainsFunc(version.Chunks, func(chunk content.Chunk) bool { return chunk.Stored() && !files.archived(chunk) }):
				report.Archiving++
				if !chosen {
					report.Cooling++
				}
			case !archive && slices.ContainsFunc(version.Chunks, func(chunk content.Chunk) bool { return seen.lessProtected(chunk, target) }):
				report.LessProtected++
			}
			if slices.ContainsFunc(version.Chunks, content.Chunk.Stored) {
				report.Versions++
				if slices.ContainsFunc(version.Chunks, old) {
					report.Old++
				}
			}
		}
	}
	report.OnArchive, report.OnCold = files.archivedHeld(files.drive.Index.Entries())
	chunks, _, archive := files.chunksAndSchemes()
	report.Left = files.countLeft(chunks, archive, files.storedVersions())
	for _, chunk := range chunks {
		if chunk.Stored() {
			report.Bytes += chunk.Size
		}
		if old(chunk) {
			report.Held[placement.Overflow] += chunk.Size
		}
		if !chunk.Placed() {
			continue
		}
		size := chunk.Size
		if chunk.Scheme.Data > 0 {
			size = chunk.PieceSize()
		}
		for _, place := range chunk.Places {
			report.Held[place.Account] += size
		}
	}
	return report
}

var moveBatch int64 = 1 << 30

func old(chunk content.Chunk) bool { return !chunk.Placed() && chunk.Ref != "" }

// Report is what a repair pass leaves.
type Report struct {
	// LessProtected is how many Versions are still less protected than
	// their scheme.
	LessProtected int
	// Versions is how many Versions are Stored; Old how many of them still
	// have a Chunk from before Storage Accounts (#445).
	Versions, Old int
	// Moved is how many old Chunks this pass moved onto the accounts.
	Moved int
	// Archiving is how many archived Versions are not yet wholly on the
	// archive account; Archived how many Chunks this pass moved there, a
	// batch at a time (#547). Archived Versions never count as less
	// protected.
	Archiving, Archived int
	// Cooling is how many of the Archiving Versions are there because
	// their file is cold (#548).
	Cooling int
	// OnArchive is what the archive account holds of archived files;
	// OnCold what it holds of cold files (#548).
	OnArchive, OnCold Archived
	// Held is how many bytes of pieces and copies each account holds,
	// Telegram's old whole Chunks too.
	Held map[string]int64
	// Bytes is how many bytes the Stored Chunks are, before coding: what
	// the files take.
	Bytes int64
	// Left is what each Movement still has to move (#574).
	Left map[Movement]Left
	// Stuck is why each Movement this pass tried moved nothing: the last
	// failure, that the accounts it moves to have no room (#603), or that
	// they are too few (#607).
	Stuck map[Movement]string
}

type seen struct {
	stored   map[content.Place]bool
	answered map[string]bool
	delisted func(account string) bool
	draining func(account string) bool
}

func (seen seen) lost(place content.Place) bool {
	return seen.delisted(place.Account) || seen.answered[place.Account] && !seen.stored[content.Place{Account: place.Account, Ref: place.Ref}]
}

func fallback(chunk content.Chunk, target content.Scheme) bool {
	if !chunk.Placed() || chunk.Scheme.Copies == 0 {
		return false
	}
	if target == placement.OneCopy {
		return false
	}
	return chunk.Scheme.Copies == 1 || chunk.Size >= placement.SmallFile
}

func (seen seen) lessProtected(chunk content.Chunk, target content.Scheme) bool {
	if !chunk.Placed() {
		return false
	}
	held := map[string]int{}
	for _, place := range chunk.Places {
		if seen.lost(place) || seen.draining(place.Account) {
			return true
		}
		held[place.Account]++
	}
	unspread := chunk.Scheme.Data > 0 && slices.ContainsFunc(chunk.Places, func(place content.Place) bool {
		return held[place.Account] > 1
	})
	return unspread || fallback(chunk, target)
}

func (files *Files) chunksAndSchemes() ([]content.Chunk, map[string]content.Scheme, map[string]Movement) {
	entries := files.drive.Index.Entries()
	slices.SortFunc(entries, func(a, b index.Entry) int { return cmp.Compare(a.ID, b.ID) })
	var chunks []content.Chunk
	targets, archive := map[string]content.Scheme{}, map[string]Movement{}
	for _, entry := range entries {
		target, cold := files.schemeIn(entry.Parent), files.Cold(entry)
		for _, version := range entry.Versions {
			archived := Movement("")
			switch {
			case files.ArchivedByChoice(entry, version):
				archived = ToArchive
			case cold:
				archived = ToCold
			}
			for _, chunk := range version.Chunks {
				before, known := targets[chunk.ID]
				if !known {
					chunks = append(chunks, chunk)
				}
				if !known || before == placement.OneCopy {
					targets[chunk.ID] = target
				}
				archive[chunk.ID] = bothArchived(archived, archive[chunk.ID], known)
			}
		}
	}
	return chunks, targets, archive
}

func bothArchived(this, before Movement, known bool) Movement {
	switch {
	case !known:
		return this
	case this == "" || before == "":
		return ""
	case this == ToArchive || before == ToArchive:
		return ToArchive
	}
	return ToCold
}

func (files *Files) repairChunk(ctx context.Context, chunk content.Chunk, scheme content.Scheme, targets []string, from []int, seen seen) (*putAnew, error) {
	sealed, bad, err := files.drive.Content.ReadWhole(ctx, chunk)
	if err != nil {
		return nil, err
	}
	for i := range from {
		if from[i] >= 0 && errors.Is(bad[from[i]], content.ErrHashMismatch) {
			from[i] = -1
		}
	}
	replaced, err := content.RePlace(ctx, files.drive.Content, chunk, sealed, scheme, targets, from)
	if err != nil {
		return nil, err
	}
	referenced := map[content.Place]bool{}
	for _, place := range chunk.Locations() {
		referenced[place] = true
	}
	size := replaced.Size
	if scheme.Data > 0 {
		size = replaced.PieceSize()
	}
	var put []content.Place
	var written int64
	for i, place := range replaced.Locations() {
		if from[i] < 0 {
			written += size
			files.Placement.Use(place.Account, size)
			seen.stored[place] = true
			if !referenced[place] {
				put = append(put, place)
			}
		}
	}
	if old(chunk) {
		if err := files.drive.Content.Check(ctx, replaced); err != nil {
			_ = files.drive.Content.DeleteAt(context.WithoutCancel(ctx), put...)
			return nil, err
		}
	}
	return &putAnew{change: journal.Change{Kind: journal.Replace, Chunk: &replaced}, put: put, old: old(chunk), bytes: written}, nil
}

const replaceBatch = 50

type putAnew struct {
	change journal.Change
	put    []content.Place
	old    bool
	bytes  int64
}

func (files *Files) recordReplaced(ctx context.Context, batch []putAnew) int {
	if len(batch) == 0 {
		return 0
	}
	changes := make([]journal.Change, len(batch))
	for i, each := range batch {
		changes[i] = each.change
	}
	recorded := func(each putAnew) int {
		if each.old {
			return 1
		}
		return 0
	}
	oldOnes := 0
	if files.drive.Record(ctx, changes...) == nil {
		for _, each := range batch {
			oldOnes += recorded(each)
		}
		return oldOnes
	}
	for _, each := range batch {
		if err := files.drive.Record(ctx, each.change); err != nil {
			log.Printf("Repair: Chunk %s: %v", each.change.Chunk.ID, err)
			_ = files.drive.Content.DeleteAt(context.WithoutCancel(ctx), each.put...)
			continue
		}
		oldOnes += recorded(each)
	}
	return oldOnes
}

func (files *Files) layout(chunk content.Chunk, target content.Scheme, seen seen) (scheme content.Scheme, targets []string, from []int, ok bool) {
	if !chunk.Placed() && !old(chunk) {
		return
	}
	rooms := files.Rooms()
	isFallback := fallback(chunk, target)

	if old(chunk) {
		return chosenAnew(chunk, rooms, target)
	}
	if isFallback && target.Data > 0 && (chunk.Size >= placement.SmallFile || chunk.Scheme.Copies == 1) {
		if scheme, targets, from, ok = chosenAnew(chunk, rooms, target); ok {
			return
		}
	}

	size, most := chunk.Size, 1
	if chunk.Scheme.Data > 0 {
		size, most = chunk.PieceSize(), chunk.Scheme.Parity
	}
	held := map[string]int{}
	for _, place := range chunk.Places {
		if !seen.lost(place) {
			held[place.Account]++
		}
	}
	pick := func(limits ...int) (string, bool) {
		for _, limit := range limits {
			for i := range rooms {
				if rooms[i].Room >= size && held[rooms[i].ID] < limit && !seen.delisted(rooms[i].ID) && !seen.draining(rooms[i].ID) {
					rooms[i].Room -= size
					return rooms[i].ID, true
				}
			}
		}
		return "", false
	}
	targets, from = make([]string, len(chunk.Places)), make([]int, len(chunk.Places))
	move := func(i int, to string) {
		if !seen.lost(chunk.Places[i]) {
			held[chunk.Places[i].Account]--
		}
		held[to]++
		targets[i], from[i], ok = to, -1, true
	}
	for i, place := range chunk.Places {
		targets[i], from[i] = place.Account, i
	}
	for i, place := range chunk.Places {
		if seen.lost(place) || seen.draining(place.Account) {
			if to, found := pick(1, most); found {
				move(i, to)
			}
		}
	}
	if chunk.Scheme.Data > 0 {
		for i, place := range chunk.Places {
			if from[i] >= 0 && held[place.Account] > 1 {
				if to, found := pick(1); found {
					move(i, to)
				}
			}
		}
	}
	if to, kept, merged := files.mergeForced(chunk, target, targets, from, seen); merged {
		return placement.OneCopy, to, kept, true
	}
	return *chunk.Scheme, targets, from, ok
}

func chosenAnew(chunk content.Chunk, rooms []placement.Account, target content.Scheme) (scheme content.Scheme, targets []string, from []int, ok bool) {
	plan, err := placement.Choose([]int64{chunk.Size}, rooms, target)
	if err != nil || !achieves(plan, target, chunk.Size) {
		return
	}
	return *plan.Scheme, plan.Accounts, slices.Repeat([]int{-1}, len(plan.Accounts)), true
}

func achieves(plan placement.Plan, target content.Scheme, size int64) bool {
	if plan.Scheme == nil || slices.Equal(plan.Accounts, []string{placement.Overflow}) {
		return false
	}
	if target != placement.OneCopy && size < placement.SmallFile {
		return plan.Scheme.Copies == placement.SmallCopies
	}
	return *plan.Scheme == target
}
