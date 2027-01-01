package accounts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"obsignet/internal/config"
	"obsignet/internal/keys"
)

// ErrNoPassword means an account doesn't sign in with a password, such as
// one that signs in with a token.
var ErrNoPassword = errors.New("accounts: this account has no password")

const passwordSecret = "password"

// ChangePassword changes a password account's password (#601). The service
// is tried with it first, as when adding: a password it refuses is ErrLogin,
// and too many tries is ErrTooManyTries; neither saves anything, nor changes
// the account's wait. Once it signs in, the password is sealed in place of
// the old one and the account starts with it at once: its wait after a
// refused login is cleared, and the reading that last signed in is
// forgotten, as the new password is as typed.
func (open *Open) ChangePassword(ctx context.Context, key keys.MasterKeys, id, password string) error {
	listed, ok := open.find(id)
	if !ok || !slices.Contains(listed.Secrets, passwordSecret) {
		return ErrNoPassword
	}
	secrets := map[string]string{passwordSecret: password}
	if err := open.Check(ctx, listed, secrets); err != nil {
		if errors.Is(err, ErrTooManyTries) {
			return err
		}
		return fmt.Errorf("%w: %v", ErrLogin, err)
	}
	open.adding.Lock()
	defer open.adding.Unlock()
	backendKeys := key.BackendKeys(BackendName(id))
	if err := open.runner.Secrets.Save(id, backendKeys, secrets); err != nil {
		return err
	}
	open.runner.forget(id)
	open.keepLogins()
	open.mu.Lock()
	open.keys[id] = backendKeys
	pool := open.pool
	started := slices.ContainsFunc(open.started, func(account config.Account) bool { return account.ID == id })
	open.mu.Unlock()
	open.set(id, func(state *State) { state.State, state.RetryAt, state.TooMany = "starting", time.Time{}, false })
	account := open.withSecrets(listed, secrets)
	var err error
	if started {
		err = pool.Renew(ctx, account)
	} else {
		pool, err = open.launch(ctx, account)
		err = leftFor(err, id)
	}
	if err != nil {
		open.leave(id, err)
		return fmt.Errorf("saved, but it couldn't start: %w", err)
	}
	if !started {
		open.mu.Lock()
		open.pool, open.started = pool, append(slices.Clone(open.started), listed)
		open.mu.Unlock()
	}
	open.refresh(ctx, pool, listed)
	return nil
}
