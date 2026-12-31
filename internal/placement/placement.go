// Package placement chooses where a new Version's Chunks go among the
// Storage Accounts (ADR-0017, #359): coded 4+2 over the accounts with the
// most free room, or full copies for small files and when too few accounts
// have room. The drive's own Content Store (Telegram) is overflow only.
package placement

import (
	"cmp"
	"errors"
	"slices"

	"keepsafe/internal/content"
)

const (
	// Data and Parity are the default scheme: any 4 of 6 pieces rebuild a
	// Chunk, so any 2 accounts can be lost.
	Data, Parity = 4, 2
	// SmallFile is the size below which a Version gets full copies.
	SmallFile = 1 << 20
	// SmallCopies is how many copies a small file gets.
	SmallCopies = 3
	// maxPerAccount keeps any one lost account within Parity.
	maxPerAccount = Parity
)

// Overflow is the account ID of the drive's own Content Store, Telegram:
// "", as in content.Place.
const Overflow = ""

// Account is a Storage Account that can take pieces now: connected and not
// failing, with Room bytes free (rclone.Pool.Room).
type Account struct {
	ID   string
	Room int64
}

// Plan says how a Version's Chunks are kept: Scheme nil for whole Chunks in
// the drive's own Content Store, as before Storage Accounts; otherwise each
// Chunk's piece or copy i goes to Accounts[i].
type Plan struct {
	Scheme   *content.Scheme `json:"scheme,omitempty"`
	Accounts []string        `json:"accounts"`
}

// Uses is how many bytes the plan puts on each account for objects of
// these sealed sizes.
func (plan Plan) Uses(sizes []int64) map[string]int64 {
	uses := map[string]int64{}
	for _, size := range sizes {
		each := size
		if plan.Scheme != nil && plan.Scheme.Data > 0 {
			each = (size + int64(plan.Scheme.Data) - 1) / int64(plan.Scheme.Data)
		}
		for _, account := range plan.Accounts {
			uses[account] += each
		}
	}
	return uses
}

// ErrNoRoom means neither the accounts nor the overflow can take the Version.
var ErrNoRoom = errors.New("placement: no Storage Account has room")

// Choose plans a Version whose Chunks are sealed sizes bytes. overflow says
// whether the drive's own Content Store can take a piece or copy.
func Choose(sizes []int64, accounts []Account, overflow bool) (Plan, error) {
	var total, perPiece int64
	for _, size := range sizes {
		total += size
		perPiece += (size + Data - 1) / Data
	}
	accounts = slices.Clone(accounts)
	slices.SortStableFunc(accounts, func(a, b Account) int { return cmp.Compare(b.Room, a.Room) })

	if total < SmallFile {
		return copies(fitting(accounts, total, 1), SmallCopies, overflow)
	}
	if plan, ok := coded(accounts, perPiece, overflow); ok {
		return plan, nil
	}
	// Below 3 accounts with room: a copy on each, and one on the overflow.
	return copies(fitting(accounts, total, 1), len(accounts), overflow)
}

// fitting are the IDs of the accounts with room for times × size bytes.
func fitting(accounts []Account, size int64, times int64) []string {
	var ids []string
	for _, account := range accounts {
		if account.Room >= size*times {
			ids = append(ids, account.ID)
		}
	}
	return ids
}

// copies puts a copy on each of up to most accounts, and one on the overflow
// when that leaves fewer than SmallCopies, or only the overflow: whole, as
// before Storage Accounts.
func copies(ids []string, most int, overflow bool) (Plan, error) {
	ids = ids[:min(len(ids), most)]
	if len(ids) == 0 {
		if !overflow {
			return Plan{}, ErrNoRoom
		}
		return Plan{Accounts: []string{Overflow}}, nil
	}
	if len(ids) < SmallCopies && overflow {
		ids = append(ids, Overflow)
	}
	return Plan{Scheme: &content.Scheme{Copies: len(ids)}, Accounts: ids}, nil
}

// coded spreads Data+Parity pieces, one per account while there are enough,
// then the overflow for the last parity piece, then up to two per account.
// It needs at least 3 accounts with room.
func coded(accounts []Account, perPiece int64, overflow bool) (Plan, bool) {
	ones := fitting(accounts, perPiece, 1)
	if len(ones) < 3 {
		return Plan{}, false
	}
	slots := Data + Parity
	pieces := make([]string, 0, slots)
	pieces = append(pieces, ones[:min(len(ones), slots)]...)
	useOverflow := len(pieces) < slots && overflow
	if useOverflow {
		slots-- // the overflow takes the last, a parity piece
	}
	for _, id := range fitting(accounts, perPiece, maxPerAccount) {
		if len(pieces) >= slots {
			break
		}
		pieces = append(pieces, id)
	}
	if len(pieces) < slots {
		return Plan{}, false
	}
	if useOverflow {
		pieces = append(pieces, Overflow)
	}
	return Plan{Scheme: &content.Scheme{Data: Data, Parity: Parity}, Accounts: pieces}, true
}

// ProtectedRoom is how much more can be Stored coded Data+Parity on
// accounts with this much room each: the most D for which the accounts,
// each counted at most D/Data, hold (Data+Parity)/Data × D (#359). The
// overflow isn't counted.
func ProtectedRoom(rooms []int64) int64 {
	holds := func(d int64) bool {
		var held int64
		for _, room := range rooms {
			held += min(room, d/Data)
		}
		return held >= d/Data*(Data+Parity)
	}
	var total int64
	for _, room := range rooms {
		total += room
	}
	low, high := int64(0), total // holds(low) is true; find the largest
	for low < high {
		mid := low + (high-low+1)/2
		if holds(mid) {
			low = mid
		} else {
			high = mid - 1
		}
	}
	return low / Data * Data
}
