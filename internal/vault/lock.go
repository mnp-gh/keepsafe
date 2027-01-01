package vault

import (
	"context"
	"log"
	"time"

	"obsignet/internal/journal"
)

// Lock zeroes the Master Key, ends every session and disconnects. It is safe
// to call when already Locked.
func (vault *Vault) Lock() {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.key != nil {
		vault.key.Destroy()
		vault.key = nil
	}
	vault.transport = nil
	if vault.seed != nil {
		vault.seed.Destroy()
		vault.seed = nil
	}
	if vault.sessions != nil {
		vault.sessions.Destroy()
		vault.sessions = nil
	}
	if vault.keyB != nil {
		vault.keyB.Destroy()
		vault.keyB = nil
	}
	if vault.newKeyC != nil {
		vault.newKeyC.Destroy()
		vault.newKeyC = nil
	}
	vault.recordOpened()
	vault.settleJournals()
	vault.closeSecure()
	vault.closeDrive()
}

const (
	recordsSettle  = 30 * time.Second
	snapshotSettle = 30 * time.Second
)

func (vault *Vault) settleJournals() {
	u := vault.unlocked
	if u == nil {
		return
	}
	journals := u.journals()
	if settle(journals, recordsSettle, (*journal.Journal).RecordsSettled) {
		settle(journals, snapshotSettle, (*journal.Journal).SnapshotSettled)
	}
}

func settle(journals []*journal.Journal, within time.Duration, settled func(*journal.Journal, context.Context) error) bool {
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	for _, each := range journals {
		if err := settled(each, ctx); err != nil {
			log.Printf("Lock: left to finish at the next Unlock: %v", err)
			return false
		}
	}
	return true
}

func (vault *Vault) closeDrive() {
	if vault.unlocked == nil {
		return
	}
	vault.unlocked.close()
	vault.unlocked = nil
}

func (u *unlocked) close() {
	if u.disconnect != nil {
		u.disconnect()
	}
	for _, close := range u.closers {
		close()
	}
}
