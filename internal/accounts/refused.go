package accounts

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"obsignet/internal/config"
)

// ErrRefused means the service refused an account's saved login (#598):
// the account waits before it is tried again, so a wrong or locked-out
// login isn't tried over and over.
var ErrRefused = errors.New("accounts: the service refused the login")

// ErrTooManyTries means the service refused the login because it was tried
// too often. It is also ErrRefused.
var ErrTooManyTries = fmt.Errorf("%w: too many tries", ErrRefused)

// FirstWait is how long an account whose login is refused waits before it
// is tried again. Each refusal after doubles the wait, up to LongestWait.
const (
	FirstWait   = 30 * time.Minute
	LongestWait = 6 * time.Hour
)

// LeftOut is why a Sidecar left each account out, by account ID, as the
// error of a Start that started none.
type LeftOut map[string]error

func (left LeftOut) Error() string { return errors.Join(left.Unwrap()...).Error() }

// Unwrap is why each account was left out, by account ID in order.
func (left LeftOut) Unwrap() []error {
	var failed []error
	for _, id := range slices.Sorted(maps.Keys(left)) {
		failed = append(failed, left[id])
	}
	return failed
}

func leftFor(err error, id string) error {
	var left LeftOut
	if errors.As(err, &left) && left[id] != nil {
		return left[id]
	}
	return err
}

type wait struct {
	until   time.Time
	next    time.Duration
	tooMany bool
}

func (runner *Runner) clock() time.Time {
	if runner.now != nil {
		return runner.now()
	}
	return time.Now()
}

func (runner *Runner) refused(id string, err error) wait {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.waits == nil {
		runner.waits = map[string]wait{}
	}
	each := runner.waits[id]
	if each.next == 0 {
		each.next = FirstWait
	}
	each.until, each.tooMany = runner.clock().Add(each.next), errors.Is(err, ErrTooManyTries)
	each.next = min(2*each.next, LongestWait)
	runner.waits[id] = each
	return each
}

func (runner *Runner) signedIn(id string) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	delete(runner.waits, id)
}

func (runner *Runner) waiting(id string) (wait, bool) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	each, ok := runner.waits[id]
	return each, ok && runner.clock().Before(each.until)
}

func (runner *Runner) due(id string) bool {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	each, ok := runner.waits[id]
	return ok && !runner.clock().Before(each.until)
}

func (runner *Runner) hurry(id string) bool {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	each, ok := runner.waits[id]
	if ok {
		each.until = runner.clock()
		runner.waits[id] = each
	}
	return ok
}

func waitingState(each wait) func(*State) {
	return func(state *State) {
		state.State, state.RetryAt, state.TooMany = "refused", each.until, each.tooMany
	}
}

func (open *Open) leave(id string, err error) {
	if errors.Is(err, ErrRefused) {
		open.set(id, waitingState(open.runner.refused(id, err)))
		return
	}
	open.set(id, func(state *State) { state.State = "error: " + err.Error() })
}

// TryNow tries an account whose login was refused again at once, instead
// of when its wait is over (#598). An account not waiting is left as it is.
func (open *Open) TryNow(ctx context.Context, id string) {
	listed, ok := open.find(id)
	if !ok || !open.runner.hurry(id) {
		return
	}
	open.retry(ctx, listed)
}

func (open *Open) retryDue(ctx context.Context) {
	open.mu.Lock()
	listed := slices.Clone(open.listed)
	open.mu.Unlock()
	for _, account := range listed {
		if open.runner.due(account.ID) {
			open.retry(ctx, account)
		}
	}
}

func (open *Open) retry(ctx context.Context, listed config.Account) {
	pool, started := open.running()
	if slices.ContainsFunc(started, func(account config.Account) bool { return account.ID == listed.ID }) {
		open.refresh(ctx, pool, listed)
		return
	}
	open.adding.Lock()
	defer open.adding.Unlock()
	secrets, err := open.runner.Secrets.Read(listed.ID, open.backendKeys(listed.ID))
	if err != nil {
		open.runner.signedIn(listed.ID)
		open.leave(listed.ID, err)
		return
	}
	pool, err = open.launch(ctx, withSecrets(listed, secrets))
	if err = leftFor(err, listed.ID); err != nil {
		if !errors.Is(err, ErrRefused) {
			open.runner.signedIn(listed.ID)
		}
		open.leave(listed.ID, err)
		return
	}
	open.mu.Lock()
	open.pool, open.started = pool, append(slices.Clone(open.started), listed)
	open.mu.Unlock()
	open.refresh(ctx, pool, listed)
}

func withSecrets(listed config.Account, secrets map[string]string) Account {
	options := maps.Clone(listed.Options)
	if options == nil {
		options = map[string]string{}
	}
	maps.Copy(options, secrets)
	return Account{ID: listed.ID, Type: listed.Type, Options: options}
}

func (open *Open) launch(ctx context.Context, account Account) (Pool, error) {
	pool, _ := open.running()
	if pool != nil {
		return pool, pool.Add(ctx, account)
	}
	return open.runner.Sidecar.Start(ctx, []Account{account})
}
