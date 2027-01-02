// Package files is the drive as the Owner sees it: the Stored Index with
// the Staged Versions on top. Each change either edits the Staging Manifest
// or goes into the Journal, and Run Stores Staged Versions in the
// background, oldest first. Nothing about a new file reaches the Journal
// until its first Version is Stored.
//
// Name checks and conflicts are left to the caller (#42).
package files

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
	"obsignet/internal/staging"
)

var (
	// ErrNotFound means there is no such file or folder.
	ErrNotFound = errors.New("files: no such file or folder")
	// ErrNotFolder means a file can only go into a folder outside the Trash.
	ErrNotFolder = errors.New("files: not a folder outside the Trash")
	// ErrProtected means a protected Version can't have a thumbnail.
	ErrProtected = errors.New("files: a protected file has no thumbnail")
)

// Files is the opened drive and Staging, for one Unlocked period.
type Files struct {
	// Source finds the Content Store a Staged copy comes from: the drive's
	// for "", or a Compartment's. Set it before Run if there can be copies.
	Source func(space string) (content.Stores, error)
	// Counted, if set, is given each repair pass's figures before it moves
	// anything, so they show while it works (#461).
	Counted func(Report)
	// Moved, if set, is told of each Chunk a repair pass moves for a
	// Movement: the bytes it put and how long that took (#574).
	Moved func(kind Movement, bytes int64, took time.Duration)
	// Moving, if set, is told when a repair pass starts on a Chunk for a
	// Movement, and returns what to call when it is done with it (#617).
	Moving func(kind Movement) (done func())
	// Left, if set, is given what each Movement still has to move after
	// each Chunk a repair pass moves, recorded yet or not (#617).
	Left func(map[Movement]Left)
	// Memory, if set, bounds what repair passes hold as they move Chunks.
	Memory *Memory
	// Pace is how many moves repair passes make at once on each account; its
	// own from New, or one shared with other spaces (#623).
	Pace *Pace
	// Placement, if set, says where new Versions go among the Storage
	// Accounts (#359); nil keeps every object whole in the drive's own
	// Content Store, as before them. Set it before Run.
	Placement Placement

	mu      sync.Mutex
	drive   *drive.Drive
	staging *staging.Staging
	stuck   atomic.Int64
	opens   opens

	firstRetry, maxRetry time.Duration
	now                  func() time.Time
}

// Placement is the Storage Accounts as Storing sees them.
type Placement interface {
	// Rooms are the accounts that can take objects now, with their room,
	// Telegram among them, in the drive's order (#543).
	Rooms() []placement.Account
	// Use counts bytes about to be put on an account against its room, until
	// its room is next read.
	Use(account string, bytes int64)
	// Listed says whether account is in the config, started or not: what
	// was on one removed from it is lost (#362).
	Listed(account string) bool
	// Draining says whether account is to be emptied, so the repair pass
	// moves what it holds elsewhere (#363).
	Draining(account string) bool
	// Any says whether any account is listed and not removed: with none,
	// files are kept as before accounts (#431).
	Any() bool
	// ArchiveRoom is the archive account as it can take archived copies
	// now, and whether it can (#547).
	ArchiveRoom() (placement.Account, bool)
	// Used is what Obsignet keeps on each account, as last counted and
	// put since: One copy files spread evenly go to the least (#482).
	Used() map[string]int64
}

// Placing says whether new files go to the Storage Accounts.
func (files *Files) Placing() bool { return files.Placement != nil && files.Placement.Any() }

// Chosen are the only Storage Accounts this space keeps its files on, or
// nil for every one (#424).
func (files *Files) Chosen() []string { return files.drive.Index.Chosen() }

// ChosenSpread says whether this space's One copy files, where no folder
// chose, spread evenly rather than go in the account order (#573).
func (files *Files) ChosenSpread() bool { return files.drive.Index.ChosenSpread() }

// SetChosen records the only Storage Accounts this space keeps its files
// on, none for every one, and whether its One copy files spread evenly
// over them; the repair pass moves what is elsewhere (#424, #573).
func (files *Files) SetChosen(ctx context.Context, accounts []string, spread bool) error {
	where := journal.WhereOrder
	if spread {
		where = journal.WhereSpread
	}
	return files.drive.Record(ctx, journal.Change{Kind: journal.CompartmentAccounts, Accounts: accounts, Where: where})
}

// Rooms are the accounts this space can put objects on now: those with
// room, among those it chose.
func (files *Files) Rooms() []placement.Account {
	rooms := files.Placement.Rooms()
	if chosen := files.Chosen(); chosen != nil {
		rooms = slices.DeleteFunc(slices.Clone(rooms), func(room placement.Account) bool { return !slices.Contains(chosen, room.ID) })
	}
	return rooms
}

func (files *Files) draining(account string) bool {
	if files.Placement.Draining(account) {
		return true
	}
	chosen := files.Chosen()
	return chosen != nil && !slices.Contains(chosen, account)
}

// Stuck is how many Staged Versions Storing has set aside after failing
// stuckAfter times in a row.
func (files *Files) Stuck() int { return int(files.stuck.Load()) }

// Staged says how full this space's Staging is.
func (files *Files) Staged() staging.Usage { return files.staging.Usage() }

func New(opened *drive.Drive, staged *staging.Staging) *Files {
	return &Files{drive: opened, staging: staged, firstRetry: firstRetry, maxRetry: maxRetry, now: time.Now, Pace: NewPace(nil)}
}

// Totals are a folder's, or the drive's for "": Stored Versions only.
func (files *Files) Totals(id journal.EntryID) journal.Totals { return files.drive.Index.Totals(id) }

// Held is what each account holds of an Entry's stored Versions (#470);
// see index.StoredVersions.
func (files *Files) Held(id journal.EntryID) map[string]content.Holding {
	return content.Held(files.drive.Index.StoredVersions(id))
}

// Asking is how uploads here ask for a File Password.
func (files *Files) Asking() string { return files.drive.Index.Asking() }

// SetAsking records how uploads here ask for a File Password.
func (files *Files) SetAsking(ctx context.Context, asking string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.Ask, Asking: asking})
}

// Scheme is how new files here are kept on the Storage Accounts (#362).
func (files *Files) Scheme() content.Scheme {
	if scheme := files.drive.Index.Scheme(); scheme != nil {
		return *scheme
	}
	return placement.Default
}

func (files *Files) schemeFor(version staging.Version) content.Scheme {
	return files.schemeIn(files.folderFor(version))
}

func (files *Files) folderFor(version staging.Version) journal.EntryID {
	if version.New {
		return version.Parent
	}
	entry, _ := files.drive.Index.Entry(version.Entry)
	return entry.Parent
}

// OneCopyWhere is where new files in folder id go (#482, #550, #573): the
// accounts first while they have room, nil for every one, and whether One
// copy files spread evenly over them rather than go in the account order.
func (files *Files) OneCopyWhere(id journal.EntryID) (accounts []string, spread bool) {
	return files.drive.Index.OneCopyWhere(id)
}

// SetOneCopyWhere records where new files in folder id and below go
// (#550, #573): first to accounts, "" for Telegram, or every one when
// empty, One copy files spread evenly or in the account order.
func (files *Files) SetOneCopyWhere(ctx context.Context, id journal.EntryID, accounts []string, spread bool) error {
	where := journal.WhereOrder
	if spread {
		where = journal.WhereSpread
	}
	return files.stored(id, func() error {
		return files.drive.Record(ctx, journal.Change{Kind: journal.OneCopyAccounts, Entry: id, Where: where, Accounts: accounts})
	})
}

// SchemeIn is how new files in folder id are kept: its own choice or its
// folder's, else the space's scheme (#573).
func (files *Files) SchemeIn(id journal.EntryID) content.Scheme { return files.schemeIn(id) }

func (files *Files) schemeIn(folder journal.EntryID) content.Scheme {
	scheme := files.Scheme()
	switch files.drive.Index.KeptAs(folder) {
	case journal.KeepOneCopy:
		return placement.OneCopy
	case journal.KeepCoded:
		if scheme == placement.OneCopy {
			return placement.Default
		}
	}
	return scheme
}

// OneCopy says whether new files in folder id are kept as one copy.
func (files *Files) OneCopy(id journal.EntryID) bool {
	return files.drive.Index.KeptAs(id) == journal.KeepOneCopy
}

// SetOneCopy makes new files in folder id and below keep one copy, or not:
// it follows its folder when that already gives what is asked, and says so
// itself otherwise.
func (files *Files) SetOneCopy(ctx context.Context, id journal.EntryID, on bool) error {
	return files.stored(id, func() error {
		entry, _ := files.drive.Index.Entry(id)
		keep := ""
		switch inherited := files.drive.Index.KeptAs(entry.Parent) == journal.KeepOneCopy; {
		case on && !inherited:
			keep = journal.KeepOneCopy
		case !on && inherited:
			keep = journal.KeepCoded
		}
		if keep == entry.Keep {
			return nil
		}
		return files.drive.Record(ctx, journal.Change{Kind: journal.Keep, Entry: id, Keep: keep})
	})
}

// RemoveAccount records that a Storage Account is removed for good (#363).
func (files *Files) RemoveAccount(ctx context.Context, account string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.RemoveAccount, Account: account})
}

// SetLimit records the most Obsignet uses of a Storage Account, 0 for no
// limit (#443).
func (files *Files) SetLimit(ctx context.Context, account string, bytes int64) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.Limit, Account: account, Bytes: bytes})
}

// SetEmail records the login a Storage Account signs in as: the Google
// account of a Google Drive account (#452), the Koofr email (#555).
func (files *Files) SetEmail(ctx context.Context, account, email string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.AccountEmail, Account: account, Email: email})
}

// SetLogin records who a Storage Account signs in as (#544).
func (files *Files) SetLogin(ctx context.Context, account string, login index.Login) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.AccountLogin, Account: account, User: login.User, Login: login.Login})
}

// Logins are who each Storage Account signs in as, by ID (#544).
func (files *Files) Logins() map[string]index.Login { return files.drive.Index.Logins() }

// SetDraining records whether a Storage Account, "" for Telegram, is
// draining (#438).
func (files *Files) SetDraining(ctx context.Context, account string, draining bool) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.DrainAccount, Account: account, Draining: draining})
}

// Drained are the Storage Accounts draining from the drive (#438).
func (files *Files) Drained() []string { return files.drive.Index.Drained() }

// SetArchive records the drive's archive account, "" for Telegram, or
// none when archive is false (#546).
func (files *Files) SetArchive(ctx context.Context, account string, archive bool) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.ArchiveAccount, Account: account, Archive: archive})
}

// Archive is the drive's archive account and whether it has one (#546).
func (files *Files) Archive() (string, bool) { return files.drive.Index.Archive() }

// SetMirrorTarget records whether the drive's Mirror goes to its archive
// account, or to the bucket (#546).
func (files *Files) SetMirrorTarget(ctx context.Context, archive bool) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.MirrorTarget, Archive: archive})
}

// MirrorToArchive says the drive's Mirror goes to its archive account.
func (files *Files) MirrorToArchive() bool { return files.drive.Index.MirrorToArchive() }

// SetName records the name a Storage Account shows as, "" for its ID
// again (#457).
func (files *Files) SetName(ctx context.Context, account, name string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.AccountName, Account: account, Name: name})
}

// Names are the names Storage Accounts show as, by ID (#457).
func (files *Files) Names() map[string]string { return files.drive.Index.Names() }

// SetOrder records the drive's account order, highest first (#543).
func (files *Files) SetOrder(ctx context.Context, accounts []string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.AccountOrder, Accounts: accounts})
}

// Order is the drive's account order, nil until the Owner orders them (#543).
func (files *Files) Order() []string { return files.drive.Index.Order() }

// SetHome records where Compartment id's Journal now is (#424).
func (files *Files) SetHome(ctx context.Context, id string, home index.Home) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.CompartmentJournal, Compartment: id, Name: home.Name, Accounts: home.Accounts, Store: home.Store})
}

// ForgetHome drops where Compartment id's Journal was, once it is Shredded.
func (files *Files) ForgetHome(ctx context.Context, id string) error {
	if _, ok := files.drive.Index.Homes()[id]; !ok {
		return nil
	}
	return files.drive.Record(ctx, journal.Change{Kind: journal.CompartmentJournal, Compartment: id})
}

// Emails are the login each Storage Account signs in as, by ID.
func (files *Files) Emails() map[string]string { return files.drive.Index.Emails() }

// Limits are the most Obsignet uses of each Storage Account with a limit.
func (files *Files) Limits() map[string]int64 { return files.drive.Index.Limits() }

// Removed are the Storage Accounts removed for good.
func (files *Files) Removed() []string { return files.drive.Index.Removed() }

// SetScheme records how new files here are kept; files already stored stay
// as they are, unless One copy and a forced move make them one (#607).
func (files *Files) SetScheme(ctx context.Context, scheme content.Scheme) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.Protect, Scheme: &scheme})
}
