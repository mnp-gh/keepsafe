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
	journalDir      string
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
	stuckFirst      time.Duration
	journalStall    time.Duration
	chunkMemory     *files.Memory

	mu        sync.Mutex
	key       *guard.Secret
	transport []byte
	seed      *guard.Secret
	sessions  *session.Store
	keyB      *guard.Secret
	newKeyC   *guard.Secret
	keyC      *guard.Secret
	failures  map[string]*failure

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
	backend        storage.Backend
	speedTests     map[string]SpeedTest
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
	passFailed     map[string]string
	moves          map[moveKey][]sample
	working        map[moveKey]int
	pace           *files.Pace
	urged          chan struct{}
	opening        bool
	openErr        error
	journalOn      []string
	driveJournal   *driveJournal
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
	place   chan struct{}

	journalMove *Movement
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
	// JournalStagingDir is where the drive's Journal stages its records
	// before they go up (ADR-0018); empty to write them straight to the
	// Journal Store.
	JournalStagingDir string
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
		journalDir:      config.JournalStagingDir,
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
		stuckFirst:      5 * time.Minute,
		journalStall:    5 * time.Minute,
		chunkMemory:     files.NewMemory(),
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
	backend := accounts.State{ID: placement.Overflow, Journal: slices.Contains(u.journalOn, placement.Overflow), Room: u.accounts.BackendRoom(), Limit: u.accounts.BackendLimit(), Draining: u.accounts.Draining(placement.Overflow) && !archived, Archive: archived, Removed: u.accounts.Removed(placement.Overflow), State: "ok"}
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
	// Speeds are the accounts transferring now and how fast, and SpeedTests
	// the last test of each, by account ID (#615).
	Speeds     map[string]storage.Rate
	SpeedTests map[string]SpeedTest
	// JournalWanted are the accounts marked to keep the drive's Journal,
	// those still to get their copy too, Telegram's as "" (#554); nil until
	// the Owner first chooses.
	JournalWanted []string
	// CompartmentJournals are the accounts that keep an open Compartment's
	// Journal, which bars removing them (#554).
	CompartmentJournals map[string]bool
	// Staged is what Staging holds, drive and Compartments together; Cap is
	// each one's (#342).
	Staged staging.Usage
	// Saving is what the Journals, drive and Compartments together, have
	// staged and not yet saved to their Journal Stores (ADR-0018).
	Saving journal.Saving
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
	// Cold is what the archive account holds of cold files (#548), and
	// ColdMonths the cold tier's period, 0 while it is off.
	Cold       *files.Archived
	ColdMonths int
	// Moving is every movement now (#445, #574); empty when nothing
	// moves, or without accounts.
	Moving []Movement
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

func (u *unlocked) waits() map[string]storage.Waits {
	waits := map[string]storage.Waits{}
	if u.accounts != nil {
		waits = u.accounts.Waits()
	}
	if u.throttled != nil {
		if each := u.throttled.Waits(); each.Count+each.Timeouts > 0 {
			waits[placement.Overflow] = each
		}
	}
	return waits
}

func (vault *Vault) Status() Status {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u := vault.current()
	status := Status{Locked: vault.key == nil, Phrases: vault.keyChecks.Phrases(), Storage: u.connection, Index: u.index, Mirror: u.mirror, Mirrored: u.mirrored, Reseal: u.resealing, Secure: vault.secureState()}
	status.Waits, status.Speeds, status.SpeedTests = u.waits(), u.speeds(), u.speedTested()
	status.Waits, status.JournalWanted, status.CompartmentJournals = u.waits(), u.journalWanted(), u.compartmentJournalsOn()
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
			status.Archived, status.Cold = &drive.OnArchive, &drive.OnCold
		}
	}
	if u.accounts != nil && u.files != nil {
		status.Counting = u.counting()
		status.Moving = u.movements(status.Waits, time.Now())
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
		status.MirrorArchive, status.ColdMonths = u.files.MirrorToArchive(), u.files.ColdMonths()
	}
	for _, each := range u.compartments {
		add(each.files)
	}
	status.Saving = u.saving()
	return status
}

func (u *unlocked) journals() []*journal.Journal {
	var journals []*journal.Journal
	if u.drive != nil {
		journals = append(journals, u.drive.Journal)
	}
	for _, each := range u.compartments {
		journals = append(journals, each.Drive.Journal)
	}
	return journals
}

func (u *unlocked) saving() journal.Saving {
	var all journal.Saving
	for _, each := range u.journals() {
		saving := each.Saving()
		all.Records += saving.Records
		if saving.Records > 0 && (all.Since.IsZero() || saving.Since.Before(all.Since)) {
			all.Since = saving.Since
		}
		if all.Stopped == nil {
			all.Stopped = saving.Stopped
		}
	}
	return all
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
