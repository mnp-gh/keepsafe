package placement

import (
	"errors"
	"slices"
	"testing"
)

const GB = 1 << 30

func rooms(rooms ...int64) []Account {
	var accounts []Account
	for i, room := range rooms {
		accounts = append(accounts, Account{ID: string(rune('a' + i)), Room: room})
	}
	return accounts
}

func TestChoose(t *testing.T) {
	big := []int64{128 << 20, 128 << 20, 10 << 20} // perPiece about 66.5 MB
	for _, tc := range []struct {
		name     string
		sizes    []int64
		accounts []Account
		overflow bool
		scheme   string // "whole", "4+2" or "N copies"
		where    []string
	}{
		{"no accounts: whole on Telegram, as today", big, nil, true, "whole", []string{""}},
		{"six accounts, most room first", big, rooms(5*GB, 9*GB, 7*GB, 6*GB, 8*GB, 4*GB, 1*GB), true, "4+2", []string{"b", "e", "c", "d", "a", "f"}},
		{"five accounts: Telegram takes the last parity piece", big, rooms(5*GB, 5*GB, 5*GB, 5*GB, 5*GB), true, "4+2", []string{"a", "b", "c", "d", "e", ""}},
		{"five accounts, no Telegram: one holds two", big, rooms(5*GB, 5*GB, 5*GB, 5*GB, 5*GB), false, "4+2", []string{"a", "b", "c", "d", "e", "a"}},
		{"four accounts: Telegram, then one doubled", big, rooms(5*GB, 5*GB, 5*GB, 5*GB), true, "4+2", []string{"a", "b", "c", "d", "a", ""}},
		{"four accounts, no Telegram: 2+2+1+1", big, rooms(5*GB, 5*GB, 5*GB, 5*GB), false, "4+2", []string{"a", "b", "c", "d", "a", "b"}},
		{"three accounts, no Telegram: 2+2+2", big, rooms(5*GB, 5*GB, 5*GB), false, "4+2", []string{"a", "b", "c", "a", "b", "c"}},
		{"two accounts: a copy each, and Telegram", big, rooms(5*GB, 5*GB), true, "3 copies", []string{"a", "b", ""}},
		{"one account: a copy, and Telegram", big, rooms(5 * GB), true, "2 copies", []string{"a", ""}},
		{"full accounts are left out", big, rooms(5*GB, 1<<20, 5*GB), true, "3 copies", []string{"a", "c", ""}},
		{"a small file: three copies", []int64{1000}, rooms(1*GB, 3*GB, 2*GB, 4*GB), true, "3 copies", []string{"d", "b", "c"}},
		{"a small file, two accounts: Telegram holds one", []int64{1000}, rooms(1*GB, 3*GB), true, "3 copies", []string{"b", "a", ""}},
		{"a small file, no Telegram", []int64{1000}, rooms(1*GB, 3*GB), false, "2 copies", []string{"b", "a"}},
	} {
		plan, err := Choose(tc.sizes, tc.accounts, tc.overflow)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		scheme := "whole"
		switch {
		case plan.Scheme == nil:
		case plan.Scheme.Copies > 0:
			scheme = string(rune('0'+plan.Scheme.Copies)) + " copies"
		default:
			scheme = string(rune('0'+plan.Scheme.Data)) + "+" + string(rune('0'+plan.Scheme.Parity))
		}
		if scheme != tc.scheme || !slices.Equal(plan.Accounts, tc.where) {
			t.Errorf("%s: %s on %q, want %s on %q", tc.name, scheme, plan.Accounts, tc.scheme, tc.where)
		}
	}

	// Room for one piece each but not two, and no Telegram: not coded;
	// copies need room for the whole Version, so only a has it.
	plan, err := Choose(big, rooms(5*GB, 100<<20, 100<<20, 100<<20), false)
	if err != nil || plan.Scheme == nil || plan.Scheme.Copies != 1 || !slices.Equal(plan.Accounts, []string{"a"}) {
		t.Errorf("no room to double: %+v, %v", plan, err)
	}
	if _, err := Choose(big, rooms(1<<20), false); !errors.Is(err, ErrNoRoom) {
		t.Errorf("nowhere at all: %v", err)
	}
}

// However pieces land, losing any one account leaves at least Data.
func TestAnyOneLostAccountLeavesEnough(t *testing.T) {
	for n := 3; n <= 7; n++ {
		for _, overflow := range []bool{false, true} {
			plan, err := Choose([]int64{128 << 20}, rooms(slices.Repeat([]int64{5 * GB}, n)...), overflow)
			if err != nil || plan.Scheme == nil || plan.Scheme.Data == 0 {
				t.Fatalf("%d accounts: %+v, %v", n, plan, err)
			}
			count := map[string]int{}
			for i, id := range plan.Accounts {
				count[id]++
				if id == Overflow && i < Data {
					t.Errorf("%d accounts: Telegram holds data piece %d", n, i)
				}
			}
			for id, held := range count {
				if Data+Parity-held < Data {
					t.Errorf("%d accounts: losing %q loses %d pieces", n, id, held)
				}
			}
			if count[Overflow] > 1 {
				t.Errorf("%d accounts: Telegram holds %d pieces", n, count[Overflow])
			}
		}
	}
}

func TestProtectedRoom(t *testing.T) {
	for _, tc := range []struct {
		rooms []int64
		want  int64
	}{
		{nil, 0},
		{[]int64{10, 10, 10, 10, 10}, 0},          // five can't hold six pieces
		{[]int64{10, 10, 10, 10, 10, 10}, 40},     // 6 × 10 = 1.5 × 40
		{[]int64{100, 10, 10, 10, 10, 10}, 40},    // a big one counts only D/4
		{[]int64{20, 20, 20, 20, 20, 20, 20}, 92}, // 7 × 20 = 140 ≥ 1.5 × 92 (23 each)
		{[]int64{0, 10, 10, 10, 10, 10, 10}, 40},
	} {
		if got := ProtectedRoom(tc.rooms); got != tc.want {
			t.Errorf("ProtectedRoom(%v) = %d, want %d", tc.rooms, got, tc.want)
		}
	}
}
