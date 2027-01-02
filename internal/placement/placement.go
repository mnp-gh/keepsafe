// Package placement chooses where a new Version's Chunks go among the
// Storage Accounts (ADR-0017, #359): coded by the drive's or Compartment's
// scheme, 4+2 unless set otherwise (#362), over the highest accounts in the
// drive's order that have room, or full copies for small files and when too
// few accounts have room. Telegram is an account like the others (#543).
package placement

import (
	"cmp"
	"errors"
	"slices"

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
	coded   = []content.Scheme{{Data: 4, Parity: 1}, {Data: 3, Parity: 2}, Default, {Data: 6, Parity: 2}, {Data: 6, Parity: 3}, {Data: 8, Parity: 3}}
)

// Needs is how many accounts with room coding by scheme takes: those
// holding at most Parity pieces each.
func Needs(scheme content.Scheme) int {
	return (scheme.Data + scheme.Parity + scheme.Parity - 1) / scheme.Parity
}

// Offered are the coded schemes the Owner can choose: every one (#465).
// With fewer accounts than a scheme has pieces, some hold two or more, as
// codedPlan doubles them, and such files count as less protected.
func Offered() []content.Scheme { return slices.Clone(coded) }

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

// Ordered are accounts in order, by ID, highest first (#543). Those it
// doesn't name, most room first, go just above the first Unlimited one it
// names, or last when Unlimited themselves: as all do until the Owner
// orders them.
func Ordered(accounts []Account, order []string) []Account {
	var named, quota, unlimited []Account
	for _, account := range accounts {
		switch {
		case slices.Contains(order, account.ID):
			named = append(named, account)
		case account.Room >= Unlimited:
			unlimited = append(unlimited, account)
		default:
			quota = append(quota, account)
		}
	}
	slices.SortStableFunc(named, func(a, b Account) int { return cmp.Compare(slices.Index(order, a.ID), slices.Index(order, b.ID)) })
	slices.SortStableFunc(quota, func(a, b Account) int { return cmp.Compare(b.Room, a.Room) })
	at := slices.IndexFunc(named, func(account Account) bool { return account.Room >= Unlimited })
	if at < 0 {
		at = len(named)
	}
	return slices.Concat(named[:at], quota, named[at:], unlimited)
}

// ErrNoRoom means no account can take the Version.
var ErrNoRoom = errors.New("placement: no Storage Account has room")

// Choose plans a Version whose Chunks are sealed sizes bytes, kept by
// scheme, over accounts in order, highest first.
func Choose(sizes []int64, accounts []Account, scheme content.Scheme) (Plan, error) {
	var total, perPiece int64
	for _, size := range sizes {
		total += size
		if scheme.Data > 0 {
			perPiece += (size + int64(scheme.Data) - 1) / int64(scheme.Data)
		}
	}
	if scheme.Copies > 0 {
		return copies(fitting(accounts, total, 1), 1)
	}
	if total < SmallFile {
		return copies(fitting(accounts, total, 1), SmallCopies)
	}
	if plan, ok := codedPlan(accounts, perPiece, scheme); ok {
		return plan, nil
	}
	return copies(fitting(accounts, total, 1), len(accounts))
}

func fitting(accounts []Account, size int64, times int64) []string {
	var ids []string
	for _, account := range accounts {
		if account.Room >= size*times {
			ids = append(ids, account.ID)
		}
	}
	return ids
}

// OneCopyOn is Choose for One copy files (#482, #550): on the highest
// in order of the ticked accounts with room, every account when none is
// ticked, or when spread the one holding the least of used. When none of
// them has room, on the highest other account with room.
func OneCopyOn(sizes []int64, accounts []Account, ticked []string, spread bool, used map[string]int64) (Plan, error) {
	var total int64
	for _, size := range sizes {
		total += size
	}
	ids := fitting(accounts, total, 1)
	chosen := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return len(ticked) > 0 && !slices.Contains(ticked, id) })
	if spread {
		slices.SortStableFunc(chosen, func(a, b string) int { return cmp.Compare(used[a], used[b]) })
	}
	return copies(append(chosen, ids...), 1)
}

// Preferring are accounts with the ticked ones first, every one when none
// is ticked, each part in its order: a folder's choice of where its coded
// files go (#573). When spread, the first part goes by who holds the least
// of used instead (#664).
func Preferring(accounts []Account, ticked []string, spread bool, used map[string]int64) []Account {
	later := func(account Account) bool { return len(ticked) > 0 && !slices.Contains(ticked, account.ID) }
	first := slices.DeleteFunc(slices.Clone(accounts), later)
	rest := slices.DeleteFunc(slices.Clone(accounts), func(account Account) bool { return !later(account) })
	if spread {
		slices.SortStableFunc(first, func(a, b Account) int { return cmp.Compare(used[a.ID], used[b.ID]) })
	}
	return append(first, rest...)
}

func copies(ids []string, most int) (Plan, error) {
	ids = ids[:min(len(ids), most)]
	if len(ids) == 0 {
		return Plan{}, ErrNoRoom
	}
	return Plan{Scheme: &content.Scheme{Copies: len(ids)}, Accounts: ids}, nil
}

func codedPlan(accounts []Account, perPiece int64, scheme content.Scheme) (Plan, bool) {
	ones := fitting(accounts, perPiece, 1)
	slots := scheme.Data + scheme.Parity
	if len(ones) < Needs(scheme) {
		return Plan{}, false
	}
	pieces := make([]string, 0, slots)
	pieces = append(pieces, ones[:min(len(ones), slots)]...)
	for round := int64(2); round <= int64(scheme.Parity); round++ {
		for _, id := range fitting(accounts, perPiece, round) {
			if len(pieces) < slots {
				pieces = append(pieces, id)
			}
		}
	}
	if len(pieces) < slots {
		return Plan{}, false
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
	low, high := int64(0), total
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
