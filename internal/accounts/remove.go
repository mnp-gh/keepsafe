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
// its Obsignet folder, its Stores, or its channels. A Telegram account's
// sealed session goes too, even when the account can't be reached. The
// account counts as stopped from then on.
func (open *Open) DeleteAll(ctx context.Context, id string) error {
	listed, _ := open.find(id)
	pool, started := open.running()
	err := errors.New("accounts: not started")
	if pool != nil && slices.ContainsFunc(started, func(account config.Account) bool { return account.ID == id }) {
		err = pool.DeleteAll(ctx, id)
	}
	if listed.Type == "telegram" {
		err = errors.Join(err, open.runner.Secrets.Delete(id))
	}
	open.mu.Lock()
	open.started = slices.DeleteFunc(slices.Clone(open.started), func(account config.Account) bool { return account.ID == id })
	open.mu.Unlock()
	return err
}
