package vault

import (
	"context"
	"slices"

	"obsignet/internal/accounts"
	"obsignet/internal/placement"
)

// SetArchive chooses the drive's archive account, or none, for the Owner,
// from the drive: the drive's Journal records it (#546). It takes no new
// pieces, and the repair pass moves off what it holds. A Journal Account
// can't be the archive.
func (vault *Vault) SetArchive(ctx context.Context, request Request) ([]byte, error) {
	var body struct {
		Account *string `json:"account"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case open == nil || body.Account != nil && *body.Account != placement.Overflow && !open.Listed(*body.Account):
			return nil, ErrNotFound
		case body.Account != nil && slices.ContainsFunc(open.States(), func(state accounts.State) bool { return state.ID == *body.Account && state.Journal }):
			return nil, ErrRefused
		}
		account := ""
		if body.Account != nil {
			account = *body.Account
		}
		if err := session.files.SetArchive(ctx, account, body.Account != nil); err != nil {
			return nil, err
		}
		open.SetArchive(session.files.Archive())
		return nil, nil
	})
}
