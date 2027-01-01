// Package placement chooses where a new Version's Chunks go among the
// Storage Accounts (ADR-0017, #359): coded by the drive's or Compartment's
// scheme, 4+2 unless set otherwise (#362), over the accounts with the most
// free room, or full copies for small files and when too few accounts have
// room. The drive's own Content Store (Telegram) is overflow only.
package placement

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"obsignet/internal/content"
)

const (
	// SmallFile is the size below which a coded Version gets full copies.
	SmallFile = 1 << 20
	// SmallCopies is how many copies a small file gets.
	SmallCopies = 3
)

var (
	// Default is the scheme until one is set: any 4 of 6 pieces rebuild a
	// Chunk, so any 2 accounts can be lost.
	Default = content.Scheme{Data: 4, Parity: 2}
	// OneCopy keeps each Chunk whole on one account: a Compartment's
	// choice, giving up protection for room (#362).
	OneCopy = content.Scheme{Copies: 1}
	// coded are the coded schemes the Owner can choose (#362), from the
	// fewest accounts that can be lost to the most; 4+1 and 3+2 fit 5
	// accounts (#434).
	coded = []content.Scheme{{Data: 4, Parity: 1}, {Data: 3, Parity: 2}, Default, {Data: 6, Parity: 2}, {Data: 6, Parity: 3}, {Data: 8, Parity: 3}}
)

// Needs is how many accounts with room coding by scheme takes, besides
// Telegram when it takes a piece: those holding at most Parity pieces each.
func Needs(scheme content.Scheme, telegram bool) int {
	pieces := scheme.Data + scheme.Parity
	if telegram {
		pieces--
	}
	return (pieces + scheme.Parity - 1) / scheme.Parity
}

// Offered are the coded schemes the Owner can choose: every one (#465).
// With fewer accounts than a scheme has pieces, some hold two or more, as
// codedPlan doubles them, and such files count as less protected.
func Offered() []content.Scheme { return slices.Clone(coded) }

// Valid says whether scheme is one a drive (or, with compartment, a
// Compartment) may be set to.
func Valid(scheme content.Scheme, compartment bool) bool {
	return slices.Contains(coded, scheme) || compartment && scheme == OneCopy
}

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

// Unlimited is Telegram's room, as an account (#438): more than any other,
// small enough to add up without overflowing.
const Unlimited int64 = 1 << 50

// ErrNoRoom means neither the accounts nor the overflow can take the Version.
var ErrNoRoom = errors.New("placement: no Storage Account has room")

// Choose plans a Version whose Chunks are sealed sizes bytes, kept by
// scheme. overflow says whether the drive's own Content Store can take a
// piece or copy.
func Choose(sizes []int64, accounts []Account, overflow bool, scheme content.Scheme) (Plan, error) {
	var total, perPiece int64
	for _, size := range sizes {
		total += size
		if scheme.Data > 0 {
			perPiece += (size + int64(scheme.Data) - 1) / int64(scheme.Data)
		}
	}
	accounts = slices.Clone(accounts)
	slices.SortStableFunc(accounts, func(a, b Account) int { return cmp.Compare(b.Room, a.Room) })

	if scheme.Copies > 0 {
		return oneCopy(fitting(accounts, total, 1), overflow)
	}
	if total < SmallFile {
		most := SmallCopies
		if overflow {
			most-- // Telegram holds one
		}
		return copies(fitting(accounts, total, 1), most, overflow)
	}
	if plan, ok := codedPlan(accounts, perPiece, overflow, scheme); ok {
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

// OneCopyOn is Choose for One copy files a folder sends somewhere (#482):
// where is journal.WhereSpread, for the account holding the least of
// used, or "account:" and an ID, for that account while it has room. Both
// fall back to the account with the most room, then Telegram.
func OneCopyOn(sizes []int64, accounts []Account, overflow bool, where string, used map[string]int64) (Plan, error) {
	var total int64
	for _, size := range sizes {
		total += size
	}
	accounts = slices.Clone(accounts)
	slices.SortStableFunc(accounts, func(a, b Account) int { return cmp.Compare(b.Room, a.Room) })
	ids := fitting(accounts, total, 1)
	if chosen, ok := strings.CutPrefix(where, "account:"); ok {
		if at := slices.Index(ids, chosen); at > 0 {
			ids = append([]string{chosen}, slices.Delete(ids, at, at+1)...)
		}
	} else if where == "spread" {
		slices.SortStableFunc(ids, func(a, b string) int { return cmp.Compare(used[a], used[b]) })
	}
	return oneCopy(ids, overflow)
}

// oneCopy puts the one copy on the account with the most room, or whole on
// the overflow if none has room.
func oneCopy(ids []string, overflow bool) (Plan, error) {
	switch {
	case len(ids) > 0:
		return Plan{Scheme: &content.Scheme{Copies: 1}, Accounts: ids[:1]}, nil
	case overflow:
		return onOverflow, nil
	}
	return Plan{}, ErrNoRoom
}

// onOverflow is one copy on Telegram, for want of room: marked as a copy,
// unlike a whole Chunk from before accounts, so the repair pass moves it
// once there is room (#362).
var onOverflow = Plan{Scheme: &content.Scheme{Copies: 1}, Accounts: []string{Overflow}}

// copies puts a copy on each of up to most accounts and, being an account
// like the others (#438), on Telegram; or only on Telegram, as One copy for
// want of room.
func copies(ids []string, most int, overflow bool) (Plan, error) {
	ids = ids[:min(len(ids), most)]
	if len(ids) == 0 {
		if !overflow {
			return Plan{}, ErrNoRoom
		}
		return onOverflow, nil
	}
	if overflow {
		ids = append(ids, Overflow)
	}
	return Plan{Scheme: &content.Scheme{Copies: len(ids)}, Accounts: ids}, nil
}

// codedPlan spreads Data+Parity pieces: Telegram, an account with
// unlimited room, takes the last, a parity piece, so reads, which fetch
// data pieces, stay off it (#438); the rest go one per account while there
// are enough, then up to Parity per account, so that losing any one account
// loses no more than Parity pieces. It needs the pieces besides Telegram's
// over Parity accounts with room, rounded up: 3 for 4+2.
func codedPlan(accounts []Account, perPiece int64, overflow bool, scheme content.Scheme) (Plan, bool) {
	ones := fitting(accounts, perPiece, 1)
	slots := scheme.Data + scheme.Parity
	if len(ones) < Needs(scheme, overflow) {
		return Plan{}, false
	}
	useOverflow := overflow
	if useOverflow {
		slots-- // Telegram takes the last, a parity piece
	}
	pieces := make([]string, 0, slots)
	pieces = append(pieces, ones[:min(len(ones), slots)]...)
	for round := int64(2); round <= int64(scheme.Parity); round++ { // a second piece on each that has room, then a third…
		for _, id := range fitting(accounts, perPiece, round) {
			if len(pieces) < slots {
				pieces = append(pieces, id)
			}
		}
	}
	if len(pieces) < slots {
		return Plan{}, false
	}
	if useOverflow {
		pieces = append(pieces, Overflow)
	}
	return Plan{Scheme: &content.Scheme{Data: scheme.Data, Parity: scheme.Parity}, Accounts: pieces}, true
}

// ProtectedRoom is how much more can be Stored coded by scheme on accounts
// with this much room each: the most D for which the accounts, each counted
// at most D/Data, hold (Data+Parity)/Data × D (#359). Count Telegram among
// them as Unlimited (#438). For One copy it is all the room there is.
func ProtectedRoom(rooms []int64, scheme content.Scheme) int64 {
	if scheme.Data == 0 {
		var total int64
		for _, room := range rooms {
			total += room
		}
		return total
	}
	data, parity := int64(scheme.Data), int64(scheme.Parity)
	holds := func(d int64) bool {
		var held int64
		for _, room := range rooms {
			held += min(room, d/data)
		}
		return held >= d/data*(data+parity)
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
	return low / data * data
}
