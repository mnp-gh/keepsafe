package content

import "testing"

func TestHeld(t *testing.T) {
	coded := Chunk{Size: 40, Scheme: &Scheme{Data: 4, Parity: 2}, Places: []Place{
		{Account: "a", Ref: "1"}, {Account: "a", Ref: "2"}, {Account: "b", Ref: "3"}, {Account: "", Ref: "4"},
	}}
	copies := Chunk{Size: 7, Scheme: &Scheme{Copies: 2}, Places: []Place{{Account: "b", Ref: "5"}, {Account: "c", Ref: "6"}}}
	whole := Chunk{Size: 3, Ref: "t"}
	got := Held([]Version{{Chunks: []Chunk{coded, copies}}, {Chunks: []Chunk{whole}}})
	want := map[string]Holding{
		"a": {Bytes: 20, Pieces: 2},
		"b": {Bytes: 17, Pieces: 1, Copies: 1},
		"c": {Bytes: 7, Copies: 1},
		"":  {Bytes: 13, Pieces: 1, Copies: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("held %v", got)
	}
	for account, holding := range want {
		if got[account] != holding {
			t.Errorf("%q: %+v, want %+v", account, got[account], holding)
		}
	}
}
