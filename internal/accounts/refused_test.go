package accounts

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"obsignet/internal/keys"
)

func stateOf(open *Open, id string) State {
	states := open.States()
	return states[slices.IndexFunc(states, func(state State) bool { return state.ID == id })]
}

// An account whose login is refused for too many tries isn't tried again
// for 30 min, nor at the next Unlock. Each refusal after doubles the wait,
// up to 6 h. Try now tries at once, and once it signs in it is ok and
// forgotten (#598).
func TestARefusedLoginWaits(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	now := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return now }
	tooMany := fmt.Errorf("rclone: operations/list: 429 Too many login retries: %w", ErrTooManyTries)
	sidecar.left = map[string]error{"b2-free": tooMany}
	open := runner.Start(t.Context(), key)
	if state := stateOf(open, "b2-free"); state.State != "refused" || !state.TooMany || !state.RetryAt.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("state %+v", state)
	}
	pool := sidecar.pool
	pool.addErr, sidecar.left = tooMany, nil

	now = now.Add(29 * time.Minute)
	if again := runner.Start(t.Context(), key); slices.ContainsFunc(sidecar.started, func(account Account) bool { return account.ID == "b2-free" }) || stateOf(again, "b2-free").State != "refused" {
		t.Errorf("started again while it waits: %+v", sidecar.started)
	}
	open.retryDue(t.Context())
	if len(pool.added) != 0 {
		t.Fatalf("tried after 29 min: %+v", pool.added)
	}
	for _, wait := range []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 6 * time.Hour} {
		now = stateOf(open, "b2-free").RetryAt
		tries := len(pool.added)
		open.retryDue(t.Context())
		if state := stateOf(open, "b2-free"); len(pool.added) != tries+1 || state.RetryAt.Sub(now) != wait {
			t.Errorf("tried %d times, then waits %v; want once more and %v", len(pool.added)-tries, state.RetryAt.Sub(now), wait)
		}
	}

	open.TryNow(t.Context(), "b2-free")
	if len(pool.added) != 6 {
		t.Errorf("Try now didn't try: %d", len(pool.added))
	}
	pool.addErr = nil
	open.TryNow(t.Context(), "b2-free")
	if state := stateOf(open, "b2-free"); state.State != "ok" || !state.RetryAt.IsZero() || open.Stores("content").Store("b2-free") == nil {
		t.Errorf("signed in again: %+v", state)
	}
	if !runner.waits["b2-free"].Until.IsZero() {
		t.Error("still remembered as refused")
	}
	open.TryNow(t.Context(), "b2-free")
	if len(pool.added) != 7 {
		t.Errorf("Try now on an account that isn't waiting tried: %d", len(pool.added))
	}
}

// A started account whose login is refused is skipped by the repair pass
// and by Refresh while it waits (#598).
func TestARefusedStartedAccountIsSkipped(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	now := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return now }
	open := runner.Start(t.Context(), key)
	sidecar.pool.roomErr = fmt.Errorf("rclone: operations/about: 401 Unauthorized: %w", ErrRefused)
	open.Refresh(t.Context())
	if state := stateOf(open, "gdrive"); state.State != "refused" || state.TooMany {
		t.Fatalf("state %+v", state)
	}
	if stores := open.Stores("content").All(); len(stores) != 0 || open.JournalStores("content")["gdrive"] != nil {
		t.Errorf("the repair pass still reaches it: %v", stores)
	}
	sidecar.pool.roomErr = nil
	now = now.Add(29 * time.Minute)
	open.Refresh(t.Context())
	if stateOf(open, "gdrive").State != "refused" {
		t.Error("tried again within 30 min")
	}
	now = now.Add(time.Minute)
	open.Refresh(t.Context())
	if stateOf(open, "gdrive").State != "ok" || len(open.Stores("content").All()) != 2 {
		t.Errorf("not back after 30 min: %+v", stateOf(open, "gdrive"))
	}
}

// A Start that starts none still says why each account was left out, so a
// refused one waits (#598).
func TestAStartThatStartsNoneLeavesEachOut(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	sidecar.fail = LeftOut{"b2-free": fmt.Errorf("429: %w", ErrTooManyTries), "gdrive": fmt.Errorf("it broke")}
	open := runner.Start(t.Context(), key)
	if b2, gdrive := stateOf(open, "b2-free"), stateOf(open, "gdrive"); b2.State != "refused" || gdrive.State != "error: it broke" {
		t.Errorf("states %+v, %+v", b2, gdrive)
	}
}

// A restart keeps a refused login's wait and the reading that signed in,
// sealed in the data folder, so it never costs a failed login (#598).
func TestARestartKeepsTheWaitAndTheReading(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	now := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return now }
	sidecar.left = map[string]error{"b2-free": fmt.Errorf("429: %w", ErrTooManyTries)}
	open := runner.Start(t.Context(), key)
	retryAt := stateOf(open, "b2-free").RetryAt
	sidecar.started[0].SignedIn(true)

	again := &fakeSidecar{}
	restarted := &Runner{Listed: runner.Listed, Secrets: runner.Secrets, Sidecar: again, now: runner.now}
	now = now.Add(10 * time.Minute)
	open = restarted.Start(t.Context(), key)
	if state := stateOf(open, "b2-free"); state.State != "refused" || !state.TooMany || !state.RetryAt.Equal(retryAt) {
		t.Errorf("after a restart: %+v", state)
	}
	if len(again.started) != 1 || again.started[0].ID != "gdrive" || !again.started[0].AsSaved {
		t.Errorf("started %+v", again.started)
	}
}
