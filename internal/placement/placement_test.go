package placement

import (
	"errors"
	"slices"
	"testing"

	"obsignet/internal/content"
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
		scheme   string // "4+2" or "N copies"
		where    []string
	}{
		{"no accounts: one copy on Telegram", big, nil, true, "1 copies", []string{""}},
		{"six accounts, most room first: Telegram still takes the last parity piece", big, rooms(5*GB, 9*GB, 7*GB, 6*GB, 8*GB, 4*GB, 1*GB), true, "4+2", []string{"b", "e", "c", "d", "a", ""}},
		{"six accounts, no Telegram", big, rooms(5*GB, 9*GB, 7*GB, 6*GB, 8*GB, 4*GB, 1*GB), false, "4+2", []string{"b", "e", "c", "d", "a", "f"}},
		{"five accounts: Telegram takes the last parity piece", big, rooms(5*GB, 5*GB, 5*GB, 5*GB, 5*GB), true, "4+2", []string{"a", "b", "c", "d", "e", ""}},
		{"five accounts, no Telegram: one holds two", big, rooms(5*GB, 5*GB, 5*GB, 5*GB, 5*GB), false, "4+2", []string{"a", "b", "c", "d", "e", "a"}},
		{"four accounts: Telegram, then one doubled", big, rooms(5*GB, 5*GB, 5*GB, 5*GB), true, "4+2", []string{"a", "b", "c", "d", "a", ""}},
		{"four accounts, no Telegram: 2+2+1+1", big, rooms(5*GB, 5*GB, 5*GB, 5*GB), false, "4+2", []string{"a", "b", "c", "d", "a", "b"}},
		{"three accounts, no Telegram: 2+2+2", big, rooms(5*GB, 5*GB, 5*GB), false, "4+2", []string{"a", "b", "c", "a", "b", "c"}},
		{"two accounts: a copy each, and Telegram", big, rooms(5*GB, 5*GB), true, "3 copies", []string{"a", "b", ""}},
		{"one account: a copy, and Telegram", big, rooms(5 * GB), true, "2 copies", []string{"a", ""}},
		{"full accounts are left out", big, rooms(5*GB, 1<<20, 5*GB), true, "3 copies", []string{"a", "c", ""}},
		{"a small file: three copies, Telegram holding one", []int64{1000}, rooms(1*GB, 3*GB, 2*GB, 4*GB), true, "3 copies", []string{"d", "b", ""}},
		{"a small file, two accounts: Telegram holds one", []int64{1000}, rooms(1*GB, 3*GB), true, "3 copies", []string{"b", "a", ""}},
		{"a small file, no Telegram", []int64{1000}, rooms(1*GB, 3*GB), false, "2 copies", []string{"b", "a"}},
	} {
		plan, err := Choose(tc.sizes, tc.accounts, tc.overflow, Default)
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
	plan, err := Choose(big, rooms(5*GB, 100<<20, 100<<20, 100<<20), false, Default)
	if err != nil || plan.Scheme == nil || plan.Scheme.Copies != 1 || !slices.Equal(plan.Accounts, []string{"a"}) {
		t.Errorf("no room to double: %+v, %v", plan, err)
	}
	if _, err := Choose(big, rooms(1<<20), false, Default); !errors.Is(err, ErrNoRoom) {
		t.Errorf("nowhere at all: %v", err)
	}
}

// However pieces land, under every scheme offered, losing any one account
// leaves at least Data.
func TestAnyOneLostAccountLeavesEnough(t *testing.T) {
	for _, scheme := range coded {
		Data, Parity := scheme.Data, scheme.Parity
		for n := Needs(scheme, true); n <= Data+Parity+1; n++ {
			for _, overflow := range []bool{false, true} {
				if n < Needs(scheme, overflow) {
					continue
				}
				plan, err := Choose([]int64{128 << 20}, rooms(slices.Repeat([]int64{5 * GB}, n)...), overflow, scheme)
				if err != nil || plan.Scheme == nil || *plan.Scheme != scheme {
					t.Fatalf("%v, %d accounts: %+v, %v", scheme, n, plan, err)
				}
				checkLoss(t, plan, Data, Parity, n)
			}
		}
		// One account fewer than coding needs: copies instead.
		least := Needs(scheme, true)
		plan, err := Choose([]int64{128 << 20}, rooms(slices.Repeat([]int64{5 * GB}, least-1)...), true, scheme)
		if err != nil || plan.Scheme == nil || plan.Scheme.Copies == 0 {
			t.Errorf("%v with %d accounts: %+v, %v", scheme, least-1, plan, err)
		}
	}
}

func checkLoss(t *testing.T, plan Plan, Data, Parity, n int) {
	t.Helper()
	count := map[string]int{}
	for i, id := range plan.Accounts {
		count[id]++
		if id == Overflow && i < Data {
			t.Errorf("%d+%d, %d accounts: Telegram holds data piece %d", Data, Parity, n, i)
		}
	}
	for id, held := range count {
		if held > Parity {
			t.Errorf("%d+%d, %d accounts: losing %q loses %d pieces", Data, Parity, n, id, held)
		}
	}
	if count[Overflow] > 1 {
		t.Errorf("%d+%d, %d accounts: Telegram holds %d pieces", Data, Parity, n, count[Overflow])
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
		if got := ProtectedRoom(tc.rooms, Default); got != tc.want {
			t.Errorf("ProtectedRoom(%v) = %d, want %d", tc.rooms, got, tc.want)
		}
	}
}

func TestProtectedRoomOfOtherSchemes(t *testing.T) {
	eight := slices.Repeat([]int64{10}, 8)
	if got := ProtectedRoom(eight, content.Scheme{Data: 6, Parity: 2}); got != 60 { // 8 × 10 = 8/6 × 60
		t.Errorf("6+2 over eight = %d, want 60", got)
	}
	if got := ProtectedRoom(eight[:7], content.Scheme{Data: 6, Parity: 2}); got != 0 {
		t.Errorf("6+2 over seven = %d, want 0", got)
	}
	if got := ProtectedRoom([]int64{10, 20}, OneCopy); got != 30 {
		t.Errorf("One copy = %d, want 30", got)
	}
}

func TestOneCopy(t *testing.T) {
	for _, sizes := range [][]int64{{128 << 20}, {1000}} {
		plan, err := Choose(sizes, rooms(1*GB, 3*GB, 2*GB), true, OneCopy)
		if err != nil || plan.Scheme == nil || plan.Scheme.Copies != 1 || !slices.Equal(plan.Accounts, []string{"b"}) {
			t.Errorf("%v: %+v, %v", sizes, plan, err)
		}
	}
	if plan, err := Choose([]int64{1000}, nil, true, OneCopy); err != nil || plan.Scheme == nil || *plan.Scheme != OneCopy || !slices.Equal(plan.Accounts, []string{Overflow}) {
		t.Errorf("no accounts: %+v, %v", plan, err)
	}
	if _, err := Choose([]int64{1000}, nil, false, OneCopy); !errors.Is(err, ErrNoRoom) {
		t.Errorf("nowhere: %v", err)
	}
}

func TestOfferedAndValid(t *testing.T) {
	if got := Offered(); len(got) != 6 || !slices.Contains(got, Default) || !slices.Contains(got, content.Scheme{Data: 8, Parity: 3}) {
		t.Errorf("Offered() = %v", got) // every scheme, however few accounts (#465)
	}
	if Valid(OneCopy, false) || !Valid(OneCopy, true) || Valid(content.Scheme{Data: 5, Parity: 1}, true) || !Valid(Default, false) {
		t.Error("Valid")
	}
}

// With 5 accounts and no Telegram, 4+1 and 3+2 put one piece on each (#434).
func TestNarrowSchemesUseFiveAccounts(t *testing.T) {
	for _, scheme := range []content.Scheme{{Data: 4, Parity: 1}, {Data: 3, Parity: 2}} {
		plan, err := Choose([]int64{8 << 20}, rooms(GB, GB, GB, GB, GB), false, scheme)
		if err != nil || plan.Scheme == nil || *plan.Scheme != scheme || len(plan.Accounts) != 5 || slices.Contains(plan.Accounts, Overflow) {
			t.Errorf("%v: %+v, %v", scheme, plan, err)
			continue
		}
		if seen := map[string]bool{}; func() bool {
			for _, id := range plan.Accounts {
				seen[id] = true
			}
			return len(seen) != 5
		}() {
			t.Errorf("%v: pieces share an account: %v", scheme, plan.Accounts)
		}
	}
}

// One copy files go to a chosen account while it has room, or spread to
// the account holding the least; both fall back to the most room (#482).
func TestOneCopyOn(t *testing.T) {
	accounts := []Account{{ID: "a", Room: 10 << 30}, {ID: "b", Room: 5 << 30}, {ID: "c", Room: 1 << 20}}
	used := map[string]int64{"a": 9 << 30, "b": 2 << 30, "c": 0}
	on := func(where string, size int64) string {
		t.Helper()
		plan, err := OneCopyOn([]int64{size}, accounts, true, where, used)
		if err != nil {
			t.Fatal(err)
		}
		return plan.Accounts[0]
	}
	for where, want := range map[string]string{"account:b": "b", "account:gone": "a", "spread": "c"} {
		if got := on(where, 1<<10); got != want {
			t.Errorf("%s: on %s, want %s", where, got, want)
		}
	}
	if got := on("account:c", 2<<20); got != "a" {
		t.Errorf("the chosen account full: on %s, want the most room", got)
	}
	if got := on("spread", 2<<20); got != "b" {
		t.Errorf("spread, the least-held full: on %s, want b", got)
	}
}
