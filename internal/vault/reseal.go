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
	resealPause  = 2 * time.Second
	resealRetry  = time.Hour
	resealBuffer = 4 << 20
)

func (vault *Vault) keepResealing(ctx context.Context, opened *drive.Drive) {
	select {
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
			if vault.Status().Reseal != "" {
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

func (vault *Vault) resealPass(ctx context.Context, opened *drive.Drive) int {
	vault.mu.Lock()
	drives := []*drive.Drive{opened}
	var spaces []*space
	for _, each := range vault.current().compartments {
		if !each.Secure() {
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
			continue
		}
		if err := vault.resealJournal(ctx, each.Journal); err != nil {
			log.Printf("Re-seal: Journal: %v", err)
			left++
		}
	}
	return left
}

func outdated(opened *drive.Drive) []content.Version {
	damaged := map[string]bool{}
	for _, version := range opened.Damaged() {
		damaged[version.SealedID()] = true
	}
	var versions []content.Version
	for _, version := range opened.Index.Versions() {
		if version.Outdated() && !damaged[version.SealedID()] {
			damaged[version.SealedID()] = true
			versions = append(versions, version)
		}
	}
	return versions
}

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
