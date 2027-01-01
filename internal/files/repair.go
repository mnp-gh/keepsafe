package files

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
)

// Repair is one run of the repair pass (#362), reconciled from the Index
// and a listing of every account, as the Mirror is (ADR-0011). It
// rebuilds pieces and copies lost with an account onto other accounts,
// spreads coded Chunks that had to put more than one piece on an account,
// or one on Telegram, once others have room, and codes Chunks kept as fallback copies or on
// Telegram for want of room by the scheme of where they are now. Each
// Chunk moved is a Replace Change, after which the objects it no longer
// uses are deleted. It returns how many Versions are still less protected
// than their scheme. A draining account's pieces and copies are moved to
// other accounts too (#363).
func (files *Files) Repair(ctx context.Context) (Report, error) {
	if !files.Placing() {
		return Report{}, nil
	}
	listed, err := files.drive.Content.ListAll(ctx)
	if err != nil {
		return Report{}, err
	}
	seen := seen{stored: map[content.Place]bool{}, answered: map[string]bool{}, delisted: func(account string) bool {
		return account != placement.Overflow && !files.Placement.Listed(account)
	}, draining: files.draining}
	for _, each := range listed {
		if each.Err != nil {
			log.Printf("Repair: %v; its pieces count as there until it can be listed", each.Err)
			continue
		}
		seen.answered[each.Account] = true
		for _, object := range each.Objects {
			seen.stored[content.Place{Account: each.Account, Ref: object.Ref}] = true
		}
	}

	if files.Counted != nil {
		files.Counted(files.count(seen)) // the figures before this pass moves anything (#461)
	}
	movedOld := 0
	var batch []putAnew
	flush := func(ctx context.Context) {
		movedOld += files.recordReplaced(ctx, batch)
		batch = nil
	}
	defer func() { flush(context.WithoutCancel(ctx)) }() // what was put is recorded, even when the pass stops early
	chunks, targets := files.chunksAndSchemes()
	var moving int64 // bytes of old Chunks moved this pass
	for _, chunk := range chunks {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		if old(chunk) {
			if moving >= moveBatch {
				continue // the next pass, soon after
			}
			moving += chunk.Size
		}
		if files.Yield != nil {
			if err := files.Yield(ctx); err != nil {
				return Report{}, err
			}
		}
		done, err := files.repairChunk(ctx, chunk, targets[chunk.ID], seen)
		if err != nil {
			log.Printf("Repair: Chunk %s: %v", chunk.ID, err)
		}
		if done != nil {
			if batch = append(batch, *done); len(batch) >= replaceBatch {
				flush(ctx)
			}
		}
	}
	flush(ctx)

	report := files.count(seen)
	report.Moved = movedOld
	return report, nil
}

// count is what the Index and one listing say of the space, Moved aside.
func (files *Files) count(seen seen) Report {
	report := Report{Held: map[string]int64{}}
	for _, entry := range files.drive.Index.Entries() {
		target := files.schemeIn(entry.Parent)
		for _, version := range entry.Versions {
			if slices.ContainsFunc(version.Chunks, func(chunk content.Chunk) bool { return seen.lessProtected(chunk, target) }) {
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
	chunks, _ := files.chunksAndSchemes()
	for _, chunk := range chunks {
		if chunk.Stored() {
			report.Bytes += chunk.Size
		}
		if old(chunk) {
			report.Held[placement.Overflow] += chunk.Size // whole on Telegram, still to move (#445)
		}
		if !chunk.Placed() {
			continue
		}
		size := chunk.Size
		if chunk.Scheme.Data > 0 {
			size = chunk.PieceSize()
		}
		for _, place := range chunk.Places {
			report.Held[place.Account] += size // Telegram's under "" (#438)
		}
	}
	return report
}

// moveBatch is about how many bytes of old Chunks one repair pass moves
// onto the accounts (#445); the next pass follows soon after. A variable
// for tests.
var moveBatch int64 = 1 << 30

// old says whether chunk is kept whole on Telegram as before Storage
// Accounts, to be coded onto them (#445).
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
	// Held is how many bytes of pieces and copies each account holds,
	// Telegram's old whole Chunks too.
	Held map[string]int64
	// Bytes is how many bytes the Stored Chunks are, before coding: what
	// the files take.
	Bytes int64
}

// seen is what one listing of the accounts says.
type seen struct {
	stored   map[content.Place]bool
	answered map[string]bool // accounts that could be listed
	delisted func(account string) bool
	draining func(account string) bool
}

// lost says whether the object at place is gone: its account was removed
// from the config, or answers without it. One on an account that can't be
// listed, or isn't started, is waited for.
func (seen seen) lost(place content.Place) bool {
	return seen.delisted(place.Account) || seen.answered[place.Account] && !seen.stored[content.Place{Account: place.Account, Ref: place.Ref}]
}

// fallback says whether chunk is kept as it is only for want of room when
// it was stored: copies of a large Chunk, or its one copy on Telegram.
// Telegram is an account like the others (#438), so a copy there among
// others, as small files keep, is no fallback.
func fallback(chunk content.Chunk, target content.Scheme) bool {
	if !chunk.Placed() || chunk.Scheme.Copies == 0 {
		return false
	}
	onlyOverflow := chunk.Scheme.Copies == 1 && chunk.Places[0].Account == placement.Overflow
	if target == placement.OneCopy {
		return onlyOverflow
	}
	return onlyOverflow || chunk.Scheme.Copies >= 2 && chunk.Size >= placement.SmallFile
}

// lessProtected says whether chunk is kept less well than target asks:
// something of it lost, more than one piece on an account, or a fallback.
// One piece on Telegram is as spread as one anywhere (#438).
// A whole Chunk from before accounts stays as it is, and isn't counted.
func (seen seen) lessProtected(chunk content.Chunk, target content.Scheme) bool {
	if !chunk.Placed() {
		return false
	}
	held := map[string]int{}
	for _, place := range chunk.Places {
		if seen.lost(place) || seen.draining(place.Account) { // a draining account, or one the space didn't choose (#424)
			return true
		}
		held[place.Account]++
	}
	unspread := chunk.Scheme.Data > 0 && slices.ContainsFunc(chunk.Places, func(place content.Place) bool {
		return held[place.Account] > 1
	})
	return unspread || fallback(chunk, target)
}

// chunksAndSchemes is every Chunk of a Version, once, and the scheme of
// where it is: coded if any Entry holding it wants coding.
func (files *Files) chunksAndSchemes() ([]content.Chunk, map[string]content.Scheme) {
	entries := files.drive.Index.Entries()
	slices.SortFunc(entries, func(a, b index.Entry) int { return cmp.Compare(a.ID, b.ID) })
	var chunks []content.Chunk
	targets := map[string]content.Scheme{}
	for _, entry := range entries {
		target := files.schemeIn(entry.Parent)
		for _, version := range entry.Versions {
			for _, chunk := range version.Chunks {
				before, known := targets[chunk.ID]
				if !known {
					chunks = append(chunks, chunk)
				}
				if !known || before == placement.OneCopy {
					targets[chunk.ID] = target
				}
			}
		}
	}
	return chunks, targets
}

// repairChunk moves what of chunk needs it, reads it whole, puts what
// moves, and records the Replace. An old Chunk's new pieces are read back
// first, so its Telegram copy goes only once they're sound (#445). It says
// whether chunk moved.
func (files *Files) repairChunk(ctx context.Context, chunk content.Chunk, target content.Scheme, seen seen) (*putAnew, error) {
	scheme, targets, from, ok := files.layout(chunk, target, seen)
	if !ok {
		return nil, nil
	}
	sealed, bad, err := files.drive.Content.ReadWhole(ctx, chunk)
	if err != nil {
		return nil, err
	}
	for i := range from {
		if from[i] >= 0 && errors.Is(bad[from[i]], content.ErrHashMismatch) {
			from[i] = -1 // bad where it is: put there again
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
	for i, place := range replaced.Locations() {
		if from[i] < 0 {
			files.Placement.Use(place.Account, size) // Telegram's too, against its limit (#451)
			seen.stored[place] = true
			if !referenced[place] {
				put = append(put, place)
			}
		}
	}
	if old(chunk) {
		if err := files.drive.Content.Check(ctx, replaced); err != nil {
			_ = files.drive.Content.DeleteAt(context.WithoutCancel(ctx), put...) // what's left, Cleanup deletes once a day old
			return nil, err
		}
	}
	return &putAnew{change: journal.Change{Kind: journal.Replace, Chunk: &replaced}, put: put, old: old(chunk)}, nil
}

// replaceBatch is how many Chunks a repair pass keeps anew before it
// records them, in one Journal record (#479): one record each piled up
// records for the next Unlock to replay.
const replaceBatch = 50

// putAnew is a Chunk a repair pass has put anew, still to record.
type putAnew struct {
	change journal.Change // its Replace
	put    []content.Place
	old    bool // it was kept whole on Telegram, as before Storage Accounts (#445)
}

// recordReplaced records a batch of Replace Changes in one record, and the
// drive deletes what they no longer use. If the batch can't be recorded
// whole, say as a file went meanwhile, each is recorded alone, and what one
// that fails put is deleted. It returns how many old Chunks it recorded.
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
			_ = files.drive.Content.DeleteAt(context.WithoutCancel(ctx), each.put...) // what's left, Cleanup deletes once a day old
			continue
		}
		oldOnes += recorded(each)
	}
	return oldOnes
}

// layout is how chunk should be kept now, as RePlace takes it, and whether
// that differs from how it is.
func (files *Files) layout(chunk content.Chunk, target content.Scheme, seen seen) (scheme content.Scheme, targets []string, from []int, ok bool) {
	if !chunk.Placed() && !old(chunk) {
		return
	}
	rooms := files.Rooms()
	slices.SortStableFunc(rooms, func(a, b placement.Account) int { return cmp.Compare(b.Room, a.Room) })
	isFallback := fallback(chunk, target)

	if old(chunk) {
		if plan, err := placement.Choose([]int64{chunk.Size}, rooms, files.Placement.BackendPiece(), target); err == nil && achieves(plan, target, chunk.Size) {
			from = make([]int, len(plan.Accounts))
			for i := range from {
				from[i] = -1
			}
			return *plan.Scheme, plan.Accounts, from, true
		}
		return
	}
	if isFallback && target.Data > 0 && (chunk.Size >= placement.SmallFile || chunk.Scheme.Copies == 1) {
		if plan, err := placement.Choose([]int64{chunk.Size}, rooms, files.Placement.BackendPiece(), target); err == nil && achieves(plan, target, chunk.Size) {
			from = make([]int, len(plan.Accounts))
			for i := range from {
				from[i] = -1
			}
			return *plan.Scheme, plan.Accounts, from, true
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
	pick := func(limit int) string {
		for i := range rooms {
			if rooms[i].Room >= size && held[rooms[i].ID] < limit && !seen.delisted(rooms[i].ID) && !seen.draining(rooms[i].ID) {
				rooms[i].Room -= size
				return rooms[i].ID
			}
		}
		return ""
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
		switch {
		case seen.lost(place):
			to := pick(1)
			if to == "" {
				to = pick(most)
			}
			if to != "" {
				move(i, to)
			}
		case isFallback && place.Account == placement.Overflow && chunk.Scheme.Copies > 0:
			if to := pick(1); to != "" {
				move(i, to)
			}
		case seen.draining(place.Account):
			to := pick(1)
			if to == "" {
				to = pick(most)
			}
			if to != "" {
				move(i, to)
			}
		}
	}
	if chunk.Scheme.Data > 0 {
		for i, place := range chunk.Places {
			if from[i] >= 0 && held[place.Account] > 1 {
				if to := pick(1); to != "" {
					move(i, to)
				}
			}
		}
	}
	return *chunk.Scheme, targets, from, ok
}

// achieves says whether plan keeps a Chunk of size as target asks:
// target's coding, or for a small file its copies, Telegram counted as an
// account (#438) but not as the only one.
func achieves(plan placement.Plan, target content.Scheme, size int64) bool {
	if plan.Scheme == nil || slices.Equal(plan.Accounts, []string{placement.Overflow}) {
		return false
	}
	if size < placement.SmallFile {
		return plan.Scheme.Copies == placement.SmallCopies
	}
	return *plan.Scheme == target
}
