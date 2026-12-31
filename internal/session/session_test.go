package session

import (
	"bytes"
	"crypto/hpke"
	"errors"
	"fmt"
	"testing"
	"time"

	"obsignet/internal/transport"
)

const owner = "owner@example.com"

type fixture struct {
	store *Store
	key   hpke.PrivateKey
	clock time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	store, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Destroy)
	key, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{store: store, key: key, clock: time.Unix(1_000_000, 0)}
	store.now = func() time.Time { return f.clock }
	return f
}

// open opens an Owner session the way a browser does, with secret filled
// with fill.
func (f *fixture) open(t *testing.T, fill byte) string {
	t.Helper()
	return f.openAs(t, owner, fill)
}

// openAs opens a session for identity, a Guest unless it is the Owner. The
// clock moves on 7s, so no identity opens too many a minute.
func (f *fixture) openAs(t *testing.T, identity string, fill byte) string {
	t.Helper()
	wrapped, err := transport.Wrap(f.key.PublicKey().Bytes(), bytes.Repeat([]byte{fill}, transport.SecretSize), identity)
	if err != nil {
		t.Fatal(err)
	}
	id, err := f.store.Open([]hpke.PrivateKey{f.key}, wrapped, identity, identity == owner, f.clock.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(7 * time.Second)
	return id
}

func (f *fixture) isOpen(id, identity string) bool {
	_, err := f.store.Secret(id, identity)
	return err == nil
}

func TestSecretIsKeptForItsIdentityUntilItExpires(t *testing.T) {
	f := newFixture(t)
	id := f.open(t, 7)

	secret, err := f.store.Secret(id, owner)
	if err != nil || !bytes.Equal(secret, bytes.Repeat([]byte{7}, transport.SecretSize)) {
		t.Fatalf("Secret = %x, %v", secret, err)
	}
	if _, err := f.store.Secret(id, "Owner@example.com"); !errors.Is(err, ErrNoSession) {
		t.Errorf("another identity got the secret: %v", err)
	}
	f.clock = f.clock.Add(time.Hour + time.Second)
	if _, err := f.store.Secret(id, owner); !errors.Is(err, ErrNoSession) {
		t.Errorf("expired session still open: %v", err)
	}
}

func TestOpenRefusesAWrongWrap(t *testing.T) {
	f := newFixture(t)
	wrapped, _ := transport.Wrap(f.key.PublicKey().Bytes(), make([]byte, transport.SecretSize), "someone@example.com")
	if _, err := f.store.Open([]hpke.PrivateKey{f.key}, wrapped, owner, true, f.clock.Add(time.Hour)); err == nil {
		t.Error("opened a session wrapped for another identity")
	}
}

func TestEndWipesTheSlot(t *testing.T) {
	f := newFixture(t)
	id := f.open(t, 7)
	f.store.End(id, "guest@example.com")
	if _, err := f.store.Secret(id, owner); err != nil {
		t.Fatalf("another identity ended the session: %v", err)
	}
	f.store.End(id, owner)
	if _, err := f.store.Secret(id, owner); !errors.Is(err, ErrNoSession) {
		t.Errorf("ended session still open: %v", err)
	}
	if !bytes.Equal(f.store.page.Bytes(), make([]byte, Capacity*slotSize)) {
		t.Error("ended session's secret left in the page")
	}
}

func TestAnIdentityPastItsCapEndsItsOwnLeastRecentlyUsed(t *testing.T) {
	f := newFixture(t)
	other := f.openAs(t, "other@example.com", 1)
	ids := make([]string, PerIdentity)
	for i := range ids {
		ids[i] = f.open(t, byte(i))
	}
	f.store.Secret(ids[0], owner) // the oldest is used again, so the second oldest goes

	newest := f.open(t, 200)
	if f.isOpen(ids[1], owner) {
		t.Error("least recently used session kept")
	}
	for _, id := range []string{ids[0], ids[2], newest} {
		if !f.isOpen(id, owner) {
			t.Errorf("session %s ended", id)
		}
	}
	if !f.isOpen(other, "other@example.com") {
		t.Error("another identity's session ended")
	}
	if secret, _ := f.store.Secret(newest, owner); secret[0] != 200 {
		t.Error("new session's secret not in its slot")
	}
}

func TestGuestsNeverEndTheOwnersSessions(t *testing.T) {
	f := newFixture(t)
	owners := []string{f.open(t, 1), f.open(t, 2)}
	guests := (Capacity - OwnerSlots) / PerIdentity
	var first string
	for g := range guests + 1 { // one Guest more than their share holds
		for i := range PerIdentity {
			id := f.openAs(t, fmt.Sprintf("guest%d@example.com", g), byte(i))
			if first == "" {
				first = id
			}
		}
	}
	for _, id := range owners {
		if !f.isOpen(id, owner) {
			t.Error("a Guest ended the Owner's session")
		}
	}
	if f.isOpen(first, "guest0@example.com") {
		t.Error("the Guests' least recently used session kept")
	}
}

func TestOpeningIsLimitedPerIdentity(t *testing.T) {
	f := newFixture(t)
	wrapped, _ := transport.Wrap(f.key.PublicKey().Bytes(), make([]byte, transport.SecretSize), owner)
	for range OpensPerMinute {
		if _, err := f.store.Open([]hpke.PrivateKey{f.key}, wrapped, owner, true, f.clock.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		f.clock = f.clock.Add(time.Second)
	}
	var tooMany *TooMany
	if _, err := f.store.Open([]hpke.PrivateKey{f.key}, wrapped, owner, true, f.clock.Add(time.Hour)); !errors.As(err, &tooMany) || tooMany.Wait != 50*time.Second {
		t.Fatalf("one more: %v", err)
	}
	f.openAs(t, "guest@example.com", 1) // others aren't held up
	f.clock = f.clock.Add(50 * time.Second)
	if _, err := f.store.Open([]hpke.PrivateKey{f.key}, wrapped, owner, true, f.clock.Add(time.Hour)); err != nil {
		t.Errorf("a minute after the first: %v", err)
	}
}

func TestDestroyEndsEverything(t *testing.T) {
	f := newFixture(t)
	id := f.open(t, 7)
	f.store.Destroy()
	if _, err := f.store.Secret(id, owner); !errors.Is(err, ErrNoSession) {
		t.Errorf("session survived Destroy: %v", err)
	}
	wrapped, _ := transport.Wrap(f.key.PublicKey().Bytes(), make([]byte, transport.SecretSize), owner)
	if _, err := f.store.Open([]hpke.PrivateKey{f.key}, wrapped, owner, true, f.clock.Add(time.Hour)); !errors.Is(err, ErrNoSession) {
		t.Errorf("opened a session after Destroy: %v", err)
	}
}

func TestATwoKeySessionKeepsItsWholeSecret(t *testing.T) {
	store, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Destroy()
	pairs := []hpke.PrivateKey{newPair(t), newPair(t)}
	wrapped, secret, err := transport.NewHandoff(transport.PublicKeys(pairs), owner)
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.Open(pairs, wrapped, owner, true, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Secret(id, owner); err != nil || !bytes.Equal(got, secret) {
		t.Errorf("Secret = %d bytes, %v; want the 64 handed off", len(got), err)
	}
}

func newPair(t *testing.T) hpke.PrivateKey {
	t.Helper()
	key, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestSecureSecretIsASessionsUntilClose(t *testing.T) {
	f := newFixture(t)
	mine, other := f.open(t, 1), f.open(t, 2)
	guest := f.openAs(t, "guest@example.com", 3)
	secret := bytes.Repeat([]byte{9}, transport.SecureSecretSize)

	if _, err := f.store.SecureSecret(mine, owner); !errors.Is(err, ErrNoSecure) {
		t.Errorf("before the handoff: %v", err)
	}
	if err := f.store.SetSecure(guest, "guest@example.com", secret); err != nil {
		t.Errorf("a Guest's session: %v", err)
	}
	if err := f.store.SetSecure(mine, "someone@example.com", secret); err == nil {
		t.Error("another identity set the secret")
	}
	if err := f.store.SetSecure(mine, owner, secret); err != nil {
		t.Fatal(err)
	}
	if got, err := f.store.SecureSecret(mine, owner); err != nil || !bytes.Equal(got, secret) {
		t.Errorf("SecureSecret = %v", err)
	}
	if _, err := f.store.SecureSecret(other, owner); !errors.Is(err, ErrNoSecure) {
		t.Errorf("another session of the Owner's: %v", err)
	}

	f.store.CloseSecure()
	if _, err := f.store.SecureSecret(mine, owner); !errors.Is(err, ErrNoSecure) {
		t.Errorf("after CloseSecure: %v", err)
	}
	if !bytes.Equal(f.store.secureSlot(f.store.sessions[mine].slot), make([]byte, transport.SecureSecretSize)) {
		t.Error("CloseSecure left the secret in its slot")
	}

	f.store.SetSecure(mine, owner, secret)
	slot := f.store.sessions[mine].slot
	f.store.End(mine, owner)
	if !bytes.Equal(f.store.secureSlot(slot), make([]byte, transport.SecureSecretSize)) {
		t.Error("ending the session left its secure secret")
	}
}
