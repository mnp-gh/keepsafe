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
	Protect       Kind = "scheme"         // how new files are kept on the Storage Accounts: Scheme says how (#362)
	UseAccounts   Kind = "accounts"       // a Compartment keeps its files only on the Storage Accounts Accounts lists, or on every one when empty (#424)
	Keep          Kind = "keep"           // a folder's own choice for new files in it and below: Keep says which (#362)
	OneCopyWhere  Kind = "one-copy-where" // where a folder's One copy files go, in it and below: Where says (#482)
	Replace       Kind = "replace"        // a Chunk kept anew by the repair pass: every Version with it takes Chunk's Scheme and Places (#362)
	RemoveAccount Kind = "remove-account" // the Storage Account Account is gone for good, though config.json may still list it (#363)
	AccountEmail  Kind = "account-email"  // the Storage Account Account is the Google account Email (#452)
	DrainAccount  Kind = "drain-account"  // the Storage Account Account, "" for Telegram, is draining, or not, as Draining says (#438)
	AccountName   Kind = "account-name"   // the Storage Account Account, "" for Telegram, shows as Name; no Name shows its ID again (#457)
	// CompartmentJournal, in the drive's Journal, says where Compartment
	// Compartment's Journal is (#424): the Journal Store Name on Accounts,
	// and on the Telegram Store Store when it is kept on one account only.
	// No Name clears it.
	CompartmentJournal Kind = "compartment-journal"
	Limit              Kind = "limit" // Obsignet uses at most Bytes of the Storage Account Account, 0 for no limit (#443)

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

	// Where a OneCopyWhere Change sends One copy files (#482); empty is
	// the account with the most room, or what the folder above says.
	WhereSpread  = "spread"   // the account holding the least
	WhereAccount = "account:" // then an account ID: that one while it has room
	KeepCoded    = "coded"    // by the scheme, inside a folder that keeps one copy
)

// Change is one alteration to the drive. Its JSON form is part of the stored
// format. Only the fields its Kind needs are set.
//
// A Change records an outcome, never an intent: restoring an Entry whose
// folder is also in the Trash, or Purging a folder, is one Change per Entry,
// and a Keep Both name is written out. Replay never has to work anything out.
type Change struct {
	Kind      Kind             `json:"kind"`
	Entry     EntryID          `json:"entry"`
	Parent    EntryID          `json:"parent,omitempty"`     // Create, Move; empty is the drive's root
	Name      string           `json:"name,omitempty"`       // Create, Rename, Restore
	Folder    bool             `json:"folder,omitempty"`     // Create
	Version   *content.Version `json:"version,omitempty"`    // NewVersion, Reseal, Thumbnail
	VersionID string           `json:"version_id,omitempty"` // Expire
	By        string           `json:"by,omitempty"`         // Create, NewVersion: the Guest who added it; empty for the Owner
	Asking    string           `json:"asking,omitempty"`     // Ask: AskAlways or AskOptional
	Scheme    *content.Scheme  `json:"scheme,omitempty"`     // Protect
	Keep      string           `json:"keep,omitempty"`       // Keep: KeepOneCopy, KeepCoded, or empty to follow its folder
	Where     string           `json:"where,omitempty"`      // OneCopyWhere: WhereSpread, WhereAccount and an ID, or empty to follow its folder
	Chunk     *content.Chunk   `json:"chunk,omitempty"`      // Replace
	Account   string           `json:"account,omitempty"`    // RemoveAccount, Limit
	Bytes     int64            `json:"bytes,omitempty"`      // Limit
	Draining  bool             `json:"draining,omitempty"`   // DrainAccount
	Accounts  []string         `json:"accounts,omitempty"`   // UseAccounts
	Email     string           `json:"email,omitempty"`      // Guest, Handed
	Store     string           `json:"store,omitempty"`      // Handed: the Store's ID
	To        string           `json:"to,omitempty"`         // Handed
	// Compartment is the Compartment a CompartmentJournal Change is about.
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
