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

// ErrJournalAccount means a Journal Account can't be removed until a third
// account is marked journal to take its place (#363).
var ErrJournalAccount = errors.New("vault: a Journal Account can't be removed until another account is marked journal")

// ErrBackendHeld means Telegram, the drive's own, can't be removed yet:
// only once it is drained, empty and holds no Journal (#545). It is wrapped
// with why.
var ErrBackendHeld = errors.New("vault: Telegram can be removed only once it is drained, empty and holds no Journal")

const deleteWithin = time.Minute

type removal struct {
	Unreached bool `json:"unreached,omitempty"`
}

// RemoveAccount removes a Storage Account for good (#363), for the Owner,
// from the drive: the drive's Journal records it, the repair pass rebuilds
// elsewhere what it held, and Obsignet's data on it is deleted (#545). One
// that can't be reached is removed all the same, and the answer says so.
func (vault *Vault) RemoveAccount(ctx context.Context, request Request, account string) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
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
		for _, state := range open.States() {
			if state.ID == account && state.Journal {
				return nil, ErrJournalAccount
			}
		}
		if err := session.files.RemoveAccount(ctx, account); err != nil {
			return nil, err
		}
		vault.setRemoved(open, session.files.Removed())
		ctx, cancel := context.WithTimeout(ctx, deleteWithin)
		defer cancel()
		return removal{Unreached: open.DeleteAll(ctx, account) != nil}, nil
	})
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

func (u *unlocked) backendHeld() error {
	if u.files == nil || u.accounts == nil {
		return ErrNotReady
	}
	var held int64
	for _, report := range u.repaired {
		held += report.Held[placement.Overflow]
	}
	archive, archiving := u.accounts.Archive()
	switch {
	case !u.accounts.Draining(placement.Overflow) || archiving && archive == placement.Overflow:
		return fmt.Errorf("%w: it isn't draining", ErrBackendHeld)
	case !u.allReported() || held > 0:
		return fmt.Errorf("%w: it isn't empty yet", ErrBackendHeld)
	case len(u.closed) > 0:
		return fmt.Errorf("%w: open the secure Compartments first, so what they keep there is counted", ErrBackendHeld)
	case u.journalOn == nil || slices.Contains(u.journalOn, placement.Overflow):
		return fmt.Errorf("%w: the drive's Journal is still there", ErrBackendHeld)
	}
	for _, each := range u.compartments {
		if !each.OnAccounts() || slices.Contains(each.JournalOn(), placement.Overflow) {
			return fmt.Errorf("%w: %s's Journal is still there", ErrBackendHeld, each.Name())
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
	vault.settleSnapshots()
	vault.closeDrive()
	key := vault.masterKey()
	vault.connect(key)
	key.Clear()
}
