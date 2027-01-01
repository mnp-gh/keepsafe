package vault

import (
	"context"
	"slices"

	"obsignet/internal/journal"
)

// SetOneCopy makes new files in a folder and below keep one copy, or not;
// only the Owner may.
func (vault *Vault) SetOneCopy(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body oneCopyBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if session.by != "" {
			return nil, ErrForbidden
		}
		return nil, session.files.SetOneCopy(ctx, journal.EntryID(entry), body.OneCopy)
	})
}

// SetOneCopyWhere chooses where a folder's One copy files go (#550): to
// the listed accounts Accounts ticks, "" for Telegram, or every one when
// none is, as Where says, journal.WhereOrder or journal.WhereSpread.
// Owner only.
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
		}
		return nil, session.files.SetOneCopyWhere(ctx, journal.EntryID(entry), body.Accounts, body.Where == journal.WhereSpread)
	})
}

func oneCopyRule(spread bool) string {
	if spread {
		return journal.WhereSpread
	}
	return journal.WhereOrder
}
