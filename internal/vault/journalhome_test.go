package vault

import (
	"slices"
	"testing"

	"obsignet/internal/placement"
)

// A Compartment's Journal goes on the two chosen accounts with the most
// room, or its only chosen one and Telegram, and stays put while where it
// is still fits the choice (#424).
func TestWhereACompartmentsJournalBelongs(t *testing.T) {
	rooms := []placement.Account{{ID: "a", Room: 1 << 30}, {ID: "b", Room: 5 << 30}, {ID: "c", Room: 3 << 30}, {ID: "d", Room: 3 << 30}}
	for _, each := range []struct {
		name       string
		chosen, on []string
		want       []string
	}{
		{"every account, on two", nil, []string{"ja", "jb"}, nil},
		{"every account, beside Telegram", nil, []string{"a", ""}, []string{"b", "c"}},
		{"two chosen, one not", []string{"a", "c"}, []string{"c", "ja"}, []string{"c", "a"}},
		{"already on chosen ones", []string{"a", "b", "c"}, []string{"a", "c"}, nil},
		{"one chosen", []string{"a"}, []string{"ja", "jb"}, []string{"a", ""}},
		{"one chosen, there", []string{"a"}, []string{"a", ""}, nil},
		{"ties by ID", []string{"c", "d"}, []string{"ja", "jb"}, []string{"c", "d"}},
	} {
		got, err := journalTarget(rooms, each.chosen, each.on)
		if err != nil || !slices.Equal(got, each.want) {
			t.Errorf("%s: %v, %v; want %v", each.name, got, err, each.want)
		}
	}
	if _, err := journalTarget(rooms, []string{"gone"}, []string{"ja", "jb"}); err == nil {
		t.Error("moved onto an account that hasn't started")
	}
}
