package vault

import (
	"errors"
	"testing"

	"obsignet/internal/content"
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

// The Mirror on the archive account leaves out Chunks whose only copy is
// already there (#547); the bucket Mirror takes everything.
func TestTheMirrorLeavesArchivedChunks(t *testing.T) {
	one := &content.Scheme{Copies: 1}
	archived := content.Chunk{ID: "a", Scheme: one, Places: []content.Place{{Account: "tg", Ref: "1"}}}
	ordinary := content.Chunk{ID: "b", Scheme: one, Places: []content.Place{{Account: "gdrive", Ref: "2"}}}
	versions := []content.Version{{ID: "v", Chunks: []content.Chunk{archived, ordinary}, Thumbnail: &archived}}
	onArchive := func(chunk content.Chunk) bool { return len(chunk.Places) == 1 && chunk.Places[0].Account == "tg" }
	kept := mirroring(versions, onArchive)
	if len(kept[0].Chunks) != 1 || kept[0].Chunks[0].ID != "b" || kept[0].Thumbnail != nil {
		t.Errorf("mirrored %+v", kept[0])
	}
	if len(versions[0].Chunks) != 2 || len(mirroring(versions, nil)[0].Chunks) != 2 {
		t.Error("the bucket Mirror left something out, or the Index's Versions changed")
	}
}

// The Owner sets the cold tier once there is an archive account, and
// marks a folder Never cold while it is on (#548).
func TestSettingTheColdTier(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	o := v.browser(t)
	id := o.mkdir(t, "root", "Keep")
	tier := func(months int, leave bool) error {
		body := map[string]any{"months": months, "leave_cold": leave}
		return o.call(t, "PUT", "/cold-tier", body, func(r Request) ([]byte, error) { return v.SetColdTier(t.Context(), r) }, nil)
	}
	never := func(on bool) error {
		return o.call(t, "PUT", "/entries/"+id+"/never-cold", map[string]bool{"never_cold": on}, func(r Request) ([]byte, error) { return v.SetNeverCold(t.Context(), r, id) }, nil)
	}
	if err := tier(3, false); !errors.Is(err, ErrRefused) {
		t.Errorf("with no archive account: %v", err)
	}
	telegram := placement.Overflow
	if err := o.call(t, "PUT", "/archive", map[string]*string{"account": &telegram}, func(r Request) ([]byte, error) { return v.SetArchive(t.Context(), r) }, nil); err != nil {
		t.Fatal(err)
	}
	if err := never(true); !errors.Is(err, ErrRefused) {
		t.Errorf("Never cold with the tier off: %v", err)
	}
	if err := tier(5, false); !errors.Is(err, ErrBadRequest) {
		t.Errorf("5 months: %v", err)
	}
	if err := tier(6, false); err != nil || v.Status().ColdMonths != 6 {
		t.Fatalf("6 months: %v, status %d", err, v.Status().ColdMonths)
	}
	if err := never(true); err != nil || !o.listed(t, id).NeverCold {
		t.Errorf("Never cold: %v", err)
	}
	if err := tier(0, true); err != nil || v.Status().ColdMonths != 0 || o.listed(t, id).NeverCold {
		t.Errorf("turning it off: %v", err)
	}
}
