package vault

import (
	"errors"
	"testing"

	"obsignet/internal/placement"
)

// The Owner turns Archive on for a drive folder once there is an archive
// account, and lists it; a Guest can't, nor can a Compartment (#547).
func TestArchivingAFolder(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	o := v.browser(t)
	id := o.mkdir(t, "root", "Old")
	set := func(b browser, entry string, on, leave bool) error {
		body := map[string]any{"archive": on, "leave_archived": leave}
		return b.call(t, "PUT", "/entries/"+entry+"/archive", body, func(r Request) ([]byte, error) { return v.SetArchived(t.Context(), r, entry) }, nil)
	}
	if err := set(o, id, true, false); !errors.Is(err, ErrRefused) {
		t.Errorf("with no archive account: %v", err)
	}
	telegram := placement.Overflow
	if err := o.call(t, "PUT", "/archive", map[string]*string{"account": &telegram}, func(r Request) ([]byte, error) { return v.SetArchive(t.Context(), r) }, nil); err != nil {
		t.Fatal(err)
	}
	if err := set(o, id, true, false); err != nil {
		t.Fatal(err)
	}
	if !o.listed(t, id).Archive {
		t.Error("not listed as archived")
	}
	if err := set(o, "missing", true, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing folder: %v", err)
	}
	if err := set(o, id, false, true); err != nil || o.listed(t, id).Archive {
		t.Errorf("turning it off: %v", err)
	}

	album := shareWith(t, v, "Album", "guest@example.com")
	g := v.browserAs(t, "guest@example.com")
	g.in = album
	if err := set(g, g.mkdir(t, "root", "Theirs"), true, false); !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest's change = %v", err)
	}
	o.in = album
	if err := set(o, o.mkdir(t, "root", "Mine"), true, false); !errors.Is(err, ErrRefused) {
		t.Errorf("in a Compartment = %v", err)
	}
}
