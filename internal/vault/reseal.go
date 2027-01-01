package vault

import (
	"context"
	"fmt"
	"log"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
)

const (
	// resealPause is the wait after each re-sealed Version, so the Storage
	// Backend's limits and the Owner's own requests keep their share.
	resealPause = 2 * time.Second
	// resealRetry is when a pass that left something behind runs again.
	resealRetry = time.Hour
	// resealBuffer is how much of a Chunk is read at a time.
	resealBuffer = 4 << 20
)

// keepResealing seals everything still in format 1 again, in format 2, on a
// drive with both Master Keys (#266). What is left is worked out each pass
// from the objects themselves, so a Lock or restart only means it resumes
// after the next Unlock.
func (vault *Vault) keepResealing(ctx context.Context, opened *drive.Drive) {
	select { // the damaged Versions, which can't be read, known first (#455)
	case <-opened.Checked():
	case <-ctx.Done():
		return
	}
	for {
		left := vault.resealPass(ctx, opened)
		if ctx.Err() != nil {
			return
		}
		if left == 0 {
			if vault.Status().Reseal != "" { // a drive that had nothing to re-seal shows nothing
				vault.setResealing(ctx, "done")
			}
			return
		}
		vault.setResealing(ctx, fmt.Sprintf("%d left, trying again within the hour", left))
		select {
		case <-time.After(vault.resealRetry):
		case <-ctx.Done():
			return
		}
	}
}

// resealPass re-seals what it can and says how many objects are left.
func (vault *Vault) resealPass(ctx context.Context, opened *drive.Drive) int {
	vault.mu.Lock()
	drives := []*drive.Drive{opened}
	var spaces []*space
	for _, each := range vault.current().compartments {
		if !each.Secure() { // made in format 2 suite 2, after B (#300)
			spaces = append(spaces, each)
			drives = append(drives, each.Drive)
		}
	}
	vault.mu.Unlock()

	todo := map[*drive.Drive][]content.Version{}
	total := 0
	for _, each := range drives {
		todo[each] = outdated(each)
		total += len(todo[each])
	}
	left := total
	for _, each := range drives {
		for _, version := range todo[each] {
			vault.setResealing(ctx, fmt.Sprintf("%d of %d Versions left", left, total))
			if err := vault.resealVersion(ctx, each, version); err != nil {
				if ctx.Err() != nil {
					return left
				}
				log.Printf("Re-seal: Version %s: %v", version.ID, err)
				continue
			}
			left--
			select {
			case <-time.After(vault.resealPause):
			case <-ctx.Done():
				return left
			}
		}
	}

	key, ok := vault.resealKey(ctx)
	if !ok {
		return left
	}
	defer key.Clear()
	for _, each := range spaces {
		if err := each.ResealHeader(ctx, key); err != nil {
			log.Printf("Re-seal: Compartment %s header: %v", each.ID, err)
			left++
		}
	}
	for _, each := range drives {
		if len(outdated(each)) > 0 {
			continue // its Snapshots would still hold the old Versions; the next pass tries again
		}
		if err := vault.resealJournal(ctx, each.Journal); err != nil {
			log.Printf("Re-seal: Journal: %v", err)
			left++
		}
	}
	return left
}

// outdated is one of each set of Versions sharing Chunks that is still in
// format 1, leaving out damaged ones, which can't be read.
func outdated(opened *drive.Drive) []content.Version {
	damaged := map[string]bool{}
	for _, version := range opened.Damaged() {
		damaged[version.SealedID()] = true
	}
	var versions []content.Version
	for _, version := range opened.Index.Versions() {
		if version.Outdated() && !damaged[version.SealedID()] {
			damaged[version.SealedID()] = true // once per set
			versions = append(versions, version)
		}
	}
	return versions
}

// resealVersion copies one Version's Chunks into format 2 and records it.
func (vault *Vault) resealVersion(ctx context.Context, opened *drive.Drive, version content.Version) error {
	key, ok := vault.resealKey(ctx)
	if !ok {
		return ctx.Err()
	}
	defer key.Clear()
	resealed, err := content.Reseal(ctx, opened.Content, key, version, resealBuffer)
	if err != nil {
		return err
	}
	return opened.Record(ctx, journal.Change{Kind: journal.Reseal, Version: &resealed})
}

// resealJournal takes Snapshots until no record or Snapshot in format 1 is
// left: two, as each trims what came before the one before it.
func (vault *Vault) resealJournal(ctx context.Context, j *journal.Journal) error {
	for range 3 {
		outdated, err := j.Outdated(ctx)
		if err != nil || !outdated {
			return err
		}
		vault.setResealing(ctx, "finishing the Journals")
		if err := j.Snapshot(ctx); err != nil {
			return err
		}
	}
	return nil
}

// resealKey copies the Master Keys, unless this Unlocked period is over.
func (vault *Vault) resealKey(ctx context.Context) (keys.MasterKeys, bool) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() != nil || vault.key == nil {
		return keys.MasterKeys{}, false
	}
	return vault.masterKey(), true
}

func (vault *Vault) setResealing(ctx context.Context, state string) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		vault.current().resealing = state
	}
}
