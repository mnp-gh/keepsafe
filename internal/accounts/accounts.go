// Package accounts runs the Storage Accounts for one Unlocked period
// (ADR-0017, #359): it opens their sealed secrets, gives them to the rclone
// sidecar, keeps their free room up to date, seals again the tokens rclone
// refreshes, and drops them all at Lock. An account that fails shows as
// failing and is left out; it never stops the drive from opening.
package accounts

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"obsignet/internal/config"
	"obsignet/internal/content"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
	"obsignet/internal/storage/rclone"
)

// TouchEvery is how often each account gets a small object written and
// deleted, so that a free service which closes idle accounts sees it used
// (#363); also at each Unlock.
const TouchEvery = 7 * 24 * time.Hour

// ActivityStore is the Store that write goes to.
const ActivityStore = "activity"

// RefreshEvery is how often free room is read again and refreshed tokens
// are sealed.
const RefreshEvery = 5 * time.Minute

// Sidecar is what of rclone.Sidecar a Runner needs, so tests can stand in.
type Sidecar interface {
	Start(ctx context.Context, accounts []rclone.Account) (Pool, error)
}

// Pool is what of rclone.Pool an Open needs.
type Pool interface {
	Store(account, name string) storage.Store
	Room(ctx context.Context, account string, size int64, journal bool) (int64, error)
	Options(ctx context.Context, account string) (map[string]string, error)
	Names(ctx context.Context, account string) ([]string, error)
	Add(ctx context.Context, account rclone.Account) error
	// Left are the accounts Start left out, with why: their Stores couldn't
	// all move into the Obsignet folder (#436).
	Left() map[string]error
	// Note puts a small file at the top of an account's bucket: its
	// Obsignet folder, for a drive-like account (#452).
	Note(ctx context.Context, account, name string, text []byte) error
	Stop(ctx context.Context) error
}

// RcloneSidecar is the real sidecar as a Sidecar.
type RcloneSidecar struct{ rclone.Sidecar }

func (sidecar RcloneSidecar) Start(ctx context.Context, accounts []rclone.Account) (Pool, error) {
	return sidecar.Sidecar.Start(ctx, accounts)
}

// Runner starts the accounts at each Unlock.
type Runner struct {
	Listed  []config.Account
	Secrets rclone.Secrets
	Sidecar Sidecar
}

// New is a Runner for the accounts listed in cfg, reaching the sidecar
// with its rc password.
func New(cfg config.Config, password string) *Runner {
	return &Runner{
		Listed:  cfg.Accounts,
		Secrets: rclone.Secrets{DataDir: cfg.DataDir},
		Sidecar: RcloneSidecar{rclone.Sidecar{RC: cfg.Rclone.RC, S3: cfg.Rclone.S3, User: "obsignet", Password: password}},
	}
}

// State is one account as /status shows it.
type State struct {
	ID       string
	Journal  bool
	Draining bool
	Removed  bool   // removed for good from More (#363), though config.json lists it
	Room     int64  // what the Gateway may still put there, as last read, within its Limit
	Limit    int64  // the most Obsignet uses of it, in bytes, 0 for none (#443)
	Email    string // the Google account a Google Drive account is, once known (#452)
	Name     string // what it shows as, if renamed; its ID otherwise (#457)
	State    string // "ok", "starting", or why it is left out
}

// Open is the accounts of one Unlocked period.
type Open struct {
	runner *Runner
	adding sync.Mutex // one Add at a time

	mu      sync.Mutex
	listed  []config.Account     // config.json's, then those added in the browser (#431)
	keys    map[string]seal.Keys // each started account's backend keys, to seal refreshed tokens
	pool    Pool                 // nil until one has started
	started []config.Account
	states  map[string]State
	changed chan struct{}    // closed, and replaced, when an account's state changes
	removed []string         // accounts removed for good (#363)
	limits  map[string]int64 // the most Obsignet uses of each account with a limit (#443)

	throttles storage.Throttles // each account's slow-downs this Unlocked period (#474)
	drained   []string          // accounts draining from the drive's Journal, Telegram's as "" (#438)
	used      map[string]int64  // what Obsignet keeps on each, as the repair pass last counted, plus what was put since
}

// SetRemoved notes the accounts removed for good, as the drive's Journal
// records them: they count as no longer listed, take no pieces and aren't
// touched.
func (open *Open) SetRemoved(removed []string) {
	open.mu.Lock()
	open.removed = slices.Clone(removed)
	open.mu.Unlock()
	for _, id := range removed {
		open.set(id, func(state *State) { state.Removed = true })
	}
}

// SetLimits notes the most Obsignet uses of each account with a limit, as
// the drive's Journal records them (#443): an account at its limit takes no
// new pieces.
func (open *Open) SetLimits(limits map[string]int64) {
	open.mu.Lock()
	defer open.mu.Unlock()
	open.limits = maps.Clone(limits)
}

// SetDrained notes the accounts the drive's Journal has draining, Telegram's
// as "" (#438).
func (open *Open) SetDrained(drained []string) {
	open.mu.Lock()
	defer open.mu.Unlock()
	if !slices.Equal(open.drained, drained) && open.changed != nil {
		close(open.changed) // the repair pass runs soon, to move what a draining account holds
		open.changed = make(chan struct{})
	}
	open.drained = slices.Clone(drained)
}

// SetUsed notes what Obsignet keeps on each account, as the repair pass
// counted it (#443).
func (open *Open) SetUsed(used map[string]int64) {
	open.mu.Lock()
	defer open.mu.Unlock()
	open.used = maps.Clone(used)
}

// Telegram says whether Telegram may take new objects: it has no limit, or
// what Obsignet keeps there, files still to move included, is under it
// (#451).
func (open *Open) Telegram() bool {
	open.mu.Lock()
	defer open.mu.Unlock()
	if slices.Contains(open.drained, placement.Overflow) {
		return false // draining: it takes nothing new (#438)
	}
	limit, ok := open.limits[placement.Overflow]
	return !ok || open.used[placement.Overflow] < limit
}

// TelegramRoom is what Telegram may still take: Unlimited without a limit.
func (open *Open) TelegramRoom() int64 {
	open.mu.Lock()
	defer open.mu.Unlock()
	return open.withinLimit(placement.Overflow, placement.Unlimited)
}

// TelegramLimit is Telegram's limit, 0 for none.
func (open *Open) TelegramLimit() int64 {
	open.mu.Lock()
	defer open.mu.Unlock()
	return open.limits[placement.Overflow]
}

// withinLimit is room, as an account's own, cut to what its limit leaves.
// Call with mu held.
func (open *Open) withinLimit(id string, room int64) int64 {
	if limit, ok := open.limits[id]; ok {
		room = min(room, max(limit-open.used[id], 0))
	}
	return room
}

func (open *Open) isRemoved(id string) bool {
	open.mu.Lock()
	defer open.mu.Unlock()
	return slices.Contains(open.removed, id)
}

// Start opens each account's secrets and gives the sidecar those it can.
// It never fails: what goes wrong shows in States.
func (runner *Runner) Start(ctx context.Context, key keys.MasterKeys) *Open {
	open := &Open{runner: runner, keys: map[string]seal.Keys{}, states: map[string]State{}, listed: slices.Clone(runner.Listed)}
	added, err := runner.readAdded(key)
	if err != nil {
		log.Printf("Storage Accounts: the accounts added in the browser: %v", err)
	}
	for _, account := range added {
		if slices.ContainsFunc(open.listed, func(listed config.Account) bool { return listed.ID == account.ID }) {
			log.Printf("Storage Account %s: listed in config.json and added in the browser; using config.json's", account.ID)
			continue
		}
		open.listed = append(open.listed, account)
	}
	var accounts []rclone.Account
	var started []config.Account
	for _, listed := range open.listed {
		state := State{ID: listed.ID, Journal: listed.Journal, Draining: listed.Draining, State: "starting"}
		backendKeys := key.BackendKeys(rclone.BackendName(listed.ID))
		secrets, err := runner.Secrets.Read(listed.ID, backendKeys)
		if err != nil {
			state.State = "error: " + err.Error()
		} else {
			options := maps.Clone(listed.Options)
			if options == nil {
				options = map[string]string{}
			}
			maps.Copy(options, secrets)
			accounts = append(accounts, rclone.Account{ID: listed.ID, Type: listed.Type, Options: options})
			started = append(started, listed)
			open.keys[listed.ID] = backendKeys
		}
		open.states[listed.ID] = state
	}
	if len(accounts) == 0 {
		return open
	}
	pool, err := runner.Sidecar.Start(ctx, accounts)
	if err != nil {
		log.Printf("Storage Accounts: %v", err)
		for _, account := range started {
			open.set(account.ID, func(state *State) { state.State = "error: " + err.Error() })
		}
		return open
	}
	for id, err := range pool.Left() {
		log.Printf("Storage Account %s: %v", id, err)
		open.set(id, func(state *State) { state.State = "error: " + err.Error() })
		started = slices.DeleteFunc(started, func(account config.Account) bool { return account.ID == id })
	}
	open.pool, open.started = pool, started
	return open
}

func (open *Open) set(id string, change func(*State)) {
	open.mu.Lock()
	defer open.mu.Unlock()
	before := open.states[id]
	state := before
	change(&state)
	open.states[id] = state
	if state.State != before.State || (state.Room > 0) != (before.Room > 0) {
		if open.changed != nil {
			close(open.changed)
		}
		open.changed = make(chan struct{})
	}
}

// Changed is closed the next time an account's state changes: it starts,
// fails, comes back, fills up or has room again.
func (open *Open) Changed() <-chan struct{} {
	open.mu.Lock()
	defer open.mu.Unlock()
	if open.changed == nil {
		open.changed = make(chan struct{})
	}
	return open.changed
}

// Google are the started Google Drive accounts, those whose Gateway signs
// in (#431), by ID.
func (open *Open) Google() []string {
	_, started := open.running()
	var ids []string
	for _, account := range started {
		if account.Type == "drive" && slices.Contains(account.Secrets, "token") {
			ids = append(ids, account.ID)
		}
	}
	return ids
}

// Secrets are a started account's secrets, as sealed on the Gateway: a
// refreshed token as rclone last kept it.
func (open *Open) Secrets(id string) (map[string]string, error) {
	return open.runner.Secrets.Read(id, open.backendKeys(id))
}

// Note puts text as a small file called name in a started account's
// Obsignet folder (#452).
func (open *Open) Note(ctx context.Context, id, name string, text []byte) error {
	pool, _ := open.running()
	if pool == nil {
		return errors.New("accounts: not started")
	}
	return pool.Note(ctx, id, name, text)
}

// running is the pool and the accounts started in it, as they are now.
func (open *Open) running() (Pool, []config.Account) {
	open.mu.Lock()
	defer open.mu.Unlock()
	return open.pool, slices.Clone(open.started)
}

// Stores are the started accounts' Stores called name, such as the drive's
// Content Store, each call under a deadline: as they are when asked, so an
// account added later joins them (#431).
func (open *Open) Stores(name string) content.AccountStores { return liveStores{open, name} }

// Waits are the slow-downs each account answered with this Unlocked
// period, by account ID (#474).
func (open *Open) Waits() map[string]storage.Waits { return open.throttles.All() }

type liveStores struct {
	open *Open
	name string
}

func (live liveStores) Store(id string) storage.Store {
	pool, started := live.open.running()
	if pool == nil || !slices.ContainsFunc(started, func(account config.Account) bool { return account.ID == id }) {
		return nil
	}
	return live.open.throttles.Watch(id, storage.StoreWithTimeouts(pool.Store(id, live.name)))
}

func (live liveStores) All() map[string]storage.Store {
	pool, started := live.open.running()
	stores := map[string]storage.Store{}
	for _, account := range started {
		stores[account.ID] = live.open.throttles.Watch(account.ID, storage.StoreWithTimeouts(pool.Store(account.ID, live.name)))
	}
	return stores
}

// JournalStores are the Stores called name on the started Journal
// Accounts, by account ID (#360).
func (open *Open) JournalStores(name string) map[string]storage.Store {
	pool, started := open.running()
	stores := map[string]storage.Store{}
	for _, account := range started {
		if account.Journal {
			stores[account.ID] = open.throttles.Watch(account.ID, storage.StoreWithTimeouts(pool.Store(account.ID, name)))
		}
	}
	return stores
}

// JournalNames are the names of the Stores on the started Journal Accounts,
// from those that answer (#361).
func (open *Open) JournalNames(ctx context.Context) ([]string, error) {
	pool, started := open.running()
	seen := map[string]bool{}
	var failed []error
	answered := false
	for _, account := range started {
		if !account.Journal {
			continue
		}
		listCtx, cancel := context.WithTimeout(ctx, 2*time.Minute) // as other calls (#210)
		names, err := pool.Names(listCtx, account.ID)
		cancel()
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", account.ID, err))
			continue
		}
		answered = true
		for _, name := range names {
			seen[name] = true
		}
	}
	if !answered && len(failed) > 0 {
		return nil, errors.Join(failed...)
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

// Refresh reads each started account's free room, and seals again any
// secret rclone now holds differently, such as a refreshed OAuth token.
func (open *Open) Refresh(ctx context.Context) {
	pool, started := open.running()
	for _, account := range started {
		room, err := pool.Room(ctx, account.ID, account.SizeGB<<30, account.Journal)
		if err == nil {
			var options map[string]string
			if options, err = pool.Options(ctx, account.ID); err == nil {
				err = open.runner.Secrets.Keep(account.ID, open.backendKeys(account.ID), options)
			}
		}
		open.set(account.ID, func(state *State) {
			state.Room, state.State = room, "ok"
			if err != nil {
				state.State = "error: " + err.Error()
			}
		})
		if err != nil {
			log.Printf("Storage Account %s: %v", account.ID, err)
		}
	}
}

// Run refreshes at once and then every RefreshEvery until ctx ends, then
// seals the latest tokens and drops the accounts from the sidecar.
func (open *Open) Run(ctx context.Context) {
	ticker := time.NewTicker(RefreshEvery)
	defer ticker.Stop()
	var touched time.Time
	for {
		open.Refresh(ctx)
		if pool, _ := open.running(); pool != nil && time.Since(touched) >= TouchEvery {
			open.Touch(ctx)
			touched = time.Now()
		}
		select {
		case <-ctx.Done():
			open.close()
			return
		case <-ticker.C:
		}
	}
}

func (open *Open) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open.adding.Lock() // no Add starts the sidecar again behind it
	defer open.adding.Unlock()
	pool, started := open.running()
	if pool == nil {
		return
	}
	for _, account := range started {
		if options, err := pool.Options(ctx, account.ID); err == nil {
			if err := open.runner.Secrets.Keep(account.ID, open.backendKeys(account.ID), options); err != nil {
				log.Printf("Storage Account %s: sealing its token at Lock: %v", account.ID, err)
			}
		}
	}
	if err := pool.Stop(ctx); err != nil {
		log.Printf("Storage Accounts: stopping at Lock: %v", err)
	}
}

// Touch writes a small object to each account that is ok, and deletes it.
func (open *Open) Touch(ctx context.Context) {
	pool, started := open.running()
	for _, account := range started {
		if state := open.state(account.ID); state.State != "ok" || state.Removed {
			continue
		}
		store := open.throttles.Watch(account.ID, storage.StoreWithTimeouts(pool.Store(account.ID, ActivityStore)))
		ref, err := store.Put(ctx, "touch", strings.NewReader("obsignet"), int64(len("obsignet")))
		if err == nil {
			err = store.Delete(ctx, ref)
		}
		if err != nil {
			log.Printf("Storage Account %s: the weekly activity write: %v", account.ID, err)
		}
	}
}

func (open *Open) state(id string) State {
	open.mu.Lock()
	defer open.mu.Unlock()
	return open.states[id]
}

func (open *Open) backendKeys(id string) seal.Keys {
	open.mu.Lock()
	defer open.mu.Unlock()
	return open.keys[id]
}

func (open *Open) find(id string) (config.Account, bool) {
	open.mu.Lock()
	defer open.mu.Unlock()
	at := slices.IndexFunc(open.listed, func(listed config.Account) bool { return listed.ID == id })
	if at < 0 {
		return config.Account{}, false
	}
	return open.listed[at], true
}

// Draining says whether account is marked draining in the config, or, as
// for Telegram, in the drive's Journal (#438).
func (open *Open) Draining(account string) bool {
	open.mu.Lock()
	drained := slices.Contains(open.drained, account)
	open.mu.Unlock()
	if drained {
		return true
	}
	listed, ok := open.find(account)
	return ok && listed.Draining
}

// Rooms are the accounts that can take pieces now: ok, with room, and not
// draining.
func (open *Open) Rooms() []placement.Account {
	open.mu.Lock()
	defer open.mu.Unlock()
	var rooms []placement.Account
	for _, account := range open.started {
		state := open.states[account.ID]
		if room := open.withinLimit(account.ID, state.Room); state.State == "ok" && room > 0 && !account.Draining && !state.Removed {
			rooms = append(rooms, placement.Account{ID: account.ID, Room: room})
		}
	}
	return rooms
}

// Listed says whether account is in the config, started or not, and not
// removed for good.
func (open *Open) Listed(account string) bool {
	return open.InConfig(account) && !open.isRemoved(account)
}

// Any says whether any account is listed and not removed.
func (open *Open) Any() bool {
	open.mu.Lock()
	defer open.mu.Unlock()
	return slices.ContainsFunc(open.listed, func(listed config.Account) bool { return !slices.Contains(open.removed, listed.ID) })
}

// InConfig says whether account is listed: in config.json, or added in
// the browser (#431).
func (open *Open) InConfig(account string) bool {
	_, ok := open.find(account)
	return ok
}

// Use counts bytes about to be put on an account against its room, so
// uploads between two reads of free room don't overfill it.
// Used is what Obsignet keeps on each account, as the repair pass last
// counted, plus what was put since (#482).
func (open *Open) Used() map[string]int64 {
	open.mu.Lock()
	defer open.mu.Unlock()
	return maps.Clone(open.used)
}

func (open *Open) Use(account string, bytes int64) {
	open.set(account, func(state *State) { state.Room = max(state.Room-bytes, 0) })
	open.mu.Lock()
	defer open.mu.Unlock()
	if open.used == nil {
		open.used = map[string]int64{}
	}
	open.used[account] += bytes
}

// ProtectedRoom is how much more can be Stored coded over the accounts
// that are ok now (placement.ProtectedRoom).
func (open *Open) ProtectedRoom(scheme content.Scheme) int64 {
	rooms := []int64{open.TelegramRoom()} // Telegram, which takes a piece of each Chunk (#438), within its limit (#451)
	for _, room := range open.Rooms() {
		rooms = append(rooms, room.Room)
	}
	return placement.ProtectedRoom(rooms, scheme)
}

// States are every listed account's, config.json's in its order, then
// those added in the browser.
func (open *Open) States() []State {
	open.mu.Lock()
	defer open.mu.Unlock()
	var states []State
	for _, listed := range open.listed {
		state := open.states[listed.ID]
		state.Room, state.Limit = open.withinLimit(listed.ID, state.Room), open.limits[listed.ID]
		states = append(states, state)
	}
	return slices.Clip(states)
}
