package vault

import (
	"context"
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/journal"
)

// SetOneCopy makes new files in a folder and below keep one copy, or not,
// and starts a repair pass at once (#627); only the Owner may.
func (vault *Vault) SetOneCopy(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body oneCopyBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if session.by != "" {
			return nil, ErrForbidden
		}
		if err := session.files.SetOneCopy(ctx, journal.EntryID(entry), body.OneCopy); err != nil {
			return nil, err
		}
		vault.urge()
		return nil, nil
	})
}

// SetOneCopyWhere chooses where a folder's new files go (#550, #573):
// first to the listed accounts Accounts ticks, "" for Telegram, or every
// one when none is, One copy files as Where says, journal.WhereOrder or
// journal.WhereSpread. Coded files need at least as many ticked as they
// have pieces. Owner only.
func (vault *Vault) SetOneCopyWhere(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body struct {
		Accounts []string `json:"accounts"`
		Where    string   `json:"where"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case body.Where != journal.WhereOrder && body.Where != journal.WhereSpread:
			return nil, ErrBadRequest
		case len(slices.Compact(slices.Sorted(slices.Values(body.Accounts)))) != len(body.Accounts):
			return nil, ErrBadRequest
		case open == nil || unlisted(open.Listed, body.Accounts):
			return nil, ErrNotFound
		case tooFew(session.files.SchemeIn(journal.EntryID(entry)), len(body.Accounts)):
			return nil, ErrRefused
		}
		return nil, session.files.SetOneCopyWhere(ctx, journal.EntryID(entry), body.Accounts, body.Where == journal.WhereSpread)
	})
}

func tooFew(scheme content.Scheme, ticked int) bool {
	return ticked > 0 && ticked < scheme.Data+scheme.Parity
}

func oneCopyRule(spread bool) string {
	if spread {
		return journal.WhereSpread
	}
	return journal.WhereOrder
}
