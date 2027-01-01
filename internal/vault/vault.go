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
	"strings"
	"sync"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/cache"
	"obsignet/internal/compartment"
	"obsignet/internal/drive"
	"obsignet/internal/files"
	"obsignet/internal/guard"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/session"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
	"obsignet/internal/upload"
)

const (
	tidyInterval = 24 * time.Hour
	// mirrorInterval is how often the Mirror is reconciled, or reconnected,
	// besides after each alteration.
	mirrorInterval = 5 * time.Minute
	// shredInterval is how often each Compartment is checked for a Shred
	// done in the Storage Backend, besides after any failed read or write.
	shredInterval = 10 * time.Minute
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
	keyChecks       keys.KeyChecks // empty until `obsignet init` has run; guarded by mu once Unlocked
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
	newMirror       func(keys.MasterKeys) storage.Backend // nil for no Mirror
	accountsRunner  *accounts.Runner                      // nil with no Storage Accounts
	google          *GoogleClient
	cache           *cache.Cache // nil for none
	now             func() time.Time
	// repairSettle is how long the repair pass waits after the drive
	// opens, or an account's state changes, before it runs (#362): long
	// enough for the rest to have started too.
	repairSettle time.Duration

	mu        sync.Mutex
	key       *guard.Secret  // the Master Key, nil while Locked
	transport []byte         // the transport public key, nil while Locked
	seed      *guard.Secret  // the transport key pairs' seeds, one or A's then B's, nil while Locked (#204, #247)
	sessions  *session.Store // browser sessions, nil while Locked
	keyB      *guard.Secret  // a new Master Key B waiting to be confirmed (#265), or nil
	newKeyC   *guard.Secret  // a new Master Key C waiting to be confirmed (#299), or nil
	keyC      *guard.Secret  // Master Key C while the secure Compartments are open, else nil
	failures  map[string]*failure

	browsing  browsing   // when a file was last opened, for the repair pass to keep out of the way (#473)
	placingMu sync.Mutex // one Compartment Journal move at a time (#424)
	// googlePending are the Google sign-ins begun and not yet back (#431),
	// by their OAuth state.
	googlePending map[string]pendingGoogle

	unlocked *unlocked
}

type unlocked struct {
	disconnect func()            // ends the Storage Backend connection
	connection string            // "disconnected", "connecting", "connected as ..." or an error
	throttled  storage.Throttled // this Unlocked period's Backend, if it can be told to slow down (#474)
	drive      *drive.Drive      // the opened drive, nil until the Index is rebuilt
	files      *files.Files      // the drive with its Staged Versions, nil with drive
	uploads    *upload.Table     // the uploads in progress, nil with drive
	index      string            // "not loaded", "rebuilding", "ready ..." or an error
	building   Progress          // how far "rebuilding" has got (#315)
	mirror     string            // "off", "disconnected", "connecting", "up to date", "N behind" or an error
	accounts   *accounts.Open    // the Storage Accounts, while the drive is open
	// repaired is, by space ("" for the drive), what the repair pass last
	// left (#362).
	repaired  map[string]files.Report
	opening   bool     // the Compartments are still opening after Unlock (#459)
	openErr   error    // why they couldn't be found, if so
	journalOn []string // the Journal Accounts the drive's Journal is on, nil while on Telegram (#445)
	resealing string   // the re-seal into format 2 (#266): "" until it starts, what is left, or "done"

	period       context.Context      // this Unlocked period, nil without a Storage Backend
	sharing      storage.Sharing      // nil if the Storage Backend can't share
	compartments []*space             // opened with drive
	closed       []compartment.Closed // the secure Compartments while Master Key C is not given (#300)
	closers      []func()             // Staging to close at Lock, so no Staging key outlives it
}

// space is an opened Compartment with its Staging on top and its uploads.
type space struct {
	*compartment.Compartment
	files   *files.Files
	uploads *upload.Table
	stop    context.CancelFunc // ends its background work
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

// Status is what /status reports.
type Status struct {
	Locked  bool
	Storage string // the Storage Backend connection
	Index   string
	Mirror  string
	Stuck   int // Staged Versions Storing has set aside, drive and Compartments (#199)
	// Waits are the slow-downs each account was answered with this
	// Unlocked period, by account ID, Telegram's under "" (#474).
	Waits map[string]storage.Waits
	// Staged is what Staging holds, drive and Compartments together; Cap is
	// each one's (#342).
	Staged  staging.Usage
	Phrases int    // how many Recovery Phrases Unlock takes: 2, or 1 until migrated (#246)
	Reseal  string // the re-seal into format 2 on a migrated drive (#266), "" until it starts
	Secure  string // the secure Compartments: "open", "closed", or "" with no Master Key C (#299)
	// Building is how far the Index has got while it is "rebuilding".
	Building Progress
	// Accounts are the Storage Accounts while Unlocked (#359), and
	// ProtectedRoom how much more can be Stored coded over them.
	Accounts      []accounts.State
	ProtectedRoom int64
	// AddGoogle says whether Google Drive accounts can be added from the
	// browser (#431): a Google OAuth client is set, and the sidecar runs.
	AddGoogle bool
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

func (vault *Vault) Status() Status {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u := vault.current()
	status := Status{Locked: vault.key == nil, Phrases: vault.keyChecks.Phrases(), Storage: u.connection, Index: u.index, Mirror: u.mirror, Reseal: u.resealing, Secure: vault.secureState()}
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
		// Telegram first, an account with unlimited room (#438).
		backend := accounts.State{ID: placement.Overflow, Room: u.accounts.BackendRoom(), Limit: u.accounts.BackendLimit(), Draining: u.accounts.Draining(placement.Overflow), State: "ok"}
		if !strings.HasPrefix(u.connection, "connected") {
			backend.State = "error: " + u.connection
		}
		status.Accounts = append([]accounts.State{backend}, u.accounts.States()...)
		if u.files != nil {
			emails, names := u.files.Emails(), u.files.Names()
			for i := range status.Accounts {
				status.Accounts[i].Email = emails[status.Accounts[i].ID] // which Google account (#452)
				status.Accounts[i].Name = names[status.Accounts[i].ID]   // (#457)
			}
		}
		status.ProtectedRoom = u.accounts.ProtectedRoom(scheme)
	}
	status.AddGoogle = vault.google != nil && u.accounts != nil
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
		vault.sessions.Destroy() // every Session Secret is wiped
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
	vault.closeSecure()
	vault.closeDrive()
}

// closeDrive disconnects and closes the drive, its Staging and Compartments.
// Callers hold mu.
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

// keyFor is the key a session's requests work with: the Master Keys, with
// Master Key C for a secure Compartment's. Clear it when done.
func (vault *Vault) keyFor(session opened) (keys.MasterKeys, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.key == nil {
		return keys.MasterKeys{}, ErrLocked // Locked since the request began (#219)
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

// masterKey copies the Master Keys out of pinned memory. Clear the copy when
// done with it. Callers hold mu, and the Vault is Unlocked.
func (vault *Vault) masterKey() keys.MasterKeys {
	if vault.key == nil {
		return keys.MasterKeys{}
	}
	return keys.MasterKeysFrom(vault.key.Bytes())
}
