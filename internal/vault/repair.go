package vault

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"obsignet/internal/files"
)

const (
	repairEvery = 24 * time.Hour
	listEvery   = time.Hour
	stuckMost   = time.Hour
)

func (vault *Vault) keepRepaired(ctx context.Context, space string, kept *files.Files, changed func() <-chan struct{}) {
	defer vault.setRepaired(space, nil)
	kept.Memory, kept.Pace = vault.moveMemory, vault.pace()
	kept.Counted = func(report files.Report) { vault.setRepaired(space, &report) }
	kept.Moving = func(kind files.Movement) func() { return vault.moving(space, kind) }
	kept.Left = func(left map[files.Movement]files.Left) { vault.setLeft(space, left) }
	var moved passMoved
	kept.Moved = func(kind files.Movement, bytes int64, took time.Duration) {
		moved.add(bytes)
		vault.moved(space, kind, bytes, took)
	}
	wait := time.After(vault.repairSettle)
	list, idle := true, 0
	var listedAt time.Time
	for {
		urged := vault.urged()
		select {
		case <-ctx.Done():
			return
		case <-urged:
			_, _ = vault.repairPass(ctx, space, kept, false, &moved)
			continue
		case <-wait:
		}
		urged = vault.urged()
		listing := listNow(list, listedAt, time.Now())
		if listing {
			listedAt = time.Now()
		}
		report, err := vault.repairPass(ctx, space, kept, listing, &moved)
		var next time.Duration
		var thenList bool
		next, thenList, idle = vault.nextRepair(report, moved.chunks, err, idle)
		select {
		case <-ctx.Done():
			return
		case <-urged:
			wait, list = time.After(0), false
		case <-changed():
			wait, list = time.After(vault.repairSettle), true
		case <-time.After(next):
			wait, list = time.After(0), thenList
		}
	}
}

func (vault *Vault) pace() *files.Pace {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u := vault.current()
	if u.pace == nil {
		u.pace = files.NewPace(u.slowDowns)
	}
	return u.pace
}

func (u *unlocked) slowDowns() map[string]int {
	counts := map[string]int{}
	for account, waits := range u.waits() {
		counts[account] = waits.Count + waits.Timeouts
	}
	return counts
}

func listNow(want bool, listedAt, now time.Time) bool {
	return want && (listedAt.IsZero() || now.Sub(listedAt) >= listEvery)
}

type passMoved struct {
	chunks int
	bytes  int64
}

func (moved *passMoved) add(bytes int64) {
	moved.chunks++
	moved.bytes += bytes
}

func (vault *Vault) repairPass(ctx context.Context, space string, kept *files.Files, listed bool, moved *passMoved) (files.Report, error) {
	pass, how := kept.RepairUnlisted, "without listing"
	if listed {
		pass, how = kept.Repair, "listing every account"
	}
	*moved = passMoved{}
	log.Printf("Repair %s: pass started, %s", spaceName(space), how)
	began := time.Now()
	report, err := pass(ctx)
	took := time.Since(began).Round(time.Second)
	switch {
	case err != nil && ctx.Err() == nil:
		log.Printf("Repair %s: pass failed after %v, having moved %s: %v", spaceName(space), took, moved, err)
		vault.setPassFailed(space, err)
	case err == nil:
		log.Printf("Repair %s: pass finished in %v: moved %s; left %s%s", spaceName(space), took, moved, leftOf(report), stuckOf(report))
		vault.setPassFailed(space, nil)
		vault.setRepaired(space, &report)
	}
	return report, err
}

func spaceName(space string) string {
	if space == "" {
		return "the drive"
	}
	return "Compartment " + space
}

func (moved *passMoved) String() string {
	return fmt.Sprintf("%d Chunks, %d bytes", moved.chunks, moved.bytes)
}

func leftOf(report files.Report) string {
	if len(report.Left) == 0 {
		return "nothing"
	}
	var left []string
	for _, kind := range slices.Sorted(maps.Keys(report.Left)) {
		left = append(left, fmt.Sprintf("%s %d files, %d bytes", kind, report.Left[kind].Versions, report.Left[kind].Bytes))
	}
	return strings.Join(left, "; ")
}

func stuckOf(report files.Report) string {
	var stuck []string
	for _, kind := range slices.Sorted(maps.Keys(report.Stuck)) {
		stuck = append(stuck, fmt.Sprintf("%s: %s", kind, report.Stuck[kind]))
	}
	if len(stuck) == 0 {
		return ""
	}
	return "; stuck " + strings.Join(stuck, "; ")
}

func (vault *Vault) setPassFailed(space string, err error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u := vault.current()
	if err == nil {
		delete(u.passFailed, space)
		return
	}
	if u.passFailed == nil {
		u.passFailed = map[string]string{}
	}
	u.passFailed[space] = err.Error()
}

func (vault *Vault) nextRepair(report files.Report, moved int, err error, idle int) (next time.Duration, list bool, idleAfter int) {
	switch {
	case err != nil:
		return vault.repairSettle, true, idle
	case len(report.Left) == 0:
		return repairEvery, true, 0
	case moved > 0:
		return vault.repairSettle, false, 0
	}
	return vault.stuckWait(idle), false, idle + 1
}

func (vault *Vault) stuckWait(idle int) time.Duration {
	return min(vault.stuckFirst<<min(idle, 8), stuckMost)
}

func (vault *Vault) setRepaired(space string, report *files.Report) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	vault.current().setRepaired(space, report)
}

func (u *unlocked) setRepaired(space string, report *files.Report) {
	if report == nil {
		delete(u.repaired, space)
		delete(u.passFailed, space)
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
