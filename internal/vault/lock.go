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
	vault.settleSnapshots()
	vault.closeSecure()
	vault.closeDrive()
}

const snapshotSettle = 30 * time.Second

func (vault *Vault) settleSnapshots() {
	u := vault.unlocked
	if u == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), snapshotSettle)
	defer cancel()
	var journals []*journal.Journal
	if u.drive != nil {
		journals = append(journals, u.drive.Journal)
	}
	for _, each := range u.compartments {
		journals = append(journals, each.Drive.Journal)
	}
	for _, each := range journals {
		if err := each.SnapshotSettled(ctx); err != nil {
			log.Printf("Lock: a Snapshot still uploading is left to be taken again: %v", err)
			return
		}
	}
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
