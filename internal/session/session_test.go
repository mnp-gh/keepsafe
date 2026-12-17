package session

import (
	"bytes"
	"crypto/hpke"
	"errors"
	"testing"
	"time"

	"keepsafe/internal/transport"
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

// open opens a session the way a browser does, with secret filled with fill.
func (f *fixture) open(t *testing.T, fill byte) string {
	t.Helper()
	wrapped, err := transport.Wrap(f.key.PublicKey().Bytes(), bytes.Repeat([]byte{fill}, transport.SecretSize), owner)
	if err != nil {
		t.Fatal(err)
	}
	id, err := f.store.Open(f.key, wrapped, owner, f.clock.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return id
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
	if _, err := f.store.Open(f.key, wrapped, owner, f.clock.Add(time.Hour)); err == nil {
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
	if !bytes.Equal(f.store.page.Bytes(), make([]byte, Capacity*transport.SecretSize)) {
		t.Error("ended session's secret left in the page")
	}
}

func TestAFullStoreEvictsTheLeastRecentlyUsed(t *testing.T) {
	f := newFixture(t)
	ids := make([]string, Capacity)
	for i := range ids {
		ids[i] = f.open(t, byte(i))
		f.clock = f.clock.Add(time.Second)
	}
	f.store.Secret(ids[0], owner) // the oldest is used again, so the second oldest goes

	newest := f.open(t, 200)
	if _, err := f.store.Secret(ids[1], owner); !errors.Is(err, ErrNoSession) {
		t.Error("least recently used session kept")
	}
	for _, id := range []string{ids[0], ids[2], newest} {
		if _, err := f.store.Secret(id, owner); err != nil {
			t.Errorf("session %s evicted: %v", id, err)
		}
	}
	if secret, _ := f.store.Secret(newest, owner); secret[0] != 200 {
		t.Error("new session's secret not in its slot")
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
	if _, err := f.store.Open(f.key, wrapped, owner, f.clock.Add(time.Hour)); !errors.Is(err, ErrNoSession) {
		t.Errorf("opened a session after Destroy: %v", err)
	}
}
