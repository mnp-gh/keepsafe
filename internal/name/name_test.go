package name

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCleanRefusesWhatCantBeAName(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "a/b", "a\x00b", strings.Repeat("é", 128), "\xff",
		"a\tb", "a\nb", "\x1b[31m", "a\u007fb", "invoice\u202efdp.exe", "a\u2066b", "a\u200fb", "a\u061cb"} {
		if _, err := Clean(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("Clean(%q) = %v", bad, err)
		}
	}
	if got, err := Clean("éclair.txt"); err != nil || got != "éclair.txt" {
		t.Errorf("Clean gave %q, %v; want NFC", got, err)
	}
	if _, err := Clean("family 👨\u200d👩\u200d👧.jpg"); err != nil {
		t.Errorf("a zero-width joiner refused: %v", err)
	}
	if _, err := Clean(strings.Repeat("a", MaxBytes)); err != nil {
		t.Errorf("255 bytes refused: %v", err)
	}
}

func TestSameFoldsCaseAndNormalises(t *testing.T) {
	if !Same("Report.PDF", "report.pdf") || !Same("é", "É") || Same("a", "b") {
		t.Error("Same compares wrongly")
	}
}

func takenOf(names ...string) func(string) bool {
	return func(name string) bool {
		for _, n := range names {
			if Same(n, name) {
				return true
			}
		}
		return false
	}
}

func TestKeepBoth(t *testing.T) {
	for _, c := range []struct {
		name   string
		folder bool
		taken  []string
		want   string
	}{
		{"a.txt", false, nil, "a.txt"},
		{"a.txt", false, []string{"A.TXT"}, "a (2).txt"},
		{"a.tar.gz", false, []string{"a.tar.gz", "a (2).tar.gz"}, "a (3).tar.gz"},
		{".bashrc", false, []string{".bashrc"}, ".bashrc (2)"},
		{"v1.2", true, []string{"v1.2"}, "v1.2 (2)"},
	} {
		if got := KeepBoth(c.name, c.folder, takenOf(c.taken...)); got != c.want {
			t.Errorf("KeepBoth(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestConflictCopyUsesUTCAndNumbersRepeats(t *testing.T) {
	at := time.Date(2026, 12, 14, 21, 0, 0, 0, time.FixedZone("IST", 5*3600+1800)) // 15.30 UTC
	first := ConflictCopy("report.pdf", at, takenOf())
	if first != "report (conflict 2026-12-14 15.30).pdf" {
		t.Fatalf("first = %q", first)
	}
	if second := ConflictCopy("report.pdf", at, takenOf(first)); second != "report (conflict 2026-12-14 15.30) (2).pdf" {
		t.Errorf("second = %q", second)
	}
}

func TestStripRemovesWhatCleanRefuses(t *testing.T) {
	for title, want := range map[string]string{
		"Album":           "Album",
		"Al\u202ebum\n":   "Album",
		"\u202e\u2066\t":  Untitled,
		"👨\u200d👩 photos": "👨\u200d👩 photos",
	} {
		if got := Strip(title); got != want {
			t.Errorf("Strip(%q) = %q, want %q", title, got, want)
		}
	}
}
