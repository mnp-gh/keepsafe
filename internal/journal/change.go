package journal

import (
	"time"

	"obsignet/internal/content"
)

// EntryID names an Entry for its whole life, through renames and moves.
// Changes refer to Entries by ID, never by path.
type EntryID string

// Kind is what a Change does.
type Kind string

const (
	Create        Kind = "create"  // a new file or folder Entry
	NewVersion    Kind = "version" // a file Entry gets a new Version
	Rename        Kind = "rename"
	Move          Kind = "move"
	Delete        Kind = "delete"         // moves an Entry to the Trash
	Restore       Kind = "restore"        // brings an Entry back from the Trash, renamed if Name is set
	Expire        Kind = "expire"         // drops one earlier Version
	Purge         Kind = "purge"          // removes an Entry for good
	Mirror        Kind = "mirror"         // marks a Mirrored Folder
	Unmirror      Kind = "unmirror"       // unmarks a Mirrored Folder
	Ask           Kind = "ask"            // whether uploads ask for a File Password: Asking says how
	Reseal        Kind = "reseal"         // Version's Chunks sealed again in a newer format: every Version sharing them takes its wrapped key, Chunks and thumbnail (#266)
	Thumbnail     Kind = "thumbnail"      // Version gets the thumbnail it was Stored without: every Version sharing its Chunks takes it (#339)
	Protect       Kind = "scheme"         // how new files are kept on the Storage Accounts: Scheme says how (#362), and Convert whether stored ones follow (#626)
	UseAccounts   Kind = "accounts"       // as CompartmentAccounts, with Telegram too when Accounts lists any: how it was recorded before Telegram could be left out (#424, #543)
	Keep          Kind = "keep"           // a folder's own choice for new files in it and below: Keep says which (#362)
	OneCopyWhere  Kind = "one-copy-where" // as OneCopyAccounts, with Where WhereSpread, WhereAccount and an ID, or empty to follow its folder: how it was recorded before several accounts could be ticked (#482, #550)
	Replace       Kind = "replace"        // a Chunk or thumbnail kept anew by the repair pass: every Version with it takes Chunk's Scheme and Places (#362, #630)
	RemoveAccount Kind = "remove-account" // the Storage Account Account, "" for Telegram (#545), is gone for good, though config.json may still list it (#363)
	AccountEmail  Kind = "account-email"  // the Storage Account Account signs in as Email (#452)
	DrainAccount  Kind = "drain-account"  // the Storage Account Account, "" for Telegram, is draining, or not, as Draining says (#438)
	AccountName   Kind = "account-name"   // the Storage Account Account, "" for Telegram, shows as Name; no Name shows its ID again (#457)
	AccountOrder  Kind = "account-order"  // new pieces go to the highest Storage Accounts with room, in the order Accounts lists them, "" for Telegram (#543)
	AccountLogin  Kind = "account-login"  // the Storage Account Account signs in as User, a stable ID, shown as Login (#544)
	// CompartmentJournal, in the drive's Journal, says where Compartment
	// Compartment's Journal is (#424): the Journal Store Name on Accounts,
	// and on the Telegram Store Store when it is kept on one account only.
	// No Name clears it.
	CompartmentJournal Kind = "compartment-journal"
	Limit              Kind = "limit" // Obsignet uses at most Bytes of the Storage Account Account, 0 for no limit (#443)
	// CompartmentAccounts: a Compartment keeps its files only on the
	// Storage Accounts Accounts lists, "" for Telegram, or on every one
	// when empty (#543); its One copy files go among them as Where says,
	// WhereOrder when empty (#573).
	CompartmentAccounts Kind = "compartment-accounts"
	// OneCopyAccounts: a folder's new files, in it and below, go first to
	// the Storage Accounts Accounts lists, "" for Telegram, or every one
	// when empty, One copy files among them as Where says; when they have
	// too little room, to the highest others with room (#550, #573).
	OneCopyAccounts Kind = "one-copy-accounts"
	// ArchiveAccount makes the Storage Account Account, "" for Telegram,
	// the drive's archive account when Archive is set, or leaves the drive
	// with none when it isn't (#546).
	ArchiveAccount Kind = "archive-account"
	// MirrorTarget sends the drive's Mirror to its archive account when
	// Archive is set, or to the bucket config.json names when it isn't (#546).
	MirrorTarget Kind = "mirror-target"
	// MirrorCompartment says Compartment Compartment has something in the
	// Mirror (#546): all of it when Whole is set, else its Journal and its
	// Mirrored Folders. UnmirrorCompartment drops it once the Mirror holds
	// nothing of it.
	MirrorCompartment   Kind = "mirror-compartment"
	UnmirrorCompartment Kind = "unmirror-compartment"
	// Archiving is a folder's own choice, Archiving ArchiveOn or
	// ArchiveOff, whether its files, in it and below, go to the archive
	// account; empty follows its folder. On a file, ArchiveOn keeps the
	// Versions it has so far archived, as when Archive was turned off
	// around it and it was left archived; empty undoes it (#547).
	Archiving Kind = "archiving"
	// Opened says file Entry was downloaded or previewed by the time of its
	// Record: the Gateway gathers opens and saves them once a day (#548).
	Opened Kind = "opened"
	// ColdTier turns the drive's cold tier on, moving files unopened for
	// Months months to the archive account, or off with no Months (#548).
	ColdTier Kind = "cold-tier"
	// Cold is a folder's own choice, Cold ColdNever or ColdAllowed,
	// whether its files, in it and below, can go cold; empty follows its
	// folder. On a file, ColdLeft keeps it cold until it is opened or gets
	// a new Version, as when the cold tier was turned off and it was left
	// cold; empty undoes it (#548).
	Cold Kind = "cold"

	// Only in a Compartment's Journal (ADR-0010):
	Guest  Kind = "guest"  // lets Email into the Compartment
	Handed Kind = "handed" // Store was handed to the Guest Email, as Telegram user To
)

// How uploads ask for a File Password, set by an Ask Change. A drive or
// Compartment that never had one asks always.
const (
	AskAlways   = "always"   // a File Password is asked for, and skipping it is confirmed
	AskOptional = "optional" // a File Password is offered
)

// What a folder chooses for new files in it and below (#362). One that
// chooses neither follows its folder, up to the drive's or Compartment's
// scheme.
const (
	KeepOneCopy = "one-copy" // each Chunk whole, on one account

	// How a OneCopyAccounts or OneCopyWhere Change sends One copy files
	// (#482, #550).
	WhereOrder   = "order"    // the highest account in the account order with room
	WhereSpread  = "spread"   // the account holding the least
	WhereAccount = "account:" // then an account ID: that one while it has room
	KeepCoded    = "coded"    // by the scheme, inside a folder that keeps one copy
)

// What an Archiving Change chooses (#547).
const (
	ArchiveOn  = "on"  // archived, on the archive account
	ArchiveOff = "off" // not archived, inside a folder that is
)

// What a Cold Change chooses (#548).
const (
	ColdNever   = "never"   // Never cold, followed by subfolders
	ColdAllowed = "allowed" // can go cold, inside a Never cold folder
	ColdLeft    = "left"    // on a file: left cold as the cold tier was turned off
)

// Change is one alteration to the drive. Its JSON form is part of the stored
// format. Only the fields its Kind needs are set.
//
// A Change records an outcome, never an intent: restoring an Entry whose
// folder is also in the Trash, or Purging a folder, is one Change per Entry,
// and a Keep Both name is written out. Replay never has to work anything out.
type Change struct {
	Kind  Kind    `json:"kind"`
	Entry EntryID `json:"entry"`
	// Parent is for Create and Move; empty is the drive's root.
	Parent EntryID `json:"parent,omitempty"`
	// Name is for Create, Rename and Restore.
	Name string `json:"name,omitempty"`
	// Folder is for Create.
	Folder bool `json:"folder,omitempty"`
	// Version is for NewVersion, Reseal and Thumbnail.
	Version *content.Version `json:"version,omitempty"`
	// VersionID is for Expire.
	VersionID string `json:"version_id,omitempty"`
	// By is for Create and NewVersion: the Guest who added it; empty for the Owner.
	By string `json:"by,omitempty"`
	// Asking is for Ask: AskAlways or AskOptional.
	Asking string `json:"asking,omitempty"`
	// Scheme is for Protect.
	Scheme *content.Scheme `json:"scheme,omitempty"`
	// Convert is for Protect: whether files already stored are converted to
	// Scheme too, until another Protect without it (#626).
	Convert bool `json:"convert,omitempty"`
	// Keep is for Keep: KeepOneCopy, KeepCoded, or empty to follow its folder.
	Keep string `json:"keep,omitempty"`
	// Archiving is for Archiving: ArchiveOn, ArchiveOff, or empty to follow its folder.
	Archiving string `json:"archiving,omitempty"`
	// Cold is for Cold: ColdNever, ColdAllowed, ColdLeft or empty.
	Cold string `json:"cold,omitempty"`
	// Months is for ColdTier.
	Months int `json:"months,omitempty"`
	// Where is for OneCopyAccounts and CompartmentAccounts: WhereOrder or WhereSpread; and for OneCopyWhere.
	Where string `json:"where,omitempty"`
	// Chunk is for Replace.
	Chunk *content.Chunk `json:"chunk,omitempty"`
	// Account is for RemoveAccount, Limit and ArchiveAccount.
	Account string `json:"account,omitempty"`
	// Bytes is for Limit.
	Bytes int64 `json:"bytes,omitempty"`
	// Draining is for DrainAccount.
	Draining bool `json:"draining,omitempty"`
	// Archive is for ArchiveAccount and MirrorTarget.
	Archive bool `json:"archive,omitempty"`
	// Whole is for MirrorCompartment.
	Whole bool `json:"whole,omitempty"`
	// Accounts is for UseAccounts, CompartmentAccounts, AccountOrder and OneCopyAccounts.
	Accounts []string `json:"accounts,omitempty"`
	// Email is for Guest and Handed.
	Email string `json:"email,omitempty"`
	// Store is for Handed: the Store's ID.
	Store string `json:"store,omitempty"`
	// To is for Handed.
	To string `json:"to,omitempty"`
	// User is for AccountLogin.
	User string `json:"user,omitempty"`
	// Login is for AccountLogin.
	Login string `json:"login,omitempty"`
	// Compartment is the Compartment a CompartmentJournal, MirrorCompartment
	// or UnmirrorCompartment Change is about.
	Compartment string `json:"compartment,omitempty"`
	// Totals are the new Totals of every folder the Change altered, by ID,
	// with "" for the root (ADR-0012).
	Totals map[EntryID]Totals `json:"totals,omitempty"`
}

// Totals are a folder's sizes in plaintext bytes, the Trash left out: its
// files' newest Versions, and every Version they keep.
type Totals struct {
	Size         int64 `json:"size"`
	VersionsSize int64 `json:"versions_size"`
}

// Plus is the sum of both Totals.
func (totals Totals) Plus(other Totals) Totals {
	return Totals{totals.Size + other.Size, totals.VersionsSize + other.VersionsSize}
}

// Minus is totals less other.
func (totals Totals) Minus(other Totals) Totals {
	return Totals{totals.Size - other.Size, totals.VersionsSize - other.VersionsSize}
}

// Record is the plaintext of one Journal Record.
type Record struct {
	Time    time.Time `json:"time"`
	Changes []Change  `json:"changes"`
}
