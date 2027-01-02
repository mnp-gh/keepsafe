package files

import (
	"context"
	"sync"
	"time"
)

const (
	paceStart  = 2
	paceStep   = 10 * time.Second
	paceHold   = 5 * time.Minute
	paceFaster = 1.1
)

// Pace is how many moves may use each account at once, shared by the drive
// and every Compartment (#623): it goes up one at a time while that makes
// the account faster, and halves when the account asks to slow down or
// times out (#639).
type Pace struct {
	slowDowns func() map[string]int

	mu       sync.Mutex
	accounts map[string]*paced
	heard    map[string]int
	changed  chan struct{}
}

// NewPace starts every account at 2 moves. slowDowns, if set, says how
// often each account has asked to slow down or timed out so far.
func NewPace(slowDowns func() map[string]int) *Pace {
	pace := &Pace{slowDowns: slowDowns, accounts: map[string]*paced{}, changed: make(chan struct{})}
	if slowDowns != nil {
		pace.heard = slowDowns()
	}
	return pace
}

type paced struct {
	limit, using int
	full, raised bool
	before       float64
	heldUntil    time.Time
	slowedAt     time.Time
	step         *step
}

type step struct {
	began             time.Time
	started, finished int
	bytes             int64
	took              time.Duration
}

func (pace *Pace) enter(ctx context.Context, uses map[string]int64, hold func(context.Context) (free func(), err error)) (leave func(moved bool), err error) {
	if err := wait(ctx, func() <-chan struct{} { return pace.full(uses) }); err != nil {
		return nil, err
	}
	free, err := hold(ctx)
	if err != nil {
		return nil, err
	}
	var left func(moved bool)
	if err := wait(ctx, func() (changed <-chan struct{}) {
		left, changed = pace.tryEnter(uses)
		return changed
	}); err != nil {
		free()
		return nil, err
	}
	return func(moved bool) {
		free()
		left(moved)
	}, nil
}

func wait(ctx context.Context, blocked func() (changed <-chan struct{})) error {
	for {
		changed := blocked()
		if changed == nil {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (pace *Pace) full(uses map[string]int64) (changed <-chan struct{}) {
	pace.mu.Lock()
	defer pace.mu.Unlock()
	return pace.fullAt(uses, time.Now())
}

func (pace *Pace) fullAt(uses map[string]int64, now time.Time) (changed <-chan struct{}) {
	pace.heed(now)
	full := false
	for id := range uses {
		if account := pace.account(id, now); account.using >= account.limit {
			account.full, full = true, true
		}
	}
	if full {
		return pace.changed
	}
	return nil
}

func (pace *Pace) tryEnter(uses map[string]int64) (leave func(moved bool), changed <-chan struct{}) {
	pace.mu.Lock()
	defer pace.mu.Unlock()
	now := time.Now()
	if changed := pace.fullAt(uses, now); changed != nil {
		return nil, changed
	}
	steps := map[string]*step{}
	for id := range uses {
		steps[id] = pace.accounts[id].start(now)
	}
	return func(moved bool) { pace.left(uses, steps, now, moved) }, nil
}

func (pace *Pace) left(uses map[string]int64, steps map[string]*step, began time.Time, moved bool) {
	pace.mu.Lock()
	defer pace.mu.Unlock()
	now := time.Now()
	for id, bytes := range uses {
		account := pace.accounts[id]
		account.using--
		if in := steps[id]; in != nil {
			in.finished++
			if moved {
				in.bytes += bytes
			}
			in.took += now.Sub(began)
		}
	}
	pace.heed(now)
	for id := range uses {
		pace.accounts[id].judge(now)
	}
	close(pace.changed)
	pace.changed = make(chan struct{})
}

func (pace *Pace) account(id string, now time.Time) *paced {
	account := pace.accounts[id]
	if account == nil {
		account = &paced{limit: paceStart, step: &step{began: now}}
		pace.accounts[id] = account
	}
	return account
}

func (pace *Pace) heed(now time.Time) {
	if pace.slowDowns == nil {
		return
	}
	asked := pace.slowDowns()
	for id, count := range asked {
		if count > pace.heard[id] {
			pace.account(id, now).slow(now)
		}
	}
	pace.heard = asked
}

func (account *paced) start(now time.Time) *step {
	account.using++
	if account.step.started == 0 {
		account.step.began = now
	}
	if account.step.closed(account.limit, now) {
		return nil
	}
	account.step.started++
	return account.step
}

func (step *step) closed(limit int, now time.Time) bool {
	return step.started >= limit && now.Sub(step.began) >= paceStep
}

func (account *paced) judge(now time.Time) {
	in := account.step
	if !in.closed(account.limit, now) || in.finished < in.started {
		return
	}
	speed := float64(account.limit) * float64(in.bytes) / max(in.took, time.Millisecond).Seconds()
	switch {
	case account.raised && account.full && (in.bytes == 0 || speed < account.before*paceFaster):
		account.limit--
		account.raised, account.heldUntil = false, now.Add(paceHold)
	case account.full && in.bytes > 0 && !now.Before(account.heldUntil):
		account.before, account.raised = speed, true
		account.limit++
	}
	account.full, account.step = false, &step{began: now}
}

func (account *paced) slow(now time.Time) {
	if now.Sub(account.slowedAt) >= paceStep {
		account.limit, account.slowedAt = max(account.limit/2, 1), now
	}
	account.raised, account.full = false, false
	account.heldUntil, account.step = now.Add(paceHold), &step{began: now}
}
