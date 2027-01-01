package accounts

import (
	"slices"

	"obsignet/internal/config"
	"obsignet/internal/placement"
)

// SetArchive notes the drive's archive account, as the drive's Journal
// records it (#546): it takes no new pieces, and the repair pass moves off
// what it holds, as from a draining one.
func (open *Open) SetArchive(account string, ok bool) {
	open.mu.Lock()
	defer open.mu.Unlock()
	var archive *string
	if ok {
		archive = &account
	}
	if !equalArchive(open.archive, archive) {
		open.wake()
	}
	open.archive = archive
}

// Nudge closes Changed: a folder's files are to move onto the archive
// account or off it (#547), so the repair pass looks again.
func (open *Open) Nudge() {
	open.mu.Lock()
	defer open.mu.Unlock()
	open.wake()
}

func (open *Open) wake() {
	if open.changed != nil {
		close(open.changed)
		open.changed = make(chan struct{})
	}
}

func equalArchive(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// Archive is the drive's archive account, Telegram's as "", and whether it
// has one (#546).
func (open *Open) Archive() (string, bool) {
	open.mu.Lock()
	defer open.mu.Unlock()
	if open.archive == nil {
		return "", false
	}
	return *open.archive, true
}

func (open *Open) archived(id string) bool {
	return open.archive != nil && *open.archive == id
}

// ArchiveRoom is the archive account as it can take archived copies now
// (#547), and whether it can: there is one, ok, not draining, with room.
func (open *Open) ArchiveRoom() (placement.Account, bool) {
	open.mu.Lock()
	defer open.mu.Unlock()
	if open.archive == nil {
		return placement.Account{}, false
	}
	room := open.roomOf(*open.archive)
	return placement.Account{ID: *open.archive, Room: room}, room > 0
}

func (open *Open) startedIDs() []string {
	ids := []string{placement.Overflow}
	for _, account := range open.started {
		ids = append(ids, account.ID)
	}
	return ids
}

func (open *Open) roomOf(id string) int64 {
	if id == placement.Overflow {
		if slices.Contains(open.drained, placement.Overflow) || slices.Contains(open.removed, placement.Overflow) {
			return 0
		}
		return open.withinLimit(placement.Overflow, placement.Unlimited)
	}
	at := slices.IndexFunc(open.started, func(account config.Account) bool { return account.ID == id })
	if at < 0 || open.started[at].Draining || slices.Contains(open.drained, id) {
		return 0
	}
	state := open.states[id]
	if state.State != "ok" || state.Removed {
		return 0
	}
	return open.withinLimit(id, state.Room)
}
