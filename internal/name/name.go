// Package name holds the rules for file and folder names (#42). Names are
// stored in Unicode NFC and are unique within a folder, compared with
// simple case folding.
package name

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// MaxBytes is the longest name, in bytes of UTF-8.
const MaxBytes = 255

// ErrInvalid means a name can't be used.
var ErrInvalid = errors.New("name: empty, \".\" or \"..\", contains \"/\", a control or bidi character, or longer than 255 bytes")

// Clean returns name in NFC, or ErrInvalid if it can't be used.
func Clean(name string) (string, error) {
	name = norm.NFC.String(name)
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") || strings.ContainsFunc(name, hidden) || len(name) > MaxBytes || !utf8.ValidString(name) {
		return "", ErrInvalid
	}
	return name, nil
}

// Untitled stands in for a name with nothing left once Strip is done.
const Untitled = "Untitled"

// Strip removes the characters Clean refuses to let in from a name that
// came from elsewhere, such as a channel title the Storage Account can
// rename, so it can't hide or reorder what is shown (#203).
func Strip(name string) string {
	if name = strings.Join(strings.FieldsFunc(name, hidden), ""); name == "" {
		return Untitled
	}
	return name
}

// hidden says whether r is a control character, NUL included, or one that
// changes the direction text is shown in: a name like "invoice\u202efdp.exe"
// shows as "invoiceexe.pdf" (#203). Zero-width joiners stay, for emoji and
// scripts that need them.
func hidden(r rune) bool {
	switch {
	case unicode.Is(unicode.Cc, r):
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069: // embeddings, overrides, isolates
		return true
	}
	return r == 0x200e || r == 0x200f || r == 0x061c // left-to-right, right-to-left and Arabic letter marks
}

// Same says whether two names clash: equal once in NFC and case-folded.
func Same(a, b string) bool {
	return strings.EqualFold(norm.NFC.String(a), norm.NFC.String(b))
}

// KeepBoth returns name, or if taken says it is in use, the first free
// "name (2)", "name (3)"... A file's number goes before its first extension;
// a folder's goes at the end.
func KeepBoth(name string, folder bool, taken func(string) bool) string {
	base, extension := name, ""
	if !folder {
		base, extension = split(name)
	}
	return numbered(base, extension, taken)
}

// ConflictCopy names the copy kept when a save was based on a Version that
// is no longer the newest: "name (conflict 2026-12-14 15.30).ext", at the
// Gateway's clock in UTC, numbered Keep Both style if that is taken too.
func ConflictCopy(name string, at time.Time, taken func(string) bool) string {
	base, extension := split(name)
	return numbered(base+at.UTC().Format(" (conflict 2006-01-02 15.04)"), extension, taken)
}

// numbered returns base+extension, or the first free one with " (n)" after
// base.
func numbered(base, extension string, taken func(string) bool) string {
	if candidate := base + extension; !taken(candidate) {
		return candidate
	}
	for number := 2; ; number++ {
		if candidate := fmt.Sprintf("%s (%d)%s", base, number, extension); !taken(candidate) {
			return candidate
		}
	}
}

// split cuts a file name before its first extension. ".bashrc" has none.
func split(name string) (base, extension string) {
	withoutLeadingDots := strings.TrimLeft(name, ".")
	if dot := strings.IndexByte(withoutLeadingDots, '.'); dot >= 0 {
		cut := len(name) - len(withoutLeadingDots) + dot
		return name[:cut], name[cut:]
	}
	return name, ""
}
