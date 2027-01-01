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
	kept.Moved = func(kind files.Movement, bytes int64, took time.Duration) { vault.moved(space, kind, bytes, took) }
	kept.Yield = vault.browsing.quiet
	wait := time.After(vault.repairSettle)
	pass := kept.Repair
	for {
		urged := vault.urged()
		select {
		case <-ctx.Done():
			return
		case <-urged:
			_, _ = vault.repairPass(ctx, space, kept.RepairUnlisted)
			continue
		case <-wait:
		}
		urged = vault.urged()
		report, err := vault.repairPass(ctx, space, pass)
		next, then := repairEvery, kept.Repair
		if soon, unlisted := vault.nextRepair(report, err); soon {
			next = vault.repairSettle
			if unlisted {
				then = kept.RepairUnlisted
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-urged:
			wait, pass = time.After(0), kept.RepairUnlisted
		case <-changed():
			wait, pass = time.After(vault.repairSettle), kept.Repair
		case <-time.After(next):
			wait, pass = time.After(0), then
		}
	}
}

func (vault *Vault) repairPass(ctx context.Context, space string, pass func(context.Context) (files.Report, error)) (files.Report, error) {
	report, err := pass(ctx)
	if err != nil && ctx.Err() == nil {
		log.Printf("Repair: %v", err)
	} else if err == nil {
		vault.setRepaired(space, &report)
	}
	return report, err
}

func (vault *Vault) nextRepair(report files.Report, err error) (soon, unlisted bool) {
	switch {
	case err != nil:
		return true, false
	case report.Moved > 0 && report.Old > 0, report.Archived > 0 && report.Archiving > 0:
		return true, true
	}
	return false, false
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
