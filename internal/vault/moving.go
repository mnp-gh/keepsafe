package vault

import (
	"maps"
	"slices"
	"time"

	"obsignet/internal/files"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

const (
	journalMove     files.Movement = "journal"
	compartmentMove files.Movement = "compartment"
	speedWindow                    = time.Minute
)

// Movement is one movement of files between accounts, or of a Journal or
// Compartment onto them at the next Unlock (#574): a place, the drive or
// a Compartment, and a kind.
type Movement struct {
	// Kind is a files.Movement, or "journal" or "compartment" for what
	// moves at the next Unlock.
	Kind files.Movement
	// Space is "" for the drive, or a Compartment's ID.
	Space string
	// From and To are accounts, "" for Telegram; To is empty where the
	// Journal Accounts take it.
	From, To []string
	// Files is how many Versions have a Chunk still to move, and Bytes
	// what the accounts moved off still hold of them, as last counted.
	Files int
	Bytes int64
	// Working says the repair pass moved some of it last, within the last
	// minute; Speed is bytes a second over that minute.
	Working bool
	Speed   int64
	// Waiting are the accounts of From and To inside a slow-down now.
	Waiting []string
	// Stuck, if set, is why the last repair pass moved none of it (#603).
	Stuck string
}

type moveKey struct {
	space string
	kind  files.Movement
}

type sample struct {
	began, ended time.Time
	bytes        int64
}

func (vault *Vault) moved(space string, kind files.Movement, bytes int64, took time.Duration) {
	now := time.Now()
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u := vault.current()
	if u.moves == nil {
		u.moves = map[moveKey][]sample{}
	}
	key := moveKey{space, kind}
	u.moves[key] = append(recent(u.moves[key], now), sample{now.Add(-took), now, bytes})
}

func recent(samples []sample, now time.Time) []sample {
	return slices.DeleteFunc(samples, func(each sample) bool { return now.Sub(each.ended) > speedWindow })
}

func speed(samples []sample, now time.Time) int64 {
	var bytes int64
	start := now
	for _, each := range samples {
		bytes += each.bytes
		if each.began.Before(start) {
			start = each.began
		}
	}
	if floor := now.Add(-speedWindow); start.Before(floor) {
		start = floor
	}
	return int64(float64(bytes) / max(now.Sub(start), time.Second).Seconds())
}

func (u *unlocked) working(now time.Time) (moveKey, bool) {
	var latest moveKey
	var at time.Time
	for key, samples := range u.moves {
		if samples = recent(samples, now); len(samples) > 0 && samples[len(samples)-1].ended.After(at) {
			latest, at = key, samples[len(samples)-1].ended
		}
	}
	return latest, !at.IsZero()
}

func (u *unlocked) movements(waits map[string]storage.Waits, now time.Time) []Movement {
	var list []Movement
	if u.journalOn == nil {
		list = append(list, Movement{Kind: journalMove, From: []string{placement.Overflow}})
	}
	for _, each := range u.compartments {
		if !each.OnAccounts() {
			list = append(list, Movement{Kind: compartmentMove, Space: each.ID, From: []string{placement.Overflow}})
		}
	}
	list = append(list, u.filesMoving("", u.files)...)
	for _, each := range u.compartments {
		list = append(list, u.filesMoving(each.ID, each.files)...)
	}
	worked, working := u.working(now)
	for i := range list {
		if key := (moveKey{list[i].Space, list[i].Kind}); working && key == worked {
			list[i].Working, list[i].Speed = true, speed(recent(u.moves[key], now), now)
		}
		list[i].Waiting = waitingNow(waits, now, list[i].From, list[i].To)
	}
	return list
}

func (u *unlocked) filesMoving(space string, kept *files.Files) []Movement {
	report, ok := u.repaired[space]
	if !ok || kept == nil || !kept.Placing() {
		return nil
	}
	var to []string
	for _, room := range kept.Rooms() {
		to = append(to, room.ID)
	}
	var list []Movement
	for _, kind := range slices.Sorted(maps.Keys(report.Left)) {
		left := report.Left[kind]
		each := Movement{Kind: kind, Space: space, From: left.From, To: to, Files: left.Versions, Bytes: left.Bytes, Stuck: report.Stuck[kind]}
		if failed, ok := u.passFailed[space]; ok {
			each.Stuck = failed
		}
		if archive, chosen := kept.Archive(); (kind == files.ToArchive || kind == files.ToCold) && chosen {
			each.To = []string{archive}
		}
		list = append(list, each)
	}
	return list
}

func waitingNow(waits map[string]storage.Waits, now time.Time, accounts ...[]string) []string {
	var waiting []string
	for _, account := range slices.Concat(accounts...) {
		if wait, ok := waits[account]; ok && wait.At.Add(wait.Last).After(now) && !slices.Contains(waiting, account) {
			waiting = append(waiting, account)
		}
	}
	return waiting
}

func (vault *Vault) urge() {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u := vault.current()
	if u.urged != nil {
		close(u.urged)
	}
	u.urged = make(chan struct{})
}

func (vault *Vault) urged() <-chan struct{} {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u := vault.current()
	if u.urged == nil {
		u.urged = make(chan struct{})
	}
	return u.urged
}
