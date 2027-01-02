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

var telegram = Account{ID: Overflow, Room: Unlimited}

func TestChoose(t *testing.T) {
	big := []int64{128 << 20, 128 << 20, 10 << 20}
	for _, tc := range []struct {
		name     string
		sizes    []int64
		accounts []Account
		scheme   string
		where    []string
	}{
		{"only Telegram: one copy on it", big, []Account{telegram}, "1 copies", []string{""}},
		{"the highest accounts take the pieces, Telegram none", big, append(rooms(5*GB, 9*GB, 7*GB, 6*GB, 8*GB, 4*GB, 1*GB), telegram), "4+2", []string{"a", "b", "c", "d", "e", "f"}},
		{"five accounts: Telegram, last, takes the sixth piece", big, append(rooms(5*GB, 5*GB, 5*GB, 5*GB, 5*GB), telegram), "4+2", []string{"a", "b", "c", "d", "e", ""}},
		{"Telegram ordered first takes the first piece", big, append([]Account{telegram}, rooms(5*GB, 5*GB, 5*GB, 5*GB, 5*GB)...), "4+2", []string{"", "a", "b", "c", "d", "e"}},
		{"five accounts, no Telegram: one holds two", big, rooms(5*GB, 5*GB, 5*GB, 5*GB, 5*GB), "4+2", []string{"a", "b", "c", "d", "e", "a"}},
		{"four accounts, no Telegram: 2+2+1+1", big, rooms(5*GB, 5*GB, 5*GB, 5*GB), "4+2", []string{"a", "b", "c", "d", "a", "b"}},
		{"three accounts, no Telegram: 2+2+2", big, rooms(5*GB, 5*GB, 5*GB), "4+2", []string{"a", "b", "c", "a", "b", "c"}},
		{"two accounts and Telegram: 2+2+2", big, append(rooms(5*GB, 5*GB), telegram), "4+2", []string{"a", "b", "", "a", "b", ""}},
		{"one account and Telegram: a copy each", big, append(rooms(5*GB), telegram), "2 copies", []string{"a", ""}},
		{"full accounts are left out", big, append(rooms(5*GB, 1<<20, 5*GB), telegram), "4+2", []string{"a", "c", "", "a", "c", ""}},
		{"a small file: three copies on the highest", []int64{1000}, append(rooms(1*GB, 3*GB, 2*GB, 4*GB), telegram), "3 copies", []string{"a", "b", "c"}},
		{"a small file, two accounts: Telegram holds the third", []int64{1000}, append(rooms(1*GB, 3*GB), telegram), "3 copies", []string{"a", "b", ""}},
		{"a small file, no Telegram", []int64{1000}, rooms(1*GB, 3*GB), "2 copies", []string{"a", "b"}},
	} {
		plan, err := Choose(tc.sizes, tc.accounts, Default)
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

	plan, err := Choose(big, rooms(5*GB, 100<<20, 100<<20, 100<<20), Default)
	if err != nil || plan.Scheme == nil || plan.Scheme.Copies != 1 || !slices.Equal(plan.Accounts, []string{"a"}) {
		t.Errorf("no room to double: %+v, %v", plan, err)
	}
	if _, err := Choose(big, rooms(1<<20), Default); !errors.Is(err, ErrNoRoom) {
		t.Errorf("nowhere at all: %v", err)
	}
}

// Until the Owner orders them, accounts go most room first and Unlimited
// last; an order puts the accounts it names in it, a quota account it
// doesn't name just above its first Unlimited one, and an Unlimited one
// it doesn't name last (#543).
func TestOrdered(t *testing.T) {
	ids := func(accounts []Account) []string {
		var ids []string
		for _, account := range accounts {
			ids = append(ids, account.ID)
		}
		return ids
	}
	accounts := append([]Account{telegram}, rooms(1*GB, 3*GB, 2*GB)...)
	if got := ids(Ordered(accounts, nil)); !slices.Equal(got, []string{"b", "c", "a", ""}) {
		t.Errorf("no order: %q", got)
	}
	if got := ids(Ordered(accounts, []string{"a", "", "gone"})); !slices.Equal(got, []string{"a", "b", "c", ""}) {
		t.Errorf("ordered: %q", got)
	}
	if got := ids(Ordered(accounts, []string{"", "a"})); !slices.Equal(got, []string{"b", "c", "", "a"}) {
		t.Errorf("Telegram ordered first: %q", got)
	}
	late := append(slices.Clone(accounts), Account{ID: "telegram-2", Room: Unlimited})
	if got := ids(Ordered(late, []string{"a", "", "b", "c"})); !slices.Equal(got, []string{"a", "", "b", "c", "telegram-2"}) {
		t.Errorf("a new unlimited account: %q", got)
	}
}

// However pieces land, under every scheme offered, losing any one account
// leaves at least Data.
func TestAnyOneLostAccountLeavesEnough(t *testing.T) {
	for _, scheme := range coded {
		Data, Parity := scheme.Data, scheme.Parity
		for n := Needs(scheme); n <= Data+Parity+1; n++ {
			plan, err := Choose([]int64{128 << 20}, rooms(slices.Repeat([]int64{5 * GB}, n)...), scheme)
			if err != nil || plan.Scheme == nil || *plan.Scheme != scheme {
				t.Fatalf("%v, %d accounts: %+v, %v", scheme, n, plan, err)
			}
			checkLoss(t, plan, Data, Parity, n)
		}
		least := Needs(scheme)
		plan, err := Choose([]int64{128 << 20}, rooms(slices.Repeat([]int64{5 * GB}, least-1)...), scheme)
		if err != nil || plan.Scheme == nil || plan.Scheme.Copies == 0 {
			t.Errorf("%v with %d accounts: %+v, %v", scheme, least-1, plan, err)
		}
	}
}

func checkLoss(t *testing.T, plan Plan, Data, Parity, n int) {
	t.Helper()
	count := map[string]int{}
	for _, id := range plan.Accounts {
		count[id]++
	}
	for id, held := range count {
		if held > Parity {
			t.Errorf("%d+%d, %d accounts: losing %q loses %d pieces", Data, Parity, n, id, held)
		}
	}
}

func TestProtectedRoom(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rooms []int64
		want  int64
	}{
		{"no accounts", nil, 0},
		{"five can't hold six pieces", []int64{10, 10, 10, 10, 10}, 0},
		{"6 × 10 = 1.5 × 40", []int64{10, 10, 10, 10, 10, 10}, 40},
		{"a big one counts only D/4", []int64{100, 10, 10, 10, 10, 10}, 40},
		{"7 × 20 = 140 ≥ 1.5 × 92, 23 each", []int64{20, 20, 20, 20, 20, 20, 20}, 92},
		{"a full one counts nothing", []int64{0, 10, 10, 10, 10, 10, 10}, 40},
	} {
		if got := ProtectedRoom(tc.rooms, Default); got != tc.want {
			t.Errorf("%s: ProtectedRoom(%v) = %d, want %d", tc.name, tc.rooms, got, tc.want)
		}
	}
}

func TestProtectedRoomOfOtherSchemes(t *testing.T) {
	eight := slices.Repeat([]int64{10}, 8)
	if got := ProtectedRoom(eight, content.Scheme{Data: 6, Parity: 2}); got != 60 {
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
		plan, err := Choose(sizes, rooms(1*GB, 3*GB, 2*GB), OneCopy)
		if err != nil || plan.Scheme == nil || plan.Scheme.Copies != 1 || !slices.Equal(plan.Accounts, []string{"a"}) {
			t.Errorf("%v: %+v, %v", sizes, plan, err)
		}
	}
	if plan, err := Choose([]int64{1000}, []Account{telegram}, OneCopy); err != nil || plan.Scheme == nil || *plan.Scheme != OneCopy || !slices.Equal(plan.Accounts, []string{Overflow}) {
		t.Errorf("only Telegram: %+v, %v", plan, err)
	}
	if _, err := Choose([]int64{1000}, nil, OneCopy); !errors.Is(err, ErrNoRoom) {
		t.Errorf("nowhere: %v", err)
	}
}

func TestOffered(t *testing.T) {
	if got := Offered(); len(got) != 6 || !slices.Contains(got, Default) || !slices.Contains(got, content.Scheme{Data: 8, Parity: 3}) {
		t.Errorf("Offered() = %v", got)
	}
}

// With 5 accounts, 4+1 and 3+2 put one piece on each (#434).
func TestNarrowSchemesUseFiveAccounts(t *testing.T) {
	for _, scheme := range []content.Scheme{{Data: 4, Parity: 1}, {Data: 3, Parity: 2}} {
		plan, err := Choose([]int64{8 << 20}, rooms(GB, GB, GB, GB, GB), scheme)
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

// One copy files go to the highest ticked account with room, or spread to
// the ticked one holding the least; when every ticked one is full, to the
// highest other account with room (#482, #550).
func TestOneCopyOn(t *testing.T) {
	accounts := []Account{{ID: "a", Room: 10 << 30}, {ID: "b", Room: 5 << 30}, {ID: "c", Room: 1 << 20}}
	used := map[string]int64{"a": 9 << 30, "b": 2 << 30, "c": 0}
	on := func(ticked []string, spread bool, size int64) string {
		t.Helper()
		plan, err := OneCopyOn([]int64{size}, accounts, ticked, spread, used)
		if err != nil {
			t.Fatal(err)
		}
		return plan.Accounts[0]
	}
	for _, c := range []struct {
		ticked []string
		spread bool
		size   int64
		want   string
	}{
		{nil, false, 1 << 10, "a"},
		{nil, true, 1 << 10, "c"},
		{[]string{"b"}, false, 1 << 10, "b"},
		{[]string{"c", "b"}, false, 1 << 10, "b"},
		{[]string{"a", "b"}, true, 1 << 10, "b"},
		{[]string{"gone"}, false, 1 << 10, "a"},
		{[]string{"c"}, false, 2 << 20, "a"},
		{nil, true, 2 << 20, "b"},
		{[]string{"a", "c"}, true, 2 << 20, "a"},
	} {
		if got := on(c.ticked, c.spread, c.size); got != c.want {
			t.Errorf("%v spread %v, %d bytes: on %s, want %s", c.ticked, c.spread, c.size, got, c.want)
		}
	}
}

func TestPreferring(t *testing.T) {
	accounts := []Account{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	used := map[string]int64{"a": 1, "b": 3, "c": 0, "d": 2}
	for _, c := range []struct {
		ticked []string
		spread bool
		want   []string
	}{
		{nil, false, []string{"a", "b", "c", "d"}},
		{[]string{"d", "b", "gone"}, false, []string{"b", "d", "a", "c"}},
		{nil, true, []string{"c", "a", "d", "b"}},
		{[]string{"d", "b", "gone"}, true, []string{"d", "b", "a", "c"}},
	} {
		var got []string
		for _, account := range Preferring(accounts, c.ticked, c.spread, used) {
			got = append(got, account.ID)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%v spread %v: %v, want %v", c.ticked, c.spread, got, c.want)
		}
	}
}
