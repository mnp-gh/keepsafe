package files

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"

	"keepsafe/internal/content"
	"keepsafe/internal/index"
	"keepsafe/internal/journal"
	"keepsafe/internal/placement"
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
	if files.Placement == nil {
		return Report{}, nil
	}
	listed, err := files.drive.Content.ListAll(ctx)
	if err != nil {
		return Report{}, err
	}
	seen := seen{stored: map[content.Place]bool{}, answered: map[string]bool{}, delisted: func(account string) bool {
		return account != placement.Overflow && !files.Placement.Listed(account)
	}, draining: files.Placement.Draining}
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

	chunks, targets := files.chunksAndSchemes()
	for _, chunk := range chunks {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		if err := files.repairChunk(ctx, chunk, targets[chunk.ID], seen); err != nil {
			log.Printf("Repair: Chunk %s: %v", chunk.ID, err)
		}
	}

	report := Report{Held: map[string]int64{}}
	for _, entry := range files.drive.Index.Entries() {
		target := files.schemeIn(entry.Parent)
		for _, version := range entry.Versions {
			if slices.ContainsFunc(version.Chunks, func(chunk content.Chunk) bool { return seen.lessProtected(chunk, target) }) {
				report.LessProtected++
			}
		}
	}
	chunks, _ = files.chunksAndSchemes()
	for _, chunk := range chunks {
		if !chunk.Placed() {
			continue
		}
		size := chunk.Size
		if chunk.Scheme.Data > 0 {
			size = chunk.PieceSize()
		}
		for _, place := range chunk.Places {
			if place.Account != placement.Overflow {
				report.Held[place.Account] += size
			}
		}
	}
	return report, nil
}

// Report is what a repair pass leaves.
type Report struct {
	// LessProtected is how many Versions are still less protected than
	// their scheme.
	LessProtected int
	// Held is how many bytes of pieces and copies each account holds.
	Held map[string]int64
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
// it was stored: copies of a large Chunk, a copy on Telegram, or, where
// One copy is wanted, its one copy on Telegram.
func fallback(chunk content.Chunk, target content.Scheme) bool {
	if !chunk.Placed() || chunk.Scheme.Copies == 0 {
		return false
	}
	onOverflow := slices.ContainsFunc(chunk.Places, func(place content.Place) bool { return place.Account == placement.Overflow })
	if target == placement.OneCopy {
		return onOverflow && chunk.Scheme.Copies == 1
	}
	return onOverflow || chunk.Scheme.Copies >= 2 && chunk.Size >= placement.SmallFile
}

// lessProtected says whether chunk is kept less well than target asks:
// something of it lost, more than one piece on an account or one on
// Telegram, or a fallback.
// A whole Chunk from before accounts stays as it is, and isn't counted.
func (seen seen) lessProtected(chunk content.Chunk, target content.Scheme) bool {
	if !chunk.Placed() {
		return false
	}
	held := map[string]int{}
	for _, place := range chunk.Places {
		if seen.lost(place) {
			return true
		}
		held[place.Account]++
	}
	unspread := chunk.Scheme.Data > 0 && slices.ContainsFunc(chunk.Places, func(place content.Place) bool {
		return held[place.Account] > 1 || place.Account == placement.Overflow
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
// moves, and records the Replace.
func (files *Files) repairChunk(ctx context.Context, chunk content.Chunk, target content.Scheme, seen seen) error {
	scheme, targets, from, ok := files.layout(chunk, target, seen)
	if !ok {
		return nil
	}
	sealed, bad, err := files.drive.Content.ReadWhole(ctx, chunk)
	if err != nil {
		return err
	}
	for i := range from {
		if from[i] >= 0 && errors.Is(bad[from[i]], content.ErrHashMismatch) {
			from[i] = -1 // bad where it is: put there again
		}
	}
	replaced, err := content.RePlace(ctx, files.drive.Content, chunk, sealed, scheme, targets, from)
	if err != nil {
		return err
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
			if place.Account != placement.Overflow {
				files.Placement.Use(place.Account, size)
			}
			seen.stored[place] = true
			if !referenced[place] {
				put = append(put, place)
			}
		}
	}
	if err := files.drive.Record(ctx, journal.Change{Kind: journal.Replace, Chunk: &replaced}); err != nil {
		_ = files.drive.Content.DeleteAt(context.WithoutCancel(ctx), put...) // what's left, Cleanup deletes once a day old
		return err
	}
	return nil
}

// layout is how chunk should be kept now, as RePlace takes it, and whether
// that differs from how it is.
func (files *Files) layout(chunk content.Chunk, target content.Scheme, seen seen) (scheme content.Scheme, targets []string, from []int, ok bool) {
	if !chunk.Placed() {
		return
	}
	rooms := slices.Clone(files.Placement.Rooms())
	slices.SortStableFunc(rooms, func(a, b placement.Account) int { return cmp.Compare(b.Room, a.Room) })
	isFallback := fallback(chunk, target)

	if isFallback && target.Data > 0 && (chunk.Size >= placement.SmallFile || chunk.Scheme.Copies == 1) {
		if plan, err := placement.Choose([]int64{chunk.Size}, rooms, false, target); err == nil && achieves(plan, target, chunk.Size) {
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
			if from[i] >= 0 && (place.Account == placement.Overflow || held[place.Account] > 1) {
				if to := pick(1); to != "" {
					move(i, to)
				}
			}
		}
	}
	return *chunk.Scheme, targets, from, ok
}

// achieves says whether plan keeps a Chunk of size as target asks, wholly
// on accounts: target's coding, or for a small file its copies.
func achieves(plan placement.Plan, target content.Scheme, size int64) bool {
	if plan.Scheme == nil || slices.Contains(plan.Accounts, placement.Overflow) {
		return false
	}
	if size < placement.SmallFile {
		return plan.Scheme.Copies == placement.SmallCopies
	}
	return *plan.Scheme == target
}
