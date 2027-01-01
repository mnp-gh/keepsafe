package vault

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"obsignet/internal/files"
	"obsignet/internal/index"
	"obsignet/internal/placement"
)

// ErrJournalStayed means a Compartment's accounts were saved but its
// Journal couldn't move onto them (#424); it stays where it was, and the
// next Unlock tries again.
var ErrJournalStayed = errors.New("accounts saved, but the Compartment's Journal couldn't move onto them and stays where it was")

func journalTarget(rooms []placement.Account, chosen, on []string) ([]string, error) {
	if chosen != nil {
		chosen = slices.DeleteFunc(slices.Clone(chosen), func(id string) bool { return id == placement.Overflow })
	}
	allowed := func(id string) bool { return chosen == nil || slices.Contains(chosen, id) }
	fine := len(on) == 2
	for _, id := range on {
		if id == "" {
			fine = fine && len(chosen) == 1
		} else {
			fine = fine && allowed(id)
		}
	}
	if fine {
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
	switch {
	case len(chosen) == 1 && len(candidates) == 1:
		return []string{candidates[0].ID, ""}, nil
	case len(chosen) != 1 && len(candidates) >= 2:
		return []string{candidates[0].ID, candidates[1].ID}, nil
	}
	return nil, errors.New("too few of its chosen accounts have started and have room")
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
	to, err := journalTarget(open.Rooms(), each.files.Chosen(), each.JournalOn())
	if err != nil || to == nil {
		return err
	}
	return each.MoveJournal(ctx, sharing, open, to, func(ctx context.Context, home index.Home) error {
		return drive.SetHome(ctx, each.ID, home)
	})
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

func (vault *Vault) placeJournals(ctx context.Context, spaces []*space) {
	for _, each := range spaces {
		if err := vault.placeJournal(ctx, each); err != nil && ctx.Err() == nil {
			log.Printf("Compartment %s: its Journal stays where it is: %v", each.ID, err)
		}
	}
}

func journalStayed(err error) error { return fmt.Errorf("%w: %v", ErrJournalStayed, err) }
