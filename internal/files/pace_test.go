package files

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

type paceRun struct {
	pace  *Pace
	asked map[string]int
}

func unheld(context.Context) (func(), error) { return func() {}, nil }

func newPaceRun() *paceRun {
	run := &paceRun{asked: map[string]int{}}
	run.pace = NewPace(func() map[string]int {
		counts := map[string]int{}
		for id, count := range run.asked {
			counts[id] = count
		}
		return counts
	})
	return run
}

func (run *paceRun) keep(t *testing.T, account string, lasts time.Duration, took func(limit int) time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), lasts)
	defer cancel()
	for {
		leave, err := run.pace.enter(ctx, map[string]int64{account: 1 << 20}, unheld)
		if err != nil {
			break
		}
		wait := took(run.limit(account))
		go func() {
			time.Sleep(wait)
			leave(true)
		}()
	}
	time.Sleep(time.Minute)
	synctest.Wait()
}

func (run *paceRun) limit(account string) int {
	run.pace.mu.Lock()
	defer run.pace.mu.Unlock()
	if run.pace.accounts[account] == nil {
		return 0
	}
	return run.pace.accounts[account].limit
}

func (run *paceRun) set(account string, limit int) {
	run.pace.mu.Lock()
	defer run.pace.mu.Unlock()
	run.pace.account(account, time.Now()).limit = limit
}

// An account that keeps getting faster is given more moves with no highest;
// one that doesn't goes back to where it was fastest (#623).
func TestPaceFollowsTheSpeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newPaceRun()
		run.keep(t, "fast", 2*time.Minute, func(int) time.Duration { return time.Second })
		if got := run.limit("fast"); got < 8 {
			t.Errorf("an account with speed to spare is at %d", got)
		}
		shared := func(limit int) time.Duration { return time.Duration(max(limit, 4)) * 250 * time.Millisecond }
		run.keep(t, "full", 4*time.Minute, shared)
		if got := run.limit("full"); got != 4 {
			t.Errorf("an account as fast as it gets at 4 is at %d", got)
		}
		if got := run.limit("fast"); got < 8 {
			t.Errorf("another account's speed moved it to %d", got)
		}
	})
}

// Too few moves to fill an account say nothing of its speed.
func TestPaceStaysWithTooFewMoves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newPaceRun()
		for range 60 {
			leave, err := run.pace.enter(t.Context(), map[string]int64{"a": 1}, unheld)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second)
			leave(true)
		}
		if got := run.limit("a"); got != paceStart {
			t.Errorf("one move at a time took it to %d", got)
		}
	})
}

// Asked to slow down, an account halves at once, is left there 5 minutes,
// never goes below 1, and slows no other. Answers that come together are
// one request.
func TestPaceSlowsDownWhenAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newPaceRun()
		run.set("a", 8)
		run.set("b", 8)
		quick := func(int) time.Duration { return time.Second }
		heed := func() {
			leave, err := run.pace.enter(t.Context(), map[string]int64{"b": 1}, unheld)
			if err != nil {
				t.Fatal(err)
			}
			leave(true)
		}
		run.asked["a"]++
		heed()
		run.asked["a"] += 2
		heed()
		if a, b := run.limit("a"), run.limit("b"); a != 4 || b != 8 {
			t.Errorf("after one burst: a at %d, b at %d", a, b)
		}
		run.keep(t, "a", 3*time.Minute, quick)
		if got := run.limit("a"); got != 4 {
			t.Errorf("raised to %d before 5 minutes", got)
		}
		run.keep(t, "a", 2*time.Minute, quick)
		if got := run.limit("a"); got <= 4 {
			t.Errorf("still at %d after 5 minutes", got)
		}
		run.set("a", 1)
		run.asked["a"]++
		heed()
		if got := run.limit("a"); got != 1 {
			t.Errorf("down to %d", got)
		}
	})
}

// A slow account holds back only the moves that use it.
func TestPaceHoldsBackOnlyItsAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pace := NewPace(nil)
		slow := map[string]int64{"slow": 1, "fast": 1}
		for range paceStart {
			if _, err := pace.enter(t.Context(), map[string]int64{"slow": 1}, unheld); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if _, err := pace.enter(ctx, slow, unheld); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("onto a full account: %v", err)
		}
		if _, err := pace.enter(t.Context(), map[string]int64{"fast": 1}, unheld); err != nil {
			t.Error(err)
		}
	})
}

// Failed moves are no speed, however many fail at once, so an account where
// every move fails is given no more of them; once they succeed it is (#639).
func TestPaceDoesntCountFailedMoves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newPaceRun()
		failing := func(lasts time.Duration, timesOut bool) {
			ctx, cancel := context.WithTimeout(t.Context(), lasts)
			defer cancel()
			for {
				leave, err := run.pace.enter(ctx, map[string]int64{"a": 1 << 20}, unheld)
				if err != nil {
					break
				}
				go func() {
					time.Sleep(time.Minute)
					if timesOut {
						run.pace.mu.Lock()
						run.asked["a"]++
						run.pace.mu.Unlock()
					}
					leave(false)
				}()
			}
			time.Sleep(time.Minute)
			synctest.Wait()
		}
		failing(40*time.Minute, false)
		if got := run.limit("a"); got != paceStart {
			t.Errorf("failures alone took it to %d", got)
		}
		run.set("a", 8)
		failing(20*time.Minute, true)
		if got := run.limit("a"); got != 1 {
			t.Errorf("timeouts left it at %d", got)
		}
		run.keep(t, "a", 10*time.Minute, func(int) time.Duration { return time.Second })
		if got := run.limit("a"); got <= 1 {
			t.Errorf("still at %d once moves succeed", got)
		}
	})
}

// A move waiting for memory keeps no others off its accounts, and its wait
// isn't taken for a slow account (#652).
func TestWaitingForMemoryTakesNoSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pace, memory := NewPace(nil), NewMemory()
		uses := map[string]int64{"a": 1}
		free, err := memory.hold(t.Context(), chunkMemory, chunkMemory)
		if err != nil {
			t.Fatal(err)
		}
		large := func(ctx context.Context) (func(), error) { return memory.hold(ctx, chunkMemory, chunkMemory) }
		for range paceStart {
			go func() {
				leave, err := pace.enter(t.Context(), uses, large)
				if err != nil {
					t.Error(err)
					return
				}
				leave(true)
			}()
		}
		time.Sleep(time.Hour)
		for range paceStart {
			leave, changed := pace.tryEnter(uses)
			if changed != nil {
				t.Fatal("moves waiting for memory hold the account")
			}
			defer leave(true)
		}
		pace.accounts["a"].limit = 9
		free()
		synctest.Wait()
		if took := pace.accounts["a"].step.took; took != 0 {
			t.Errorf("the wait for memory counted as %v of moving", took)
		}
		if !memory.large.TryAcquire(chunkMemory) {
			t.Error("the moves kept their memory")
		}
	})
}
