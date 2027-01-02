package vault

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/name"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

// ErrJournalAccount means an account that keeps the drive's Journal can't be
// removed until the Journal is no longer kept there (#363, #554).
var ErrJournalAccount = errors.New("vault: an account can't be removed while it keeps the drive's Journal")

// ErrAccountHeld means an account, Telegram too, can't be removed yet: only
// once it is drained and empty, and, for Telegram, holds no Journal (#545).
// It is wrapped with why.
var ErrAccountHeld = errors.New("vault: an account can be removed only once it is drained and empty")

const deleteWithin = time.Minute

type removal struct {
	Unreached bool `json:"unreached,omitempty"`
}

// RemoveAccount removes a Storage Account for good (#363), for the Owner,
// from the drive: the drive's Journal records it, the repair pass rebuilds
// elsewhere what it held, and Obsignet's data on it is deleted, with its
// sealed secrets (#545). A working account is removed only once drained and
// empty. A failing one is removed without, confirmed by its name as typed,
// as Shred is, and what it holds is left alone; the answer says so, as it
// does for one that can't be reached to delete.
func (vault *Vault) RemoveAccount(ctx context.Context, request Request, account string) ([]byte, error) {
	var body struct {
		Name string `json:"name"`
	}
	var in any
	if len(request.Body) > 0 {
		in = &body
	}
	return vault.respond(request, in, func(session opened) (any, error) {
		vault.mu.Lock()
		u := vault.current()
		open, held, journals := u.accounts, u.accountHeld(account), u.compartmentJournalOn(account)
		vault.mu.Unlock()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case open == nil || !open.InConfig(account):
			return nil, ErrNotFound
		case !open.Listed(account):
			return removal{}, nil
		}
		failing, err := refuseRemoving(open.States(), account, cmp(session.files.Names()[account], account), body.Name, held)
		if err != nil {
			return nil, err
		}
		if journals == nil {
			journals = journalsGone(ctx, open, account)
		}
		if journals != nil {
			return nil, journals
		}
		if err := session.files.RemoveAccount(ctx, account); err != nil {
			return nil, err
		}
		vault.setRemoved(open, session.files.Removed())
		if failing {
			return removal{Unreached: true}, open.Forget(account)
		}
		ctx, cancel := context.WithTimeout(ctx, deleteWithin)
		defer cancel()
		return removal{Unreached: open.DeleteAll(ctx, account) != nil}, nil
	})
}

func refuseRemoving(states []accounts.State, account, shown, typed string, held error) (failing bool, err error) {
	for _, state := range states {
		switch {
		case state.ID != account:
		case state.Journal:
			return false, ErrJournalAccount
		case state.State != "ok":
			if !name.Same(typed, shown) {
				return true, ErrConflict
			}
			return true, nil
		}
	}
	return false, held
}

// RemoveBackend removes Telegram, the drive's own, for good (#545), for the
// Owner, from the drive, confirmed by its name as typed: only once it is
// drained, empty and holds no Journal. The drive's Journal records it, its
// channels are deleted, and its sealed session; the drive then opens again
// without it, as it does at every later Unlock.
func (vault *Vault) RemoveBackend(ctx context.Context, request Request) ([]byte, error) {
	var body struct {
		Name string `json:"name"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		u := vault.current()
		open, sharing, without := u.accounts, u.sharing, u.withoutBackend
		held := u.backendHeld()
		vault.mu.Unlock()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case open == nil || without || vault.removeBackend == nil:
			return nil, ErrNotFound
		case !name.Same(body.Name, cmp(session.files.Names()[placement.Overflow], "Telegram")):
			return nil, ErrConflict
		case held != nil:
			return nil, held
		}
		if !open.Removed(placement.Overflow) {
			if err := session.files.RemoveAccount(ctx, placement.Overflow); err != nil {
				return nil, err
			}
			vault.setRemoved(open, session.files.Removed())
		}
		dropCtx, cancel := context.WithTimeout(ctx, deleteWithin)
		defer cancel()
		unreached := dropAll(dropCtx, sharing) != nil
		if err := vault.removeBackend(); err != nil {
			return nil, err
		}
		go vault.reopen()
		return removal{Unreached: unreached}, nil
	})
}

func (u *unlocked) accountHeld(account string) error {
	if u.files == nil || u.accounts == nil {
		return ErrNotReady
	}
	var held int64
	for _, report := range u.repaired {
		held += report.Held[account]
	}
	archive, archiving := u.accounts.Archive()
	switch {
	case !u.accounts.Draining(account) || archiving && archive == account:
		return fmt.Errorf("%w: it isn't draining", ErrAccountHeld)
	case !u.allReported() || held > 0:
		return fmt.Errorf("%w: it isn't empty yet", ErrAccountHeld)
	case len(u.closed) > 0:
		return fmt.Errorf("%w: open the secure Compartments first, so what they keep there is counted", ErrAccountHeld)
	}
	return nil
}

func (u *unlocked) backendHeld() error {
	if err := u.accountHeld(placement.Overflow); err != nil {
		return err
	}
	if u.journalOn == nil || slices.Contains(u.journalOn, placement.Overflow) {
		return fmt.Errorf("%w: the drive's Journal is still there", ErrAccountHeld)
	}
	for _, each := range u.compartments {
		if !each.OnAccounts() || slices.Contains(each.JournalOn(), placement.Overflow) {
			return fmt.Errorf("%w: %s's Journal is still there", ErrAccountHeld, each.Name())
		}
	}
	return nil
}

func dropAll(ctx context.Context, sharing storage.Sharing) error {
	if sharing == nil {
		return errors.New("vault: not connected")
	}
	infos, err := sharing.Stores(ctx)
	if err != nil {
		return err
	}
	var failed []error
	for _, info := range infos {
		if err := sharing.Drop(ctx, info.ID); err != nil && !errors.Is(err, storage.ErrRefused) && !errors.Is(err, storage.ErrStoreGone) {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func (vault *Vault) setRemoved(open *accounts.Open, removed []string) {
	vault.mu.Lock()
	without := vault.current().withoutBackend
	vault.mu.Unlock()
	if without && !slices.Contains(removed, placement.Overflow) {
		removed = append(slices.Clone(removed), placement.Overflow)
	}
	open.SetRemoved(removed)
}

func (vault *Vault) reopen() {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.key == nil {
		return
	}
	vault.settleJournals()
	vault.closeDrive()
	key := vault.masterKey()
	vault.connect(key)
	key.Clear()
}
