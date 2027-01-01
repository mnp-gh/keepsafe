package vault

import (
	"context"
	"log"
	"time"

	"obsignet/internal/files"
)

const repairEvery = 24 * time.Hour

func (vault *Vault) keepRepaired(ctx context.Context, space string, kept *files.Files, changed func() <-chan struct{}) {
	defer vault.setRepaired(space, nil)
	kept.Counted = func(report files.Report) { vault.setRepaired(space, &report) }
	kept.Yield = vault.browsing.quiet
	wait := time.After(vault.repairSettle)
	for {
		select {
		case <-ctx.Done():
			return
		case <-wait:
		}
		report, err := kept.Repair(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("Repair: %v", err)
		} else if err == nil {
			vault.setRepaired(space, &report)
		}
		next := repairEvery
		if err == nil && report.Moved > 0 && report.Old > 0 {
			next = vault.repairSettle
		}
		select {
		case <-ctx.Done():
			return
		case <-changed():
			wait = time.After(vault.repairSettle)
		case <-time.After(next):
			wait = time.After(0)
		}
	}
}

func (u *unlocked) moving() *Moving {
	moving := Moving{JournalOn: u.journalOn, Compartments: len(u.compartments)}
	for _, each := range u.compartments {
		if each.OnAccounts() {
			moving.CompartmentsOn++
		}
	}
	old := 0
	for _, report := range u.repaired {
		moving.Files += report.Versions
		old += report.Old
	}
	moving.FilesMoved = moving.Files - old
	if moving.JournalOn != nil && moving.CompartmentsOn == moving.Compartments && old == 0 && !u.counting() {
		return nil
	}
	return &moving
}

func (vault *Vault) setRepaired(space string, report *files.Report) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	vault.current().setRepaired(space, report)
}

func (u *unlocked) setRepaired(space string, report *files.Report) {
	if report == nil {
		delete(u.repaired, space)
		return
	}
	if u.repaired == nil {
		u.repaired = map[string]files.Report{}
	}
	u.repaired[space] = *report
	if u.accounts != nil {
		used := map[string]int64{}
		for _, report := range u.repaired {
			for account, bytes := range report.Held {
				used[account] += bytes
			}
		}
		u.accounts.SetUsed(used)
	}
}

func (u *unlocked) counting() bool {
	return u.files != nil && u.files.Placing() && !u.allReported()
}

func (u *unlocked) allReported() bool {
	if len(u.repaired) == 0 || u.opening {
		return false
	}
	if _, ok := u.repaired[""]; !ok && u.files != nil && u.files.Placing() {
		return false
	}
	for _, each := range u.compartments {
		if _, ok := u.repaired[each.ID]; !ok && each.files.Placing() {
			return false
		}
	}
	return true
}
