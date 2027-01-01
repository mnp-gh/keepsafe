package vault

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// Telegram, the drive's own, is removed by typing its name, only once it
// is drained, empty and holds no Journal; its channels are deleted, it is
// forgotten on the Gateway, and the drive opens again without it, as it
// does at the next Unlock (#545).
func TestRemovingTelegram(t *testing.T) {
	v := newVault(t)
	unlock := withTwoAccounts(t, v)
	telegram := v.newBackend(v.master).(reopenedBackend).Backend
	var removed atomic.Bool
	v.backendRemoved = removed.Load
	v.removeBackend = func() error { removed.Store(true); return nil }
	v.repairSettle = 10 * time.Millisecond
	unlock()
	b := v.browser(t)
	var answer removal
	remove := func(name string) error {
		answer = removal{}
		return b.call(t, "POST", "/backend/remove", map[string]string{"name": name}, func(r Request) ([]byte, error) { return v.RemoveBackend(t.Context(), r) }, &answer)
	}
	if err := remove("Telegram"); !errors.Is(err, ErrBackendHeld) {
		t.Fatalf("not drained: %v", err)
	}
	if err := b.call(t, "PUT", "/backend/draining", map[string]bool{"draining": true}, func(r Request) ([]byte, error) { return v.SetBackendDraining(t.Context(), r) }, nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "counted", func() bool { return v.Status().LessProtected != nil && !v.Status().Counting })
	if err := remove("Telegraph"); !errors.Is(err, ErrConflict) {
		t.Fatalf("the wrong name: %v", err)
	}
	if err := remove("telegram"); err != nil || answer.Unreached {
		t.Fatal(err, answer)
	}
	if !removed.Load() || len(telegram.Names()) != 0 {
		t.Errorf("forgotten %v, channels left %v", removed.Load(), telegram.Names())
	}
	eventually(t, "open without it", func() bool {
		status := v.Status()
		return status.Storage == "removed" && status.Index == "ready"
	})
	if state := telegramState(v); !state.Removed || state.State != "ok" || telegramTakes(v) {
		t.Errorf("Telegram after removal: %+v", state)
	}
	v.browser(t).mkdir(t, "root", "kept on the accounts")

	v.Lock()
	v.newBackend = func(keys.MasterKeys) storage.Backend {
		t.Error("Telegram connected after it was removed")
		return &storagetest.Backend{}
	}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ready", func() bool { return v.Status().Index == "ready" })
	b = v.browser(t)
	if err := remove("Telegram"); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing it again: %v", err)
	}
}

// A drive can start without Telegram, on its two Journal Accounts alone,
// and keeps what it holds across Unlocks (#545).
func TestADriveWithoutTelegram(t *testing.T) {
	v := newVault(t)
	unlock := withTwoAccounts(t, v)
	v.newBackend = func(keys.MasterKeys) storage.Backend {
		t.Error("Telegram connected on a drive without it")
		return &storagetest.Backend{}
	}
	v.backendRemoved = func() bool { return true }
	unlock()
	if state := telegramState(v); state.ID != "" || state.State != "" || telegramTakes(v) {
		t.Errorf("Telegram listed on a drive without it: %+v, takes pieces %v", state, telegramTakes(v))
	}
	v.browser(t).mkdir(t, "root", "Photos")
	if id, err := v.browser(t).makeCompartment(t, "Album", false); err != nil || id == "" {
		t.Fatalf("a Compartment: %q, %v", id, err)
	}
	v.Lock()
	unlock()
	if page := v.browser(t).list(t, "root", nil, 10); len(page.Entries) != 1 {
		t.Errorf("after the next Unlock: %+v", page.Entries)
	}
	if got := v.browser(t).compartments(t); len(got) != 1 {
		t.Errorf("Compartments after the next Unlock: %+v", got)
	}
}
