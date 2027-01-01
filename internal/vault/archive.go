package vault

import (
	"context"
	"slices"

	"obsignet/internal/accounts"
	"obsignet/internal/files"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
)

// SetArchive chooses the drive's archive account, or none, for the Owner,
// from the drive: the drive's Journal records it (#546). It takes no new
// pieces, and the repair pass moves off what it holds. A Journal Account
// can't be the archive, and the drive can't be left without one while the
// Mirror goes there.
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
		case body.Account == nil && session.files.MirrorToArchive():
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

// SetMirrorTarget sends the drive's Mirror to its archive account, or back
// to the bucket config.json names, for the Owner, from the drive: the
// drive's Journal records it (#546). Only a drive with an archive account
// can send it there.
func (vault *Vault) SetMirrorTarget(ctx context.Context, request Request) ([]byte, error) {
	var body struct {
		Archive bool `json:"archive"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		_, archiving := session.files.Archive()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case body.Archive && !archiving:
			return nil, ErrRefused
		case body.Archive == session.files.MirrorToArchive():
			return nil, nil
		}
		return nil, session.files.SetMirrorTarget(ctx, body.Archive)
	})
}

// SetColdTier sets the drive's cold tier period (#548), for the Owner,
// once the drive has an archive account: 3, 6 or 12 months, or 0 to turn
// it off, then leaving the cold files cold with leave_cold or moving them
// back.
func (vault *Vault) SetColdTier(ctx context.Context, request Request) ([]byte, error) {
	var body struct {
		Months int  `json:"months"`
		Leave  bool `json:"leave_cold"`
	}
	return vault.folderChoice(request, &body, func(session opened) error {
		if !slices.Contains(files.ColdPeriods, body.Months) {
			return ErrBadRequest
		}
		return session.files.SetColdTier(ctx, body.Months, body.Leave)
	})
}

// SetNeverCold keeps a folder's files, in it and below, from going cold,
// or not (#548), for the Owner, in the drive while the cold tier is on.
func (vault *Vault) SetNeverCold(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body struct {
		NeverCold bool `json:"never_cold"`
	}
	return vault.folderChoice(request, &body, func(session opened) error {
		if session.files.ColdMonths() == 0 {
			return ErrRefused
		}
		return session.files.SetNeverCold(ctx, journal.EntryID(entry), body.NeverCold)
	})
}

// SetArchived makes a folder's files, in it and below, archived or not
// (#547), for the Owner, in the drive once it has an archive account.
// Turning it off with leave_archived keeps the files archived now where
// they are; without it they move back onto the other accounts.
func (vault *Vault) SetArchived(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body struct {
		Archive bool `json:"archive"`
		Leave   bool `json:"leave_archived"`
	}
	return vault.folderChoice(request, &body, func(session opened) error {
		return session.files.SetArchived(ctx, journal.EntryID(entry), body.Archive, body.Leave)
	})
}

func (vault *Vault) folderChoice(request Request, body any, do func(opened) error) ([]byte, error) {
	return vault.respond(request, body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		_, chosen := session.files.Archive()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment || !chosen || open == nil:
			return nil, ErrRefused
		}
		if err := do(session); err != nil {
			return nil, err
		}
		open.Nudge()
		return nil, nil
	})
}
