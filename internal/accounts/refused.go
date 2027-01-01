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

func waitingState(each login) func(*State) {
	return func(state *State) {
		state.State, state.RetryAt, state.TooMany = "refused", each.Until, each.TooMany
	}
}

func (open *Open) leave(id string, err error) {
	if errors.Is(err, ErrRefused) {
		each := open.runner.refused(id, err)
		open.keepLogins()
		open.set(id, waitingState(each))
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
		open.signedIn(listed.ID)
		open.leave(listed.ID, err)
		return
	}
	pool, err = open.launch(ctx, open.withSecrets(listed, secrets))
	if err = leftFor(err, listed.ID); err != nil {
		if !errors.Is(err, ErrRefused) {
			open.signedIn(listed.ID)
		}
		open.leave(listed.ID, err)
		return
	}
	open.mu.Lock()
	open.pool, open.started = pool, append(slices.Clone(open.started), listed)
	open.mu.Unlock()
	open.refresh(ctx, pool, listed)
}

func (open *Open) withSecrets(listed config.Account, secrets map[string]string) Account {
	options := maps.Clone(listed.Options)
	if options == nil {
		options = map[string]string{}
	}
	maps.Copy(options, secrets)
	return Account{ID: listed.ID, Type: listed.Type, Options: options, AsSaved: open.runner.asSaved(listed.ID), SignedIn: func(asSaved bool) {
		if open.runner.read(listed.ID, asSaved) {
			open.keepLogins()
		}
	}}
}

func (open *Open) launch(ctx context.Context, account Account) (Pool, error) {
	pool, _ := open.running()
	if pool != nil {
		return pool, pool.Add(ctx, account)
	}
	return open.runner.Sidecar.Start(ctx, []Account{account})
}
