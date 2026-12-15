package vault

import (
	"errors"
	"strings"
	"testing"
	"time"

	"keepsafe/internal/journal"
	"keepsafe/internal/transport"
)

func TestCompartmentsAreCreatedSharedAndHanded(t *testing.T) {
	v, fake := unlockWithDrive(t)
	fake.Password = "2fa"
	b := v.browser(t)

	var created struct{ ID string }
	err := b.call(t, "POST", "/compartments", map[string]any{"name": "Wedding"}, func(r Request) ([]byte, error) {
		return v.CreateCompartment(t.Context(), r)
	}, &created)
	if err != nil || created.ID == "" {
		t.Fatalf("create = %v, %+v", err, created)
	}
	guests := "/compartments/" + created.ID + "/guests"
	add := func(id, path string, body map[string]any) error {
		return b.call(t, "POST", path, body, func(r Request) ([]byte, error) { return v.AddGuest(t.Context(), r, id) }, nil)
	}
	if err := add(created.ID, guests, map[string]any{"email": "member@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := add(created.ID, guests, map[string]any{"email": "no at sign"}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("bad email = %v", err)
	}
	if err := add("nope", "/compartments/nope/guests", map[string]any{"email": "a@b.c"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown Compartment = %v", err)
	}

	owner := "/compartments/" + created.ID + "/owner"
	hand := func(password string) error {
		body := map[string]any{"email": "guest@example.com", "telegram": "@guest", "password": password}
		return b.call(t, "POST", owner, body, func(r Request) ([]byte, error) { return v.HandCompartment(t.Context(), r, created.ID) }, nil)
	}
	if err := hand("wrong"); !errors.Is(err, ErrHandRefused) {
		t.Fatalf("Hand with a wrong password = %v", err)
	}
	if err := hand("2fa"); err != nil {
		t.Fatal(err)
	}

	var listed struct{ Compartments []compartmentItem }
	err = b.call(t, "POST", "/compartments/list", nil, func(r Request) ([]byte, error) { return v.ListCompartments(r) }, &listed)
	if err != nil {
		t.Fatal(err)
	}
	want := []guestItem{{Email: "member@example.com"}, {Email: "guest@example.com", Telegram: "@guest"}}
	if len(listed.Compartments) != 1 || listed.Compartments[0].Name != "Wedding" || len(listed.Compartments[0].Guests) != 2 ||
		listed.Compartments[0].Guests[0] != want[0] || listed.Compartments[0].Guests[1] != want[1] {
		t.Fatalf("list = %+v", listed)
	}
}

func TestGuestsSeeOnlyTheirCompartments(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	ids := map[string]string{}
	for _, name := range []string{"Shared", "Private"} {
		var created struct{ ID string }
		err := b.call(t, "POST", "/compartments", map[string]any{"name": name}, func(r Request) ([]byte, error) {
			return v.CreateCompartment(t.Context(), r)
		}, &created)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = created.ID
	}
	if v.IsGuest("guest@example.com") {
		t.Fatal("a Guest before being added")
	}
	path := "/compartments/" + ids["Shared"] + "/guests"
	err := b.call(t, "POST", path, map[string]any{"email": "guest@example.com"}, func(r Request) ([]byte, error) {
		return v.AddGuest(t.Context(), r, ids["Shared"])
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !v.IsGuest("Guest@Example.com") {
		t.Fatal("not a Guest after being added")
	}

	var listed struct{ Compartments []compartmentItem }
	g := v.browserAs(t, "guest@example.com")
	if err := g.call(t, "POST", "/compartments/list", nil, func(r Request) ([]byte, error) { return v.ListCompartments(r) }, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Compartments) != 1 || listed.Compartments[0].Name != "Shared" || len(listed.Compartments[0].Guests) != 1 {
		t.Fatalf("Guest's list = %+v", listed)
	}
	v.Lock()
	if v.IsGuest("guest@example.com") {
		t.Error("a Guest while Locked")
	}
}

// shareWith makes a Compartment named name and adds email as its Guest.
func shareWith(t *testing.T, v *testVault, name, email string) string {
	t.Helper()
	b := v.browser(t)
	var created struct{ ID string }
	err := b.call(t, "POST", "/compartments", map[string]any{"name": name}, func(r Request) ([]byte, error) {
		return v.CreateCompartment(t.Context(), r)
	}, &created)
	if err == nil {
		err = b.call(t, "POST", "/compartments/"+created.ID+"/guests", map[string]any{"email": email}, func(r Request) ([]byte, error) {
			return v.AddGuest(t.Context(), r, created.ID)
		}, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return created.ID
}

func TestGuestsChangeOnlyWhatTheyAdded(t *testing.T) {
	v, _ := unlockWithDrive(t)
	id := shareWith(t, v, "Album", "guest@example.com")
	o, g := v.browser(t), v.browserAs(t, "guest@example.com")
	o.in, g.in = id, id

	theirs, mine := g.mkdir(t, "root", "Guest's"), o.mkdir(t, "root", "Owner's")
	rename := func(b browser, entry, to string) error {
		return b.call(t, "POST", "/entries/"+entry+"/rename", map[string]any{"name": to}, func(r Request) ([]byte, error) {
			return v.Rename(t.Context(), r, entry)
		}, nil)
	}
	if err := rename(g, mine, "Taken"); !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest renaming the Owner's folder = %v", err)
	}
	if err := rename(g, theirs, "Mine"); err != nil {
		t.Errorf("a Guest renaming their own folder = %v", err)
	}
	if err := rename(o, theirs, "Owner can"); err != nil {
		t.Errorf("the Owner renaming a Guest's folder = %v", err)
	}
	do := func(b browser, path string, op func(Request) ([]byte, error)) error {
		return b.call(t, "POST", path, nil, op, nil)
	}
	if err := do(g, "/entries/"+theirs, func(r Request) ([]byte, error) { return v.Delete(t.Context(), r, theirs) }); err != nil {
		t.Fatal(err)
	}
	if err := do(g, "/entries/"+theirs+"/purge", func(r Request) ([]byte, error) { return v.Purge(t.Context(), r, theirs) }); !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest's Purge = %v", err)
	}
	if err := do(g, "/trash", func(r Request) ([]byte, error) { return v.EmptyTrash(t.Context(), r) }); !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest's Empty Trash = %v", err)
	}
	if err := do(g, "/entries/"+theirs+"/restore", func(r Request) ([]byte, error) { return v.Restore(t.Context(), r, theirs) }); err != nil {
		t.Errorf("a Guest restoring their own folder = %v", err)
	}
	if err := do(o, "/entries/"+mine+"/mirror", func(r Request) ([]byte, error) { return v.Mirror(t.Context(), r, mine, true) }); !errors.Is(err, ErrRefused) {
		t.Errorf("Mirroring inside a Compartment = %v", err)
	}

	// The drive never shows the Compartment's Entries, and a stranger can't open it.
	if page := v.browser(t).list(t, "root", nil, 10); len(page.Entries) != 0 {
		t.Errorf("the drive lists %+v", page.Entries)
	}
	stranger := v.browserAs(t, "stranger@example.com")
	stranger.in = id
	err := stranger.call(t, "POST", "/entries/root/children", map[string]any{}, func(r Request) ([]byte, error) { return v.ListChildren(r, "root") }, nil)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("a stranger listing the Compartment = %v", err)
	}
}

func TestWhoeverSavedLastMayChangeAFile(t *testing.T) {
	v, _ := unlockWithDrive(t)
	id := shareWith(t, v, "Album", "guest@example.com")
	o, g := v.browser(t), v.browserAs(t, "guest@example.com")
	o.in, g.in = id, id

	upload := func(b browser, body map[string]any, text string) journal.EntryID {
		t.Helper()
		var created createdBody
		err := b.call(t, "POST", "/compartments/"+id+"/uploads", body, func(r Request) ([]byte, error) {
			c, err := v.CreateUpload(r)
			return c.Sealed, err
		}, &created)
		if err != nil {
			t.Fatal(err)
		}
		sealed, _ := transport.SealUploadPart(b.secret, created.Upload, 0, []byte(text))
		part := Request{Session: b.id, Email: b.as, Owner: b.as == owner, Compartment: id, Body: sealed}
		if _, err := v.UploadPart(part, created.Upload, 0); err != nil {
			t.Fatal(err)
		}
		return created.Entry
	}
	stored := func(entry journal.EntryID, count int) string {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			v.mu.Lock()
			opened := v.compartments[0]
			v.mu.Unlock()
			if got, _ := opened.Drive.Index.Entry(entry); len(got.Versions) == count {
				return got.Versions[count-1].By
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s never had %d Versions", entry, count)
		return ""
	}

	file := upload(g, map[string]any{"parent": "", "name": "a.txt", "size": 3}, "abc")
	if by := stored(file, 1); by != "guest@example.com" {
		t.Fatalf("Stored by %q", by)
	}
	upload(o, map[string]any{"entry": file, "size": 3}, "xyz")
	stored(file, 2)
	err := g.call(t, "POST", "/entries/"+string(file)+"/rename", map[string]any{"name": "b.txt"}, func(r Request) ([]byte, error) {
		return v.Rename(t.Context(), r, string(file))
	}, nil)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest renaming a file the Owner saved last = %v", err)
	}
	var page pageBody
	if err := g.call(t, "POST", "/entries/root/children", map[string]any{}, func(r Request) ([]byte, error) { return v.ListChildren(r, "root") }, &page); err != nil || len(page.Entries) != 1 || !strings.HasSuffix(page.Entries[0].Name, ".txt") {
		t.Errorf("Guest's listing = %+v, %v", page, err)
	}
}
