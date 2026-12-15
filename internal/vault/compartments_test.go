package vault

import (
	"errors"
	"testing"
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
