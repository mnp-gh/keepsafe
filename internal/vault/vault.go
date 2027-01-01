// Package vault holds the Gateway's Locked/Unlocked state: the Master Key,
// the browser sessions, the opened drive with its Staging, and the work that
// runs in the background while Unlocked: Storing and the daily Tidy. A Vault starts
// Locked, holding no key. Every operation that needs a key happens here, so
// no key ever leaves the Vault; the HTTP layer only asks.
package vault

import (
	"context"
	"crypto/hpke"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/cache"
	"obsignet/internal/compartment"
	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/files"
	"obsignet/internal/guard"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/mirror"
	"obsignet/internal/placement"
	"obsignet/internal/progress"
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

	disconnect func()            // ends the Storage Backend connection, nil while Locked
	connection string            // "disconnected", "connecting", "connected as ..." or an error
	throttled  storage.Throttled // this Unlocked period's Backend, if it can be told to slow down (#474)
	browsing   browsing          // when a file was last opened, for the repair pass to keep out of the way (#473)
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
	placingMu sync.Mutex // one Compartment Journal move at a time (#424)
	opening   bool       // the Compartments are still opening after Unlock (#459)
	openErr   error      // why they couldn't be found, if so
	journalOn []string   // the Journal Accounts the drive's Journal is on, nil while on Telegram (#445)
	// googlePending are the Google sign-ins begun and not yet back (#431),
	// by their OAuth state.
	googlePending map[string]pendingGoogle
	resealing     string // the re-seal into format 2 (#266): "" until it starts, what is left, or "done"

	period       context.Context      // this Unlocked period, nil while Locked
	sharing      storage.Sharing      // nil while Locked, or if the Storage Backend can't share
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
		connection:      "disconnected",
		index:           "not loaded",
		mirror:          mirrorOff(config.NewMirror),
	}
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
	status := Status{Locked: vault.key == nil, Phrases: vault.keyChecks.Phrases(), Storage: vault.connection, Index: vault.index, Mirror: vault.mirror, Reseal: vault.resealing, Secure: vault.secureState()}
	status.Waits = map[string]storage.Waits{}
	if vault.accounts != nil {
		status.Waits = vault.accounts.Waits()
	}
	if vault.throttled != nil {
		if waits := vault.throttled.Waits(); waits.Count > 0 {
			status.Waits[placement.Overflow] = waits
		}
	}
	if vault.index == "rebuilding" {
		status.Building = vault.building
	}
	if vault.accounts != nil {
		scheme := placement.Default
		if vault.files != nil {
			scheme = vault.files.Scheme()
		}
		// Telegram first, an account with unlimited room (#438).
		telegram := accounts.State{ID: placement.Overflow, Room: vault.accounts.TelegramRoom(), Limit: vault.accounts.TelegramLimit(), Draining: vault.accounts.Draining(placement.Overflow), State: "ok"}
		if !strings.HasPrefix(vault.connection, "connected") {
			telegram.State = "error: " + vault.connection
		}
		status.Accounts = append([]accounts.State{telegram}, vault.accounts.States()...)
		if vault.files != nil {
			emails, names := vault.files.Emails(), vault.files.Names()
			for i := range status.Accounts {
				status.Accounts[i].Email = emails[status.Accounts[i].ID] // which Google account (#452)
				status.Accounts[i].Name = names[status.Accounts[i].ID]   // (#457)
			}
		}
		status.ProtectedRoom = vault.accounts.ProtectedRoom(scheme)
	}
	status.AddGoogle = vault.google != nil && vault.accounts != nil
	if vault.allReported() {
		total := 0
		status.Held = map[string]int64{}
		for _, report := range vault.repaired {
			total += report.LessProtected
			for account, bytes := range report.Held {
				status.Held[account] += bytes
			}
			status.Bytes += report.Bytes
		}
		status.LessProtected = &total
	}
	if vault.accounts != nil && vault.files != nil {
		status.Counting = vault.counting()
		status.Moving = vault.moving()
	}
	add := func(space *files.Files) {
		status.Stuck += space.Stuck()
		staged := space.Staged()
		status.Staged.Versions += staged.Versions
		status.Staged.Bytes += staged.Bytes
		status.Staged.Cap = staged.Cap
	}
	if vault.files != nil {
		add(vault.files)
	}
	for _, each := range vault.compartments {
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
	if vault.disconnect != nil {
		vault.disconnect()
		vault.disconnect = nil
	}
	vault.connection, vault.throttled = "disconnected", nil
	for _, close := range vault.closers {
		close()
	}
	vault.closers = nil
	vault.drive, vault.files, vault.uploads, vault.accounts = nil, nil, nil, nil
	vault.period, vault.sharing, vault.compartments, vault.closed = nil, nil, nil, nil
	vault.index = "not loaded"
	vault.mirror = mirrorOff(vault.newMirror)
	vault.resealing = ""
}

// connect opens the Storage Backend connection for this Unlocked period,
// then the drive. Callers hold mu.
func (vault *Vault) connect(key keys.MasterKeys) {
	if vault.newBackend == nil {
		return
	}
	backend := vault.newBackend(key)
	vault.throttled, _ = backend.(storage.Throttled)
	ctx, cancel := context.WithCancel(context.Background())
	vault.disconnect, vault.period = cancel, ctx
	vault.connection = "connecting"
	go func() {
		defer func() { key = keys.MasterKeys{} }() // this copy only lives until the drive is open
		err := backend.Run(ctx, func(account string) {
			vault.setConnection(ctx, "connected as "+account)
			vault.openDrive(ctx, backend, key)
			key = keys.MasterKeys{}
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("Storage Backend: %v", err)
			vault.setConnection(ctx, "error: "+err.Error())
		}
	}()
}

// setConnection records the connection state unless this Unlocked period is
// already over.
func (vault *Vault) setConnection(ctx context.Context, state string) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		vault.connection = state
	}
}

// openDrive opens Staging, rebuilds the Index from the Storage Backend and
// cleans up after it, then starts Storing, the daily Tidy and the deletion
// of idle uploads. Staging closes, and every upload in progress is deleted,
// when this Unlocked period ends.
func (vault *Vault) openDrive(ctx context.Context, backend storage.Backend, key keys.MasterKeys) {
	vault.setDrive(ctx, "rebuilding", nil, nil, nil)
	staged, err := vault.newStaging(key, "")
	if err != nil {
		log.Printf("Staging: %v", err)
		vault.setDrive(ctx, "error: Staging: "+err.Error(), nil, nil, nil)
		return
	}
	vault.closeAtLock(ctx, staged.Close)
	var stagedVersions []content.Version
	for _, version := range staged.Versions() {
		stagedVersions = append(stagedVersions, version.Version)
	}
	sharing, _ := backend.(storage.Sharing)
	if vault.cache != nil {
		backend = vault.cache.Backend(backend, key.ContentStoreName())
	}
	var accountStores content.AccountStores
	var journalAccounts map[string]storage.NamedStore
	var open *accounts.Open
	if vault.accountsRunner != nil {
		open = vault.accountsRunner.Start(ctx, key)
		vault.mu.Lock()
		if ctx.Err() == nil {
			vault.accounts = open
		}
		vault.mu.Unlock()
		go open.Run(ctx) // drops them from the sidecar at Lock
		accountStores = open.Stores(key.ContentStoreName())
		if vault.cache != nil {
			accountStores = content.CachedAccounts(accountStores, key.ContentStoreName(), vault.cache.Store) // (#463)
		}
		journalAccounts = open.JournalStores(key.JournalStoreName())
	}
	journalHome, journalOn, err := drive.JournalHome(vault.reporting(ctx, ""), backend, key, journalAccounts)
	vault.mu.Lock()
	vault.journalOn = journalOn
	vault.mu.Unlock()
	var opened *drive.Drive
	if err == nil {
		opened, err = drive.OpenWithAccounts(vault.reporting(ctx, ""), backend, accountStores, journalHome, key, stagedVersions)
	}
	if err != nil {
		log.Printf("Index: %v", err)
		vault.setDrive(ctx, "error: "+err.Error(), nil, nil, nil)
		return
	}
	vault.mu.Lock()
	if ctx.Err() == nil {
		vault.sharing, vault.opening, vault.openErr = sharing, true, nil
	}
	vault.mu.Unlock()
	state := "ready"
	go vault.check(ctx, opened)
	if vault.newMirror != nil {
		wake := make(chan struct{}, 1)
		opened.Recorded = func() {
			select {
			case wake <- struct{}{}:
			default: // a pass is already due
			}
		}
		go vault.keepMirror(ctx, vault.newMirror(key), key.ContentStoreName(), key.JournalStoreName(), opened, journalHome, wake)
	}
	withStaging, uploads := files.New(opened, staged), upload.New()
	withStaging.Source = vault.source
	if open != nil {
		withStaging.Placement = open
		open.SetRemoved(opened.Index.Removed())
		open.SetLimits(opened.Index.Limits())
		open.SetDrained(opened.Index.Drained())
		if vault.google != nil {
			go vault.knowEmails(ctx, open, withStaging) // for accounts added before #452
		}
		go vault.keepRepaired(ctx, "", withStaging, open.Changed)
	}
	vault.setDrive(ctx, state, opened, withStaging, uploads)
	go vault.openCompartments(ctx, sharing, key, opened, stagedVersions)
	go vault.tidyDaily(ctx, opened)
	go withStaging.Run(ctx)
	go uploads.Run(ctx)
}

// openCompartments opens the Compartments once the drive is ready, in the
// background of an Unlock (#459): until it is done, what asks for one is
// told to wait. It then drops from the read cache what nothing refers to.
func (vault *Vault) openCompartments(ctx context.Context, sharing storage.Sharing, key keys.MasterKeys, opened *drive.Drive, stagedVersions []content.Version) {
	var found []*compartment.Compartment
	var closed []compartment.Closed
	if sharing != nil {
		local := vault.local(key)
		local.Homes = opened.Index.Homes()
		var err error
		if found, closed, err = compartment.Find(ctx, sharing, key, local); err != nil {
			if ctx.Err() == nil {
				log.Printf("Compartments: %v", err)
				vault.mu.Lock()
				if vault.period == ctx {
					vault.openErr = err
				}
				vault.mu.Unlock()
			}
			found, closed = nil, nil
		} else if err := compartment.Vanished(ctx, sharing, key, vault.local(key), found); err != nil {
			log.Printf("Compartments: %v", err)
		}
	}
	var spaces []*space
	for _, each := range found {
		spaces = append(spaces, vault.openSpace(ctx, each))
	}
	vault.mu.Lock()
	if vault.period == ctx && ctx.Err() == nil {
		vault.compartments, vault.closed, vault.opening = spaces, closed, false
	}
	vault.mu.Unlock()
	vault.openClosed(ctx)   // if phrase C was typed while they were opening
	if vault.cache != nil { // a crash between a Purge and its cache removal leaves nothing behind
		referenced := map[string]bool{}
		keep := func(store cacheIDs, versions []content.Version) {
			for _, version := range versions {
				for _, chunk := range version.Objects() {
					for _, key := range store.keys(chunk) {
						referenced[key] = true
					}
				}
			}
		}
		keep(cacheIDs{key.ContentStoreName(), key.ContentStoreName()}, append(opened.Index.Versions(), stagedVersions...))
		for _, each := range found {
			ids := cacheIDs{each.ContentStore(), each.PiecesName()}
			keep(ids, each.Drive.Index.Versions())
			for _, version := range each.Staging.Versions() {
				keep(ids, []content.Version{version.Version})
			}
		}
		vault.cache.Keep(referenced)
	}
	if key.Two() {
		go vault.keepResealing(ctx, opened) // the Compartments' too, now they're open
	}
	vault.placeJournals(ctx, spaces)
}

// closeAtLock has Lock call close before it returns, or calls it now if the
// Unlocked period ctx belongs to is already over.
func (vault *Vault) closeAtLock(ctx context.Context, close func()) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() != nil {
		close()
		return
	}
	vault.closers = append(vault.closers, close)
}

// local is where Compartments keep what they hold on the Gateway's disk.
func (vault *Vault) local(key keys.MasterKeys) compartment.Local {
	local := compartment.Local{Dir: vault.compartmentsDir, Staging: func(id string) (*staging.Staging, error) { return vault.newStaging(key, id) }}
	if vault.cache != nil {
		local.Cache = vault.cache.Store
	}
	vault.mu.Lock()
	if vault.accounts != nil {
		local.Accounts = vault.accounts
	}
	vault.mu.Unlock()
	return local
}

// openSpace starts a Compartment's Storing, daily Tidy and deletion of idle
// uploads, as openDrive does for the drive, until this Unlocked period ends.
func (vault *Vault) openSpace(ctx context.Context, opened *compartment.Compartment) *space {
	vault.closeAtLock(ctx, opened.Staging.Close)
	ctx, stop := context.WithCancel(ctx)
	context.AfterFunc(ctx, opened.Staging.Close) // a Shred stops it before Lock
	each := &space{Compartment: opened, files: files.New(opened.Drive, opened.Staging), uploads: upload.New(), stop: stop}
	each.files.Source = vault.source
	vault.mu.Lock()
	if opened.OnAccounts() && vault.accounts != nil {
		each.files.Placement = vault.accounts // shares the drive's view of the room left
		go vault.keepRepaired(ctx, opened.ID, each.files, vault.accounts.Changed)
	}
	vault.mu.Unlock()
	go func() {
		if err := opened.Drive.Check(ctx); err != nil && ctx.Err() == nil { // in the background, as the drive's (#455)
			log.Printf("Compartment %s: checking stored files: %v", opened.ID, err)
		}
	}()
	go vault.tidyDaily(ctx, opened.Drive)
	go each.files.Run(ctx)
	go each.uploads.Run(ctx)
	go vault.watchShred(ctx, each)
	return each
}

// watchShred checks every few minutes, and after any failed read or write,
// whether the Compartment's Journal Store was deleted in the Storage
// Backend. If so it deletes what is left there and on this disk.
func (vault *Vault) watchShred(ctx context.Context, each *space) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-each.Failed():
		case <-time.After(vault.shredInterval):
		}
		vault.mu.Lock()
		sharing, period := vault.sharing, vault.period
		vault.mu.Unlock()
		if period == nil {
			return // Locked meanwhile
		}
		gone, err := each.Gone(ctx, sharing)
		if err != nil || !gone {
			continue
		}
		log.Printf("Compartment %q was Shredded in the Storage Backend", each.Name())
		vault.dropSpace(each)
		if err := each.Shred(period, sharing, vault.compartmentsDir); err != nil { // its Content Store and local directory
			log.Printf("Compartment %q: %v; the next Unlock retries", each.Name(), err)
		}
		return
	}
}

// dropSpace forgets a Compartment: it leaves the list, its background work
// and Staging stop, and its Chunks leave the read cache.
func (vault *Vault) dropSpace(each *space) {
	vault.mu.Lock()
	vault.compartments = slices.DeleteFunc(vault.compartments, func(listed *space) bool { return listed == each })
	vault.mu.Unlock()
	each.stop()
	each.Staging.Close()
	if vault.cache != nil {
		var keys []string
		ids := cacheIDs{each.ContentStore(), each.PiecesName()}
		for _, version := range each.Drive.Index.Versions() {
			for _, chunk := range version.Objects() {
				keys = append(keys, ids.keys(chunk)...)
			}
		}
		vault.cache.Forget(keys...)
	}
}

// spaceFiles finds a space's Files: the drive's for "", or a Compartment's,
// and whether it is a secure Compartment.
func (vault *Vault) spaceFiles(id string) (*files.Files, bool, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if id == "" {
		if vault.files == nil {
			return nil, false, ErrNotReady
		}
		return vault.files, false, nil
	}
	for _, each := range vault.compartments {
		if each.ID == id {
			return each.files, each.Secure(), nil
		}
	}
	return nil, false, ErrNotFound
}

// source finds the Content Store a copy comes from.
func (vault *Vault) source(id string) (content.Stores, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if id == "" {
		if vault.drive == nil {
			return content.Stores{}, ErrNotReady
		}
		return vault.drive.Content, nil
	}
	for _, each := range vault.compartments {
		if each.ID == id {
			return each.Drive.Content, nil
		}
	}
	return content.Stores{}, storage.ErrStoreGone
}

// tidyDaily Expires and Purges what is due: at once, to catch up on the time
// spent Locked, and then once a day until this Unlocked period ends.
func (vault *Vault) tidyDaily(ctx context.Context, opened *drive.Drive) {
	for {
		if err := opened.Tidy(ctx, vault.now()); err != nil && ctx.Err() == nil {
			log.Printf("Tidy: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(tidyInterval):
		}
	}
}

// repairEvery is how often the repair pass runs (#362), besides after an
// account's state changes.
const repairEvery = 24 * time.Hour

// keepRepaired runs the repair pass over one space's Versions soon after
// it opens, as the accounts start, then daily and soon after an account's
// state changes, until this Unlocked period, or the space, ends.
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
			next = vault.repairSettle // old files still to move: the next batch soon (#445)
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

// moving is what is still to move onto the Storage Accounts, or nil when
// nothing is. Callers hold mu.
func (vault *Vault) moving() *Moving {
	moving := Moving{JournalOn: vault.journalOn, Compartments: len(vault.compartments)}
	for _, each := range vault.compartments {
		if each.OnAccounts() {
			moving.CompartmentsOn++
		}
	}
	old := 0
	for _, report := range vault.repaired {
		moving.Files += report.Versions
		old += report.Old
	}
	moving.FilesMoved = moving.Files - old
	if moving.JournalOn != nil && moving.CompartmentsOn == moving.Compartments && old == 0 && !vault.counting() {
		return nil
	}
	return &moving
}

func (vault *Vault) setRepaired(space string, report *files.Report) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if report == nil {
		delete(vault.repaired, space)
		return
	}
	if vault.repaired == nil {
		vault.repaired = map[string]files.Report{}
	}
	vault.repaired[space] = *report
	if vault.accounts != nil {
		used := map[string]int64{}
		for _, report := range vault.repaired {
			for account, bytes := range report.Held {
				used[account] += bytes
			}
		}
		vault.accounts.SetUsed(used) // what a limit counts against (#443)
	}
}

// counting says whether some space on the accounts hasn't been counted
// yet. Callers hold mu.
func (vault *Vault) counting() bool {
	return vault.files != nil && vault.files.Placing() && !vault.allReported()
}

// allReported says whether every space on the Storage Accounts has had a
// repair pass count it, so their figures add up to the whole (#461):
// until then Status shows none. Callers hold mu.
func (vault *Vault) allReported() bool {
	if len(vault.repaired) == 0 || vault.opening { // the Compartments still to come (#459)
		return false
	}
	if _, ok := vault.repaired[""]; !ok && vault.files != nil && vault.files.Placing() {
		return false
	}
	for _, each := range vault.compartments {
		if _, ok := vault.repaired[each.ID]; !ok && each.files.Placing() {
			return false
		}
	}
	return true
}

// keepMirror connects to the Mirror and reconciles it with the drive
// (ADR-0011): at once, after each alteration, and every few minutes, until
// this Unlocked period ends. A failed pass or connection is retried as often.
func (vault *Vault) keepMirror(ctx context.Context, backend storage.Backend, contentName, journalName string, opened *drive.Drive, journal storage.Store, wake <-chan struct{}) {
	for ctx.Err() == nil {
		vault.setMirror(ctx, "connecting")
		connected, stop := context.WithCancel(ctx)
		err := backend.Run(connected, func(string) {
			go func() {
				for {
					behind, err := reconcile(connected, backend, contentName, journalName, opened, journal)
					switch {
					case err != nil && behind == 0:
						log.Printf("Mirror: %v", err)
						vault.setMirror(connected, "error: "+err.Error())
					case err != nil:
						log.Printf("Mirror: %v", err)
						vault.setMirror(connected, fmt.Sprintf("%d behind, error: %v", behind, err))
					case behind > 0:
						vault.setMirror(connected, fmt.Sprintf("%d behind", behind))
					default:
						vault.setMirror(connected, "up to date")
					}
					select {
					case <-connected.Done():
						return
					case <-wake:
					case <-time.After(mirrorInterval):
					}
				}
			}()
		})
		stop()
		if err != nil && ctx.Err() == nil {
			log.Printf("Mirror: %v", err)
			vault.setMirror(ctx, "error: "+err.Error())
		}
		select {
		case <-ctx.Done():
		case <-time.After(mirrorInterval):
		}
	}
}

// reconcile is one pass: Chunks first, so a Journal Record in the Mirror
// never refers to a Chunk that was skipped for want of time.
func reconcile(ctx context.Context, backend storage.Backend, contentName, journalName string, opened *drive.Drive, journalStore storage.Store) (int, error) {
	toContent, err := backend.Store(ctx, contentName)
	if err != nil {
		return 0, err
	}
	toJournal, err := backend.Store(ctx, journalName)
	if err != nil {
		return 0, err
	}
	// A Mirror ahead of the drive means the drive's Journal is missing or
	// was replaced, as on a new Storage Account: reconciling would delete
	// the Mirror, which may be all that's left of the drive.
	listed, err := journalStore.List(ctx)
	if err != nil {
		return 0, err
	}
	mirroredJournal, err := toJournal.List(ctx)
	if err != nil {
		return 0, err
	}
	if err := mirrorFollows(ctx, journalStore, toJournal, listed, mirroredJournal); err != nil {
		return 0, err
	}
	behind, err := mirror.Reconcile(ctx, opened.Content, toContent, mirror.Chunks(opened.Content, opened.Index.MirroredVersions()))
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return behind, err
	}
	journalBehind, journalErr := mirror.Reconcile(ctx, journalStore, toJournal, mirror.All(listed))
	return behind + journalBehind, errors.Join(err, journalErr)
}

// mirrorFollows checks that the Mirror's Journal is an earlier copy of the
// drive's: not ahead of it, and the newest object both hold by name has the
// same size and bytes on each side. A Mirror that shares nothing with the
// drive is treated as diverged too, since a lagging Mirror and another
// drive's look the same then.
func mirrorFollows(ctx context.Context, journalStore, toJournal storage.Store, listed, mirroredJournal []storage.Object) error {
	if _, ok := journal.Last(mirroredJournal); !ok {
		return nil
	}
	if journal.Newest(mirroredJournal) > journal.Newest(listed) {
		return ErrMirrorAhead
	}
	ours := map[string]storage.Object{}
	for _, object := range listed {
		ours[object.Name] = object
	}
	var shared []storage.Object
	for _, object := range mirroredJournal {
		if _, ok := ours[object.Name]; ok {
			shared = append(shared, object)
		}
	}
	theirs, ok := journal.Last(shared)
	if !ok || ours[theirs.Name].Size != theirs.Size {
		return ErrMirrorDiverged
	}
	mine, err := journalStore.Get(ctx, ours[theirs.Name].Ref, 0, theirs.Size)
	if err != nil {
		return err
	}
	mirrored, err := toJournal.Get(ctx, theirs.Ref, 0, theirs.Size)
	if err != nil {
		return err
	}
	if sha256.Sum256(mine) != sha256.Sum256(mirrored) {
		return ErrMirrorDiverged
	}
	return nil
}

func (vault *Vault) setMirror(ctx context.Context, state string) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		vault.mirror = state
	}
}

// reporting returns ctx with a progress Report that keeps how far the
// Index has got, for Status: under the step reported, or always under step
// with no count when step is given.
func (vault *Vault) reporting(ctx context.Context, step string) context.Context {
	return progress.With(ctx, func(reported string, done, total int) {
		building := Progress{Step: reported, Done: done, Total: total}
		if step != "" {
			building = Progress{Step: step}
		}
		vault.mu.Lock()
		defer vault.mu.Unlock()
		if ctx.Err() == nil {
			vault.building = building
		}
	})
}

// check runs the drive's Check after Unlock, in the background (#455), and
// then says in the Index's state how many Versions are damaged.
func (vault *Vault) check(ctx context.Context, opened *drive.Drive) {
	if err := opened.Check(ctx); err != nil {
		if ctx.Err() == nil {
			log.Printf("Index: checking stored files: %v", err)
		}
		return
	}
	damaged := opened.Damaged()
	for _, version := range damaged {
		log.Printf("Index: Version %s is damaged: a Chunk is missing from the Storage Backend", version.ID)
	}
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if len(damaged) > 0 && vault.drive == opened {
		vault.index = fmt.Sprintf("ready, %d damaged Versions", len(damaged))
	}
}

func (vault *Vault) setDrive(ctx context.Context, state string, opened *drive.Drive, withStaging *files.Files, uploads *upload.Table) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		vault.index, vault.drive, vault.files, vault.uploads = state, opened, withStaging, uploads
		vault.building = Progress{}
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
