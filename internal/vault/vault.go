// Package vault holds the Gateway's Locked/Unlocked state: the Master Key,
// the browser sessions, the opened drive with its Staging, and the work that
// runs in the background while Unlocked: Storing and the daily Tidy. A Vault starts
// Locked, holding no key. Every operation that needs a key happens here, so
// no key ever leaves the Vault; the HTTP layer only asks.
package vault

import (
	"context"
	"crypto/hpke"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/cache"
	"obsignet/internal/compartment"
	"obsignet/internal/drive"
	"obsignet/internal/files"
	"obsignet/internal/guard"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/session"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
	"obsignet/internal/upload"
)

const (
	tidyInterval   = 24 * time.Hour
	mirrorInterval = 5 * time.Minute
	shredInterval  = 10 * time.Minute
)

var (
	// ErrLocked means the operation needs an Unlocked Vault.
	ErrLocked = errors.New("vault: Locked")
	// ErrMirrorAhead means the Mirror holds Journal Records the drive
	// doesn't, so it is left alone until `obsignet restore` (ADR-0011).
	ErrMirrorAhead = errors.New("the Mirror's Journal is ahead of the Storage Backend's; it is left untouched (run `obsignet restore` if the Storage Account was lost)")
	// ErrMirrorDiverged means the Mirror's Journal isn't an earlier copy of
	// the drive's, as after Unlocking on a new Storage Account without
	// `obsignet restore`, so it is left alone too.
	ErrMirrorDiverged = errors.New("the Mirror's Journal doesn't match the Storage Backend's; it is left untouched (run `obsignet restore` if the Storage Account was lost)")
)

// Vault holds the Locked/Unlocked state and, while Unlocked, the Master Key.
type Vault struct {
	keyChecks       keys.KeyChecks
	unlockKeys      func() ([]hpke.PrivateKey, error)
	twoRootKeys     func(keys.MasterKeys) ([]byte, error)
	newBackend      func(keys.MasterKeys) storage.Backend
	newStaging      func(key keys.MasterKeys, compartment string) (*staging.Staging, error)
	compartmentsDir string
	writeKeyChecks  func(keys.KeyChecks) error
	writeKeyCheckC  func([]byte) error
	passkeyPath     string
	shredInterval   time.Duration
	resealPause     time.Duration
	resealRetry     time.Duration
	newMirror       func(keys.MasterKeys) storage.Backend
	accountsRunner  *accounts.Runner
	google          *GoogleClient
	telegram        TelegramSignIns
	backendRemoved  func() bool
	removeBackend   func() error
	cache           *cache.Cache
	now             func() time.Time
	repairSettle    time.Duration

	mu        sync.Mutex
	key       *guard.Secret
	transport []byte
	seed      *guard.Secret
	sessions  *session.Store
	keyB      *guard.Secret
	newKeyC   *guard.Secret
	keyC      *guard.Secret
	failures  map[string]*failure

	browsing      browsing
	placingMu     sync.Mutex
	googlePending map[string]pendingGoogle
	signIns       map[string]pendingSignIn

	unlocked *unlocked
}

type unlocked struct {
	disconnect     func()
	connection     string
	backendAs      index.Login
	throttled      storage.Throttled
	drive          *drive.Drive
	files          *files.Files
	uploads        *upload.Table
	index          string
	building       Progress
	mirror         string
	mirrored       *Archived
	mirrorShredded map[string]bool
	accounts       *accounts.Open
	repaired       map[string]files.Report
	opening        bool
	openErr        error
	journalOn      []string
	resealing      string

	withoutBackend bool

	period       context.Context
	sharing      storage.Sharing
	compartments []*space
	closed       []compartment.Closed
	closers      []func()
}

type space struct {
	*compartment.Compartment
	files   *files.Files
	uploads *upload.Table
	stop    context.CancelFunc
}

// Config is what a Vault is made from.
type Config struct {
	// KeyChecks are the key checks written by `obsignet init`, empty if the
	// drive has not been initialised.
	KeyChecks keys.KeyChecks
	// UnlockKeys reads the Unlock Keys each time they are needed: A, then B
	// once a two-root drive has one (#247).
	UnlockKeys func() ([]hpke.PrivateKey, error)
	// TwoRootKeys, at each Unlock of a two-root drive, makes transport key
	// pairs A and B and Unlock Key B if they are missing, and returns the
	// pairs' seeds, A's then B's (#247).
	TwoRootKeys func(keys.MasterKeys) ([]byte, error)
	// NewBackend makes the Storage Backend connection opened on each Unlock.
	NewBackend func(keys.MasterKeys) storage.Backend
	// NewStaging opens Staging alongside the drive, or alongside a
	// Compartment when compartment is its ID.
	NewStaging func(key keys.MasterKeys, compartment string) (*staging.Staging, error)
	// CompartmentsDir holds what each Compartment keeps on disk (ADR-0010).
	CompartmentsDir string
	// WriteKeyChecks saves the key checks when a drive gets Master Key B
	// (#265): key-check-a, then key-check-b, which makes it two-root.
	WriteKeyChecks func(keys.KeyChecks) error
	// WriteKeyCheckC saves key-check-c when the drive gets Master Key C
	// (#299).
	WriteKeyCheckC func([]byte) error
	// UnlockPasskeyPath is where the passkey-sealed Recovery Phrase is kept
	// (ADR-0013).
	UnlockPasskeyPath string
	// NewMirror makes the Mirror's backend connection opened once the drive
	// is open, or is nil for no Mirror (ADR-0011).
	NewMirror func(keys.MasterKeys) storage.Backend
	// Cache is the read cache, or nil for none.
	Cache *cache.Cache
	// Accounts starts the Storage Accounts at each Unlock, or is nil with
	// none listed (#359).
	Accounts *accounts.Runner
	// Google is the Owner's Google OAuth client, for adding Google Drive
	// accounts from the browser (#431); nil without one.
	Google *GoogleClient
	// Telegram begins Telegram sign-ins, for adding Telegram accounts from
	// the browser (#544); nil when Telegram accounts can't run.
	Telegram TelegramSignIns
	// BackendRemoved says whether the Owner has removed Telegram, the
	// drive's own, so the drive opens without it (#545); nil for never.
	BackendRemoved func() bool
	// RemoveBackend forgets Telegram on the Gateway for good once the Owner
	// removes it (#545); nil when it can't be removed.
	RemoveBackend func() error
}

// New returns a Locked Vault.
func New(config Config) *Vault {
	return &Vault{
		keyChecks:       config.KeyChecks,
		unlockKeys:      config.UnlockKeys,
		twoRootKeys:     config.TwoRootKeys,
		newBackend:      config.NewBackend,
		newStaging:      config.NewStaging,
		compartmentsDir: config.CompartmentsDir,
		writeKeyChecks:  config.WriteKeyChecks,
		writeKeyCheckC:  config.WriteKeyCheckC,
		passkeyPath:     config.UnlockPasskeyPath,
		shredInterval:   shredInterval,
		resealPause:     resealPause,
		resealRetry:     resealRetry,
		newMirror:       config.NewMirror,
		cache:           config.Cache,
		accountsRunner:  config.Accounts,
		google:          config.Google,
		telegram:        config.Telegram,
		backendRemoved:  config.BackendRemoved,
		removeBackend:   config.RemoveBackend,
		now:             time.Now,
		repairSettle:    time.Minute,
		failures:        map[string]*failure{},
	}
}

func (vault *Vault) current() *unlocked {
	if vault.unlocked != nil {
		return vault.unlocked
	}
	return vault.newUnlocked()
}

func (vault *Vault) newUnlocked() *unlocked {
	return &unlocked{connection: "disconnected", index: "not loaded", mirror: mirrorOff(vault.newMirror)}
}

func mirrorOff(newMirror func(keys.MasterKeys) storage.Backend) string {
	if newMirror == nil {
		return "off"
	}
	return "disconnected"
}

func (u *unlocked) backendState() accounts.State {
	archive, archiving := u.accounts.Archive()
	archived := archiving && archive == placement.Overflow
	backend := accounts.State{ID: placement.Overflow, Room: u.accounts.BackendRoom(), Limit: u.accounts.BackendLimit(), Draining: u.accounts.Draining(placement.Overflow) && !archived, Archive: archived, Removed: u.accounts.Removed(placement.Overflow), State: "ok"}
	if !strings.HasPrefix(u.connection, "connected") && !backend.Removed {
		backend.State = "error: " + u.connection
	}
	return backend
}

// Status is what /status reports.
type Status struct {
	Locked  bool
	Storage string
	Index   string
	Mirror  string
	Stuck   int
	// Waits are the slow-downs each account was answered with this
	// Unlocked period, by account ID, Telegram's under "" (#474).
	Waits map[string]storage.Waits
	// Staged is what Staging holds, drive and Compartments together; Cap is
	// each one's (#342).
	Staged staging.Usage
	// Phrases is how many Recovery Phrases Unlock takes: 2, or 1 until
	// migrated.
	Phrases int
	// Reseal is the re-seal into format 2 on a migrated drive: "" until it
	// starts, what is left, or "done".
	Reseal string
	// Secure is the secure Compartments' state: "open", "closed", or "" with
	// no Master Key C.
	Secure string
	// Building is how far the Index has got while it is "rebuilding".
	Building Progress
	// Accounts are the Storage Accounts while Unlocked (#359), and
	// ProtectedRoom how much more can be Stored coded over them.
	Accounts      []accounts.State
	ProtectedRoom int64
	// AddTypes are the types of Storage Account that can be added from the
	// browser while the sidecar runs: "drive" with a Google OAuth client
	// set (#431), "koofr" (#555), and "telegram" with its sidecar (#544).
	AddTypes []string
	// LessProtected is how many Versions, drive and Compartments, the
	// repair pass last left less protected than their scheme (#362); nil
	// until it has run.
	LessProtected *int
	// Counting says the figures that come from repair passes aren't in
	// yet: some space on the accounts hasn't been counted since Unlock
	// (#461).
	Counting bool
	// Held is how many bytes each account holds, drive and Compartments,
	// as the repair pass last counted: what is left on a draining one (#363).
	Held map[string]int64
	// Bytes is how many bytes the files, drive and Compartments, take
	// before coding, as the repair pass last counted.
	Bytes int64
	// MirrorArchive says the Mirror goes to the archive account (#546).
	MirrorArchive bool
	// Mirrored is what the Mirror keeps on the archive account (#546), nil
	// unless the Mirror goes there and a pass has finished.
	Mirrored *Archived
	// Archived is what the archive account holds of archived files (#547),
	// as the repair pass last counted; nil before it has.
	Archived *files.Archived
	// Moving is what is not on the Storage Accounts yet (#445); nil when
	// everything is, or without accounts.
	Moving *Moving
}

// Moving is what is still to move onto the Storage Accounts (#445).
type Moving struct {
	// JournalOn is the Journal Accounts the drive's Journal is on, or nil
	// while it is on Telegram, to move at the next Unlock.
	JournalOn []string
	// CompartmentsOn of Compartments are on the accounts.
	CompartmentsOn, Compartments int
	// FilesMoved of Files Versions are on the accounts, as the repair pass
	// last counted; Files is 0 until it has run.
	FilesMoved, Files int
}

// Progress is the step rebuilding the Index is on: "moving", "snapshot"
// or "journal". Done of Total counts the Journal records
// replayed; Total is 0 for the other steps, which can't be counted.
type Progress struct {
	Step        string
	Done, Total int
}

func inOrder(states []accounts.State, order []string) []accounts.State {
	rooms := make([]placement.Account, len(states))
	for i, state := range states {
		rooms[i] = placement.Account{ID: state.ID, Room: state.Room}
	}
	ordered := make([]accounts.State, 0, len(states))
	for _, room := range placement.Ordered(rooms, order) {
		ordered = append(ordered, states[slices.IndexFunc(states, func(state accounts.State) bool { return state.ID == room.ID })])
	}
	return ordered
}

func (vault *Vault) Status() Status {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u := vault.current()
	status := Status{Locked: vault.key == nil, Phrases: vault.keyChecks.Phrases(), Storage: u.connection, Index: u.index, Mirror: u.mirror, Mirrored: u.mirrored, Reseal: u.resealing, Secure: vault.secureState()}
	status.Waits = map[string]storage.Waits{}
	if u.accounts != nil {
		status.Waits = u.accounts.Waits()
	}
	if u.throttled != nil {
		if waits := u.throttled.Waits(); waits.Count > 0 {
			status.Waits[placement.Overflow] = waits
		}
	}
	if u.index == "rebuilding" {
		status.Building = u.building
	}
	if u.accounts != nil {
		scheme := placement.Default
		if u.files != nil {
			scheme = u.files.Scheme()
		}
		backend := u.backendState()
		backend.Email = u.backendAs.Login
		status.Accounts = u.accounts.States()
		if !u.withoutBackend || u.files != nil && slices.Contains(u.files.Removed(), placement.Overflow) {
			status.Accounts = append([]accounts.State{backend}, status.Accounts...)
		}
		status.Accounts = u.named(status.Accounts)
		status.ProtectedRoom = u.accounts.ProtectedRoom(scheme)
	}
	status.AddTypes = vault.addTypes(u)
	if u.allReported() {
		total := 0
		status.Held = map[string]int64{}
		for _, report := range u.repaired {
			total += report.LessProtected
			for account, bytes := range report.Held {
				status.Held[account] += bytes
			}
			status.Bytes += report.Bytes
		}
		status.LessProtected = &total
		if drive, ok := u.repaired[""]; ok {
			status.Archived = &drive.OnArchive
		}
	}
	if u.accounts != nil && u.files != nil {
		status.Counting = u.counting()
		status.Moving = u.moving()
	}
	add := func(space *files.Files) {
		status.Stuck += space.Stuck()
		staged := space.Staged()
		status.Staged.Versions += staged.Versions
		status.Staged.Bytes += staged.Bytes
		status.Staged.Cap = staged.Cap
	}
	if u.files != nil {
		add(u.files)
		status.MirrorArchive = u.files.MirrorToArchive()
	}
	for _, each := range u.compartments {
		add(each.files)
	}
	return status
}

// TransportPublicKey is the key browsers wrap their Session Secret to
// (ADR-0006). Only an Unlocked Vault has one.
func (vault *Vault) TransportPublicKey() ([]byte, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.transport == nil {
		return nil, ErrLocked
	}
	return vault.transport, nil
}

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

func (vault *Vault) keyFor(session opened) (keys.MasterKeys, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.key == nil {
		return keys.MasterKeys{}, ErrLocked
	}
	key := vault.masterKey()
	if !session.secure {
		return key, nil
	}
	if vault.keyC == nil {
		key.Clear()
		return keys.MasterKeys{}, ErrSecureClosed
	}
	return key.WithC(keys.MasterKeyC(vault.keyC.Bytes())), nil
}

func (vault *Vault) masterKey() keys.MasterKeys {
	if vault.key == nil {
		return keys.MasterKeys{}
	}
	return keys.MasterKeysFrom(vault.key.Bytes())
}
