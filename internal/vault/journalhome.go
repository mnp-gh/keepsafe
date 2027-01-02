package vault

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"obsignet/internal/files"
	"obsignet/internal/index"
	"obsignet/internal/placement"
	"obsignet/internal/progress"
)

var errStalled = errors.New("no progress for 5 min")

func journalTarget(rooms []placement.Account, chosen, on []string) ([]string, error) {
	telegram := len(chosen) == 2 && slices.Contains(chosen, placement.Overflow)
	if chosen != nil {
		chosen = slices.DeleteFunc(slices.Clone(chosen), func(id string) bool { return id == placement.Overflow })
	}
	allowed := func(id string) bool { return chosen == nil || slices.Contains(chosen, id) }
	copies := 2
	if len(chosen) == 1 {
		copies = 1
	}
	kept := slices.DeleteFunc(slices.Clone(on), func(id string) bool { return id == placement.Overflow })
	if len(kept) == copies && !slices.ContainsFunc(kept, func(id string) bool { return !allowed(id) }) && slices.Contains(on, placement.Overflow) == telegram {
		return nil, nil
	}
	var candidates []placement.Account
	for _, room := range rooms {
		if room.ID != placement.Overflow && allowed(room.ID) {
			candidates = append(candidates, room)
		}
	}
	slices.SortFunc(candidates, func(a, b placement.Account) int {
		if a.Room != b.Room {
			return int(min(max(b.Room-a.Room, -1), 1))
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(candidates) < copies {
		return nil, errors.New("too few of its chosen accounts have started and have room")
	}
	var to []string
	for _, each := range candidates[:copies] {
		to = append(to, each.ID)
	}
	if telegram {
		to = append(to, placement.Overflow)
	}
	return to, nil
}

func (vault *Vault) keepJournalPlaced(ctx context.Context, each *space, changed func() <-chan struct{}) {
	failed := 0
	for {
		accountsChanged := changed()
		err := vault.placeJournal(ctx, each)
		if ctx.Err() != nil {
			return
		}
		var retry <-chan time.Time
		if err == nil {
			failed, accountsChanged = 0, nil
		} else {
			log.Printf("Compartment %s: its Journal stays where it is: %v", each.ID, err)
			retry = time.After(vault.stuckWait(failed))
			failed++
		}
		select {
		case <-ctx.Done():
			return
		case <-each.place:
			failed = 0
		case <-accountsChanged:
		case <-retry:
		}
	}
}

func (vault *Vault) placeJournal(ctx context.Context, each *space) error {
	vault.placingMu.Lock()
	defer vault.placingMu.Unlock()
	vault.mu.Lock()
	u := vault.current()
	open, drive, sharing := u.accounts, u.files, u.sharing
	vault.mu.Unlock()
	if open == nil || drive == nil || !each.OnAccounts() {
		return nil
	}
	chosen := each.files.Chosen()
	to, err := journalTarget(open.Rooms(), chosen, each.JournalOn())
	if err == nil && to == nil {
		vault.journalMoving(each, nil)
		return nil
	}
	moving := Movement{Kind: journalMove, Space: each.ID, From: each.JournalOn(), To: to}
	if err == nil {
		moving.Working = true
		vault.journalMoving(each, &moving)
		copied := func(done, total int) {
			vault.mu.Lock()
			defer vault.mu.Unlock()
			moving.copied(done, total)
		}
		err = vault.unlessStalled(ctx, copied, func(ctx context.Context) error {
			return each.MoveJournal(ctx, sharing, open, to, func(ctx context.Context, home index.Home) error {
				return drive.SetHome(ctx, each.ID, home)
			})
		})
	}
	if err == nil {
		vault.journalMoving(each, nil)
		return nil
	}
	stuck := Movement{Kind: journalMove, Space: each.ID, From: moving.From, To: to, Stuck: err.Error()}
	if to == nil {
		stuck.To = chosen
	}
	vault.journalMoving(each, &stuck)
	return err
}

func (vault *Vault) unlessStalled(ctx context.Context, copied func(done, total int), move func(context.Context) error) error {
	moving, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	stalled := time.AfterFunc(vault.journalStall, func() { stop(errStalled) })
	defer stalled.Stop()
	err := move(progress.With(moving, func(_ string, done, total int) {
		stalled.Reset(vault.journalStall)
		if total > 0 {
			copied(done, total)
		}
	}))
	if err != nil && errors.Is(context.Cause(moving), errStalled) {
		why, _, _ := strings.Cut(err.Error(), "\n")
		return fmt.Errorf("%w: %s", errStalled, why)
	}
	return err
}

func (vault *Vault) journalMoving(each *space, moving *Movement) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	each.journalMove = moving
}

func (vault *Vault) spaceOf(of *files.Files) *space {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	for _, each := range vault.current().compartments {
		if each.files == of {
			return each
		}
	}
	return nil
}
