package vault

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

type refusingCreate struct {
	reopenedBackend
	refuse *atomic.Bool
}

func (backend refusingCreate) Create(ctx context.Context, title string) (storage.StoreInfo, storage.Store, error) {
	if backend.refuse.Load() {
		return storage.StoreInfo{}, nil, errors.New("no new channels today")
	}
	return backend.reopenedBackend.Create(ctx, title)
}

func compartmentOnTwoAccounts(t *testing.T, v *testVault, refuse *atomic.Bool) (id string, choose func(accounts ...string)) {
	t.Helper()
	unlock := withTwoAccounts(t, v)
	made := v.newBackend
	v.newBackend = func(key keys.MasterKeys) storage.Backend {
		return refusingCreate{made(key).(reopenedBackend), refuse}
	}
	unlock()
	id = shareWith(t, v, "Album", "guest@example.com")
	c := v.browser(t)
	c.in = id
	return id, func(accounts ...string) {
		t.Helper()
		if err := c.call(t, "PUT", "/settings", map[string]any{"accounts": accounts}, func(r Request) ([]byte, error) { return v.SetSettings(t.Context(), r) }, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func (v *testVault) journalMove(id string) *Movement {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, each := range v.current().movements(nil, time.Now()) {
		if each.Kind == journalMove && each.Space == id {
			return &each
		}
	}
	return nil
}

// Saving a Compartment's accounts doesn't wait for its Journal, which moves
// in the background and is a row in Moving now only until it has (#608).
func TestSavingAccountsDoesNotWaitForTheJournal(t *testing.T) {
	v := newVault(t)
	id, choose := compartmentOnTwoAccounts(t, v, &atomic.Bool{})
	v.placingMu.Lock()
	choose("jb", placement.Overflow)
	before := v.space(id).JournalOn()
	v.placingMu.Unlock()
	if !slices.Equal(before, []string{"ja", "jb"}) {
		t.Errorf("moved while held back: %v", before)
	}
	eventually(t, "its Journal moved", func() bool {
		return slices.Equal(v.space(id).JournalOn(), []string{"jb", ""}) && v.journalMove(id) == nil
	})
}

// A Journal that can't move says why in Moving now and is tried again
// without another save (#608).
func TestAStuckJournalSaysWhyAndIsTriedAgain(t *testing.T) {
	v := newVault(t)
	v.stuckFirst = 20 * time.Millisecond
	refuse := &atomic.Bool{}
	id, choose := compartmentOnTwoAccounts(t, v, refuse)
	refuse.Store(true)
	choose("jb", placement.Overflow)
	eventually(t, "stuck", func() bool {
		moving := v.journalMove(id)
		return moving != nil && moving.Stuck == "no new channels today" && !moving.Working &&
			slices.Equal(moving.From, []string{"ja", "jb"}) && slices.Equal(moving.To, []string{"jb", ""})
	})
	refuse.Store(false)
	eventually(t, "moved on a retry", func() bool {
		return slices.Equal(v.space(id).JournalOn(), []string{"jb", ""}) && v.journalMove(id) == nil
	})
}

// A Journal move that gets no further, here because an account it goes to
// refuses every write, is given up and says so, and goes through once the
// account takes writes again (#608).
func TestAStalledJournalMoveIsGivenUp(t *testing.T) {
	v := newVault(t)
	v.stuckFirst, v.journalStall = 20*time.Millisecond, 200*time.Millisecond
	id, choose := compartmentOnTwoAccounts(t, v, &atomic.Bool{})
	sidecar := v.accountsRunner.Sidecar.(*sidecarForTest)
	refuse := func(on bool) {
		sidecar.mu.Lock()
		defer sidecar.mu.Unlock()
		sidecar.refusing = ""
		if on {
			sidecar.refusing = "jb"
		}
	}
	v.placingMu.Lock()
	choose("jb", placement.Overflow)
	refuse(true)
	v.placingMu.Unlock()
	eventually(t, "given up", func() bool {
		moving := v.journalMove(id)
		return moving != nil && moving.Stuck == "no progress for 5 min: jb refuses"
	})
	if on := v.space(id).JournalOn(); !slices.Equal(on, []string{"ja", "jb"}) {
		t.Errorf("given up, yet on %v", on)
	}
	refuse(false)
	eventually(t, "moved once jb takes writes", func() bool {
		return slices.Equal(v.space(id).JournalOn(), []string{"jb", ""}) && v.journalMove(id) == nil
	})
}

// Moving now says how much of a Journal is copied while it moves (#657).
func TestAMovingJournalSaysHowFarItIs(t *testing.T) {
	v := newVault(t)
	id, choose := compartmentOnTwoAccounts(t, v, &atomic.Bool{})
	sidecar := v.accountsRunner.Sidecar.(*sidecarForTest)
	refuse := func(account string) {
		sidecar.mu.Lock()
		defer sidecar.mu.Unlock()
		sidecar.refusing = account
	}
	v.placingMu.Lock()
	choose("jb", placement.Overflow)
	refuse("jb")
	v.placingMu.Unlock()
	eventually(t, "counted", func() bool {
		moving := v.journalMove(id)
		return moving != nil && moving.Working && moving.Done == 0 && moving.Total > 0
	})
	refuse("")
	eventually(t, "moved", func() bool {
		return slices.Equal(v.space(id).JournalOn(), []string{"jb", ""}) && v.journalMove(id) == nil
	})
}

// Once all of a Journal is copied it stays so: the last few records that
// follow while it is checked don't start the count again (#657).
func TestACopiedJournalStaysCopied(t *testing.T) {
	moving := &Movement{}
	for _, each := range [][4]int{{0, 3, 0, 3}, {2, 3, 2, 3}, {3, 3, 3, 3}, {0, 1, 3, 3}} {
		if moving.copied(each[0], each[1]); moving.Done != each[2] || moving.Total != each[3] {
			t.Errorf("after %d of %d: %d of %d", each[0], each[1], moving.Done, moving.Total)
		}
	}
}
