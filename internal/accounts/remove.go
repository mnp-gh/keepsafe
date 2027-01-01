package accounts

import (
	"context"
	"errors"
	"slices"

	"obsignet/internal/config"
)

// Removed says whether account, "" for Telegram, is removed for good, as
// the drive's Journal records it (#363, #545).
func (open *Open) Removed(account string) bool { return open.isRemoved(account) }

// DeleteAll deletes everything of Obsignet's on a removed account (#545):
// its Obsignet folder, its Stores, or its channels. Its sealed secrets go
// too, such as a token or a Telegram session, even when the account can't
// be reached. The account counts as stopped from then on.
func (open *Open) DeleteAll(ctx context.Context, id string) error {
	pool, started := open.running()
	err := errors.New("accounts: not started")
	if pool != nil && slices.ContainsFunc(started, func(account config.Account) bool { return account.ID == id }) {
		err = pool.DeleteAll(ctx, id)
	}
	return errors.Join(err, open.Forget(id))
}

// Forget deletes a removed account's sealed secrets and stops it, leaving
// what it holds alone (#545): for a failing one, which DeleteAll couldn't
// reach.
func (open *Open) Forget(id string) error {
	err := open.runner.Secrets.Delete(id)
	open.mu.Lock()
	open.started = slices.DeleteFunc(slices.Clone(open.started), func(account config.Account) bool { return account.ID == id })
	open.mu.Unlock()
	return err
}
