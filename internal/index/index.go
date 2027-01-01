// Package index is the Gateway's Index: what the drive holds and where it is
// stored. It lives in memory only and is rebuilt from the Journal on every
// Unlock (ADR-0001), so nothing here is ever written to the Gateway's disk.
package index

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
)

// Entry is a file or folder. Its JSON form is part of the Snapshot format.
type Entry struct {
	ID       journal.EntryID `json:"id"`
	Parent   journal.EntryID `json:"parent,omitempty"`
	Name     string          `json:"name"`
	Folder   bool            `json:"folder,omitempty"`
	Versions []Version       `json:"versions,omitempty"` // oldest first
	Trashed  time.Time       `json:"trashed,omitzero"`   // when it went to the Trash; zero if it isn't there
	Mirrored bool            `json:"mirrored,omitempty"` // marked as a Mirrored Folder, which covers its whole subtree
	Keep     string          `json:"keep,omitempty"`     // a folder's own journal.KeepOneCopy or journal.KeepCoded; empty follows its folder
	Where    string          `json:"where,omitempty"`    // a folder's own choice of where One copy files go (#482); empty follows its folder
	By       string          `json:"by,omitempty"`       // the Guest who created it; empty for the Owner
	Totals   journal.Totals  `json:"totals,omitzero"`    // a folder's: what is inside it, the Trash left out
}

// own is what entry adds to the Totals of the folder holding it, unless it
// is in the Trash.
func (entry *Entry) own() journal.Totals {
	if entry.Folder {
		return entry.Totals
	}
	var totals journal.Totals
	for _, version := range entry.Versions {
		totals.VersionsSize += version.Size
	}
	if newest := len(entry.Versions); newest > 0 {
		totals.Size = entry.Versions[newest-1].Size
	}
	return totals
}

// Version is a stored Version and when the Index first applied it. An earlier
// Version is superseded at the time the next one was added.
type Version struct {
	content.Version
	Added time.Time `json:"added"`
	By    string    `json:"by,omitempty"` // the Guest who saved it; empty for the Owner
}

// ErrDoesNotFit means a Change was refused because it doesn't fit the
// Index, such as a move into the folder itself or a Purge outside the Trash.
var ErrDoesNotFit = errors.New("index: does not fit")

// Index implements journal.State.
type Index struct {
	mu      sync.RWMutex
	entries map[journal.EntryID]*Entry
	asking  string            // the last Ask Change's, or "" for journal.AskAlways
	scheme  *content.Scheme   // the last Protect Change's, or nil for the default
	removed []string          // Storage Accounts removed for good (#363), sorted
	limits  map[string]int64  // the most Obsignet uses of each Storage Account with a limit, in bytes (#443)
	emails  map[string]string // the Google account each Google Drive account is, by ID (#452)
	names   map[string]string // the name each Storage Account shows as, by ID, Telegram's under "" (#457)
	drained []string          // the Storage Accounts draining from the drive, Telegram's as "", sorted (#438)
	chosen  []string          // the only Storage Accounts a Compartment keeps its files on, sorted; nil for every one (#424)
	homes   map[string]Home   // where each Compartment's Journal is, by Compartment ID, once it has moved for its accounts (#424)
	root    journal.Totals    // the drive's, the Trash left out
}

// withSettings is the Snapshot format. Before Totals (ADR-0012) a Snapshot
// was this without Root, or, until a setting was changed, the bare map of
// Entries.
type withSettings struct {
	Entries map[journal.EntryID]*Entry `json:"entries"`
	Asking  string                     `json:"asking"`
	Root    *journal.Totals            `json:"root,omitempty"`
	Scheme  *content.Scheme            `json:"scheme,omitempty"`
	Removed []string                   `json:"removed,omitempty"`
	Limits  map[string]int64           `json:"limits,omitempty"`
	Emails  map[string]string          `json:"emails,omitempty"`
	Names   map[string]string          `json:"names,omitempty"`
	Drained []string                   `json:"drained,omitempty"`
	Chosen  []string                   `json:"chosen,omitempty"`
	Homes   map[string]Home            `json:"homes,omitempty"`
}

// Home is where a Compartment's Journal is kept (#424): the Journal Store
// Name on Accounts, and, when there is only one, on the Telegram Store
// Telegram too.
type Home struct {
	Name     string   `json:"name"`
	Accounts []string `json:"accounts"`
	Telegram string   `json:"telegram,omitempty"`
}

func New() *Index { return &Index{entries: map[journal.EntryID]*Entry{}} }

func (index *Index) Restore(snapshot []byte) error {
	var restored withSettings
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(snapshot, &probe); err != nil {
		return err
	}
	var err error
	if _, ok := probe["asking"]; ok { // no Entry ID is "asking"
		err = json.Unmarshal(snapshot, &restored)
	} else {
		err = json.Unmarshal(snapshot, &restored.Entries)
	}
	if err != nil {
		return err
	}
	if restored.Entries == nil {
		restored.Entries = map[journal.EntryID]*Entry{}
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	index.entries, index.asking, index.scheme, index.removed, index.limits, index.emails, index.names, index.drained, index.chosen, index.homes = restored.Entries, restored.Asking, restored.Scheme, restored.Removed, restored.Limits, restored.Emails, restored.Names, restored.Drained, restored.Chosen, restored.Homes
	if restored.Root != nil {
		index.root = *restored.Root
	} else {
		index.total()
	}
	return nil
}

// total works out every folder's Totals from scratch, for a Snapshot from
// before Totals. Callers hold mu.
func (index *Index) total() {
	index.root = journal.Totals{}
	for _, entry := range index.entries {
		entry.Totals = journal.Totals{}
	}
	for _, entry := range index.entries {
		if !entry.Folder && entry.Trashed.IsZero() {
			index.add(entry, entry.own(), nil)
		}
	}
}

func (index *Index) Snapshot() ([]byte, error) {
	index.mu.RLock()
	defer index.mu.RUnlock()
	root := index.root
	return json.Marshal(withSettings{Entries: index.entries, Asking: index.asking, Root: &root, Scheme: index.scheme, Removed: index.removed, Limits: index.limits, Emails: index.emails, Names: index.names, Drained: index.drained, Chosen: index.chosen, Homes: index.homes}) // map keys are sorted, so equal Indexes give equal bytes
}

// Totals returns a folder's Totals, or the drive's for "".
func (index *Index) Totals(id journal.EntryID) journal.Totals {
	index.mu.RLock()
	defer index.mu.RUnlock()
	if id == "" {
		return index.root
	}
	if entry := index.entries[id]; entry != nil {
		return entry.Totals
	}
	return journal.Totals{}
}

// add adds delta to the Totals of each folder above entry, up to the root
// or the first folder in the Trash, and notes each new Totals in changed if
// it isn't nil. Callers hold mu.
func (index *Index) add(entry *Entry, delta journal.Totals, changed map[journal.EntryID]journal.Totals) {
	if delta == (journal.Totals{}) {
		return
	}
	parentID := entry.Parent
	for range len(index.entries) + 1 { // bounded, so a damaged Index with a cycle can't hang
		if parentID == "" {
			index.root = index.root.Plus(delta)
			if changed != nil {
				changed[""] = index.root
			}
			return
		}
		parent := index.entries[parentID]
		if parent == nil {
			return
		}
		parent.Totals = parent.Totals.Plus(delta)
		if changed != nil {
			changed[parent.ID] = parent.Totals
		}
		if !parent.Trashed.IsZero() {
			return
		}
		parentID = parent.Parent
	}
}

// Asking is how uploads ask for a File Password: journal.AskAlways or
// journal.AskOptional.
func (index *Index) Asking() string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	if index.asking == "" {
		return journal.AskAlways
	}
	return index.asking
}

// Scheme is how new files are kept on the Storage Accounts, as last set
// (#362), or nil if it never was.
func (index *Index) Scheme() *content.Scheme {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return index.scheme
}

// Homes are where each Compartment's Journal is kept, by Compartment ID,
// for those that moved for their accounts (#424).
func (index *Index) Homes() map[string]Home {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.homes)
}

// Emails are the Google account each Google Drive account is, by ID (#452).
func (index *Index) Emails() map[string]string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.emails)
}

// Drained are the Storage Accounts draining from the drive, Telegram's as
// "", sorted (#438).
func (index *Index) Drained() []string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return slices.Clone(index.drained)
}

// Names are the names Storage Accounts show as, by ID, Telegram's under
// "" (#457).
func (index *Index) Names() map[string]string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.names)
}

// Chosen are the only Storage Accounts a Compartment keeps its files on,
// sorted, or nil for every one (#424).
func (index *Index) Chosen() []string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return slices.Clone(index.chosen)
}

// Limits are the most Obsignet uses of each Storage Account with a limit,
// in bytes (#443).
func (index *Index) Limits() map[string]int64 {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.limits)
}

// Removed are the Storage Accounts removed for good (#363), sorted.
func (index *Index) Removed() []string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return slices.Clone(index.removed)
}

// Fits reports whether changes would all apply, in order, without applying
// them, and returns them with the Totals each one leaves.
//
// shortcut: it copies every Entry; keep a log of undoable Changes instead if
// the Index grows past a few hundred thousand Entries.
func (index *Index) Fits(changes ...journal.Change) ([]journal.Change, error) {
	index.mu.RLock()
	trial := &Index{entries: make(map[journal.EntryID]*Entry, len(index.entries)), root: index.root}
	for id, entry := range index.entries {
		copied := *entry
		copied.Versions = slices.Clip(copied.Versions) // appends in the trial must not reach the real Index
		trial.entries[id] = &copied
	}
	index.mu.RUnlock()
	totaled := slices.Clone(changes)
	at := time.Now() // a zero time would make Delete a no-op
	for i := range totaled {
		changed := map[journal.EntryID]journal.Totals{}
		if err := trial.apply(totaled[i], at, changed); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrDoesNotFit, fmt.Errorf("index: %s %s: %w", totaled[i].Kind, totaled[i].Entry, err))
		}
		if len(changed) > 0 {
			totaled[i].Totals = changed
		}
	}
	return totaled, nil
}

// Apply skips any Change that doesn't fit the Index, and reports it.
func (index *Index) Apply(record journal.Record) error {
	index.mu.Lock()
	defer index.mu.Unlock()
	var rejected []error
	for _, change := range record.Changes {
		if err := index.apply(change, record.Time, nil); err != nil {
			rejected = append(rejected, fmt.Errorf("index: %s %s: %w", change.Kind, change.Entry, err))
		}
	}
	return errors.Join(rejected...)
}

// apply applies one Change, noting in changed the folders whose Totals it
// alters. Totals the Change carries are trusted over those worked out here.
func (index *Index) apply(change journal.Change, at time.Time, changed map[journal.EntryID]journal.Totals) error {
	if err := index.applyEntries(change, at, changed); err != nil {
		return err
	}
	for id, totals := range change.Totals {
		if id == "" {
			index.root = totals
		} else if folder := index.entries[id]; folder != nil && folder.Folder {
			folder.Totals = totals
		}
	}
	return nil
}

func (index *Index) applyEntries(change journal.Change, at time.Time, changed map[journal.EntryID]journal.Totals) error {
	if change.Kind == journal.Ask {
		if change.Asking != journal.AskAlways && change.Asking != journal.AskOptional {
			return errors.New("unknown way of asking")
		}
		index.asking = change.Asking
		return nil
	}
	if change.Kind == journal.Protect {
		if change.Scheme == nil {
			return errors.New("no scheme")
		}
		scheme := *change.Scheme
		index.scheme = &scheme
		return nil
	}
	if change.Kind == journal.CompartmentJournal {
		if change.Compartment == "" || change.Name != "" && len(change.Accounts) == 0 {
			return errors.New("no Compartment or accounts")
		}
		homes := maps.Clone(index.homes)
		if homes == nil {
			homes = map[string]Home{}
		}
		delete(homes, change.Compartment)
		if change.Name != "" {
			homes[change.Compartment] = Home{Name: change.Name, Accounts: slices.Clone(change.Accounts), Telegram: change.Store}
		}
		index.homes = homes
		return nil
	}
	if change.Kind == journal.AccountEmail {
		if change.Account == "" || change.Email == "" {
			return errors.New("no account or email")
		}
		emails := maps.Clone(index.emails)
		if emails == nil {
			emails = map[string]string{}
		}
		emails[change.Account] = change.Email
		index.emails = emails
		return nil
	}
	if change.Kind == journal.DrainAccount {
		drained := slices.DeleteFunc(slices.Clone(index.drained), func(account string) bool { return account == change.Account })
		if change.Draining {
			drained = append(drained, change.Account)
			slices.Sort(drained)
		}
		if len(drained) == 0 {
			drained = nil
		}
		index.drained = drained
		return nil
	}
	if change.Kind == journal.AccountName {
		names := maps.Clone(index.names)
		if names == nil {
			names = map[string]string{}
		}
		names[change.Account] = change.Name
		if change.Name == "" {
			delete(names, change.Account)
		}
		if len(names) == 0 {
			names = nil
		}
		index.names = names
		return nil
	}
	if change.Kind == journal.UseAccounts {
		if slices.Contains(change.Accounts, "") {
			return errors.New("an empty account ID")
		}
		index.chosen = nil
		if len(change.Accounts) > 0 {
			index.chosen = slices.Compact(slices.Sorted(slices.Values(change.Accounts)))
		}
		return nil
	}
	if change.Kind == journal.Limit {
		if change.Bytes < 0 { // Account "" is Telegram's (#451)
			return errors.New("a limit below 0")
		}
		limits := maps.Clone(index.limits)
		if limits == nil {
			limits = map[string]int64{}
		}
		limits[change.Account] = change.Bytes
		if change.Bytes == 0 {
			delete(limits, change.Account)
		}
		if len(limits) == 0 {
			limits = nil
		}
		index.limits = limits
		return nil
	}
	if change.Kind == journal.RemoveAccount {
		if change.Account == "" || slices.Contains(index.removed, change.Account) {
			return errors.New("no account, or removed already")
		}
		index.removed = slices.Sorted(slices.Values(append(slices.Clone(index.removed), change.Account)))
		return nil
	}
	if change.Kind == journal.Reseal {
		return index.reseal(change.Version)
	}
	if change.Kind == journal.Replace {
		return index.replace(change.Chunk)
	}
	if change.Kind == journal.Thumbnail {
		return index.addThumbnail(change.Version)
	}
	entry := index.entries[change.Entry]
	if change.Kind == journal.Create {
		if entry != nil {
			return errors.New("already exists")
		}
		index.entries[change.Entry] = &Entry{ID: change.Entry, Parent: change.Parent, Name: change.Name, Folder: change.Folder, By: change.By}
		return nil
	}
	if entry == nil {
		return errors.New("no such Entry")
	}

	switch change.Kind {
	case journal.NewVersion:
		if entry.Folder || change.Version == nil {
			return errors.New("only a file gets Versions")
		}
		before := entry.own()
		entry.Versions = append(entry.Versions, Version{*change.Version, at, change.By})
		index.counted(entry, entry.own().Minus(before), changed)
	case journal.Rename:
		entry.Name = change.Name
	case journal.Move:
		if err := index.checkMove(entry, change.Parent); err != nil {
			return err
		}
		index.counted(entry, journal.Totals{}.Minus(entry.own()), changed)
		entry.Parent = change.Parent
		index.counted(entry, entry.own(), changed)
	case journal.Delete:
		index.counted(entry, journal.Totals{}.Minus(entry.own()), changed)
		entry.Trashed = at
	case journal.Restore:
		if entry.Trashed.IsZero() {
			return errors.New("not in the Trash")
		}
		entry.Trashed = time.Time{}
		index.counted(entry, entry.own(), changed)
		if change.Name != "" {
			entry.Name = change.Name
		}
	case journal.Expire:
		position := slices.IndexFunc(entry.Versions, func(version Version) bool { return version.ID == change.VersionID })
		if position < 0 {
			return errors.New("no such Version")
		}
		if position == len(entry.Versions)-1 {
			return errors.New("the newest Version never Expires")
		}
		before := entry.own()
		entry.Versions = slices.Delete(slices.Clone(entry.Versions), position, position+1)
		index.counted(entry, entry.own().Minus(before), changed)
	case journal.Purge:
		if !index.inTrash(entry) {
			return errors.New("only an Entry in the Trash can be Purged")
		}
		index.counted(entry, journal.Totals{}.Minus(entry.own()), changed) // inside a trashed folder, it still counts there
		delete(index.entries, change.Entry)
	case journal.Mirror:
		if !entry.Folder {
			return errors.New("only a folder can be a Mirrored Folder")
		}
		if index.mirrored(entry) {
			return errors.New("already in a Mirrored Folder")
		}
		for _, other := range index.entries {
			if other.Mirrored && index.within(other, entry.ID) {
				return errors.New("a folder inside it is still a Mirrored Folder")
			}
		}
		entry.Mirrored = true
	case journal.Keep:
		if !entry.Folder {
			return errors.New("only a folder chooses how new files are kept")
		}
		if change.Keep != "" && change.Keep != journal.KeepOneCopy && change.Keep != journal.KeepCoded {
			return errors.New("unknown way of keeping")
		}
		entry.Keep = change.Keep
	case journal.OneCopyWhere:
		if !entry.Folder {
			return errors.New("only a folder chooses where One copy files go")
		}
		if change.Where != "" && change.Where != journal.WhereSpread && (!strings.HasPrefix(change.Where, journal.WhereAccount) || change.Where == journal.WhereAccount) {
			return errors.New("unknown place for One copy files")
		}
		entry.Where = change.Where
	case journal.Unmirror:
		if !entry.Mirrored {
			return errors.New("not a Mirrored Folder; a folder inside one can't be unmarked on its own")
		}
		entry.Mirrored = false
	default:
		return errors.New("unknown kind of Change")
	}
	return nil
}

// reseal gives every Version sealed as resealed was the new wrapped key,
// Chunks and thumbnail. The plaintext, and so every Total, is unchanged.
// Callers hold mu.
func (index *Index) reseal(resealed *content.Version) error {
	if resealed == nil {
		return errors.New("no Version")
	}
	found := false
	for _, entry := range index.entries {
		versions := slices.Clone(entry.Versions) // Fits' trial shares the array with the real Index
		matched := false
		for i := range versions {
			if versions[i].SealedID() == resealed.SealedID() {
				versions[i].WrappedKey, versions[i].Chunks, versions[i].Thumbnail = resealed.WrappedKey, resealed.Chunks, resealed.Thumbnail
				matched = true
			}
		}
		if matched {
			entry.Versions, found = versions, true
		}
	}
	if !found {
		return errors.New("no such Version")
	}
	return nil
}

// replace gives every Version with a Chunk of the same ID and size the new
// one, kept anew by the repair pass (#362). Callers hold mu.
func (index *Index) replace(with *content.Chunk) error {
	if with == nil {
		return errors.New("no Chunk")
	}
	found := false
	for _, entry := range index.entries {
		var versions []Version
		for i, version := range entry.Versions {
			at := slices.IndexFunc(version.Chunks, func(chunk content.Chunk) bool { return chunk.ID == with.ID && chunk.Size == with.Size })
			if at < 0 {
				continue
			}
			if versions == nil {
				versions = slices.Clone(entry.Versions) // Fits' trial shares the arrays with the real Index
			}
			versions[i].Chunks = slices.Clone(version.Chunks)
			versions[i].Chunks[at] = *with
		}
		if versions != nil {
			entry.Versions, found = versions, true
		}
	}
	if !found {
		return errors.New("no such Chunk")
	}
	return nil
}

// addThumbnail gives every Version sealed as with was the thumbnail it
// carries. Callers hold mu.
func (index *Index) addThumbnail(with *content.Version) error {
	if with == nil || with.Thumbnail == nil {
		return errors.New("no thumbnail")
	}
	found := false
	for _, entry := range index.entries {
		versions := slices.Clone(entry.Versions) // Fits' trial shares the array with the real Index
		matched := false
		for i := range versions {
			if versions[i].SealedID() == with.SealedID() {
				versions[i].Thumbnail, matched = with.Thumbnail, true
			}
		}
		if matched {
			entry.Versions, found = versions, true
		}
	}
	if !found {
		return errors.New("no such Version")
	}
	return nil
}

// counted adds delta to the folders above entry unless entry itself is in
// the Trash, where its parent doesn't count it. Callers hold mu.
func (index *Index) counted(entry *Entry, delta journal.Totals, changed map[journal.EntryID]journal.Totals) {
	if entry.Trashed.IsZero() {
		index.add(entry, delta, changed)
	}
}

// checkMove refuses a move into a missing folder, a file, the Trash, or the
// Entry itself or one of its descendants. Callers hold mu.
func (index *Index) checkMove(entry *Entry, parentID journal.EntryID) error {
	if parentID == "" {
		return nil
	}
	parent := index.entries[parentID]
	switch {
	case parent == nil || !parent.Folder:
		return errors.New("can only move into a folder")
	case parent.ID == entry.ID || index.within(parent, entry.ID):
		return errors.New("can't move a folder into itself")
	case index.inTrash(parent):
		return errors.New("can't move into a folder in the Trash")
	}
	return nil
}

// ancestors calls yield with each folder above entry, nearest first. Callers
// hold mu.
func (index *Index) ancestors(entry *Entry, yield func(*Entry) bool) {
	for range len(index.entries) { // bounded, so a damaged Index with a cycle can't hang
		entry = index.entries[entry.Parent]
		if entry == nil || !yield(entry) {
			return
		}
	}
}

// within reports whether entry is below the folder ancestorID. Callers hold mu.
func (index *Index) within(entry *Entry, ancestorID journal.EntryID) bool {
	found := false
	index.ancestors(entry, func(ancestor *Entry) bool {
		found = ancestor.ID == ancestorID
		return !found
	})
	return found
}

// inTrash reports whether entry, or a folder above it, is in the Trash.
// Callers hold mu.
func (index *Index) inTrash(entry *Entry) bool {
	trashed := !entry.Trashed.IsZero()
	index.ancestors(entry, func(ancestor *Entry) bool {
		trashed = trashed || !ancestor.Trashed.IsZero()
		return !trashed
	})
	return trashed
}

// mirrored reports whether entry is a Mirrored Folder or inside one. Callers
// hold mu.
func (index *Index) mirrored(entry *Entry) bool {
	marked := entry.Mirrored
	index.ancestors(entry, func(ancestor *Entry) bool {
		marked = marked || ancestor.Mirrored
		return !marked
	})
	return marked
}

// KeptAs is what new files in folder id are kept as (#362): the choice of
// the nearest folder from it upward that made one, or "" if none did, for
// the drive's or Compartment's scheme. "" for the root, too.
func (index *Index) KeptAs(id journal.EntryID) string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	entry := index.entries[id]
	if entry == nil {
		return ""
	}
	kept := entry.Keep
	index.ancestors(entry, func(ancestor *Entry) bool {
		if kept == "" {
			kept = ancestor.Keep
		}
		return kept == ""
	})
	return kept
}

// OneCopyWhere is where One copy files in folder id go (#482): the choice
// of the nearest folder from it upward that made one, or "" for the
// account with the most room.
func (index *Index) OneCopyWhere(id journal.EntryID) string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	entry := index.entries[id]
	if entry == nil {
		return ""
	}
	where := entry.Where
	index.ancestors(entry, func(ancestor *Entry) bool {
		if where == "" {
			where = ancestor.Where
		}
		return where == ""
	})
	return where
}

// Entry returns a copy of one Entry.
func (index *Index) Entry(id journal.EntryID) (Entry, bool) {
	index.mu.RLock()
	defer index.mu.RUnlock()
	entry := index.entries[id]
	if entry == nil {
		return Entry{}, false
	}
	return *entry, true
}

// Ancestors returns copies of the folders above an Entry, nearest first.
func (index *Index) Ancestors(id journal.EntryID) []Entry {
	index.mu.RLock()
	defer index.mu.RUnlock()
	var ancestors []Entry
	if entry := index.entries[id]; entry != nil {
		index.ancestors(entry, func(ancestor *Entry) bool {
			ancestors = append(ancestors, *ancestor)
			return true
		})
	}
	return ancestors
}

// Entries returns a copy of every Entry, including those in the Trash.
func (index *Index) Entries() []Entry {
	index.mu.RLock()
	defer index.mu.RUnlock()
	entries := make([]Entry, 0, len(index.entries))
	for _, entry := range index.entries {
		entries = append(entries, *entry)
	}
	return entries
}

// Versions returns every Version the Index refers to, including old ones
// and those in the Trash.
func (index *Index) Versions() []content.Version {
	index.mu.RLock()
	defer index.mu.RUnlock()
	var versions []content.Version
	for _, entry := range index.entries {
		for _, version := range entry.Versions {
			versions = append(versions, version.Version)
		}
	}
	return versions
}

// StoredVersions is what Stored on shows for an Entry (#470): a file's
// current Version, or every Version the files in a folder keep, those in
// the Trash left out unless the folder is in it.
func (index *Index) StoredVersions(id journal.EntryID) []content.Version {
	index.mu.RLock()
	defer index.mu.RUnlock()
	top := index.entries[id]
	if top == nil {
		return nil
	}
	if !top.Folder {
		if len(top.Versions) == 0 {
			return nil
		}
		return []content.Version{top.Versions[len(top.Versions)-1].Version}
	}
	trashed := index.inTrash(top)
	var versions []content.Version
	for _, entry := range index.entries {
		if entry.Folder || !index.within(entry, id) || (!trashed && index.inTrash(entry)) {
			continue
		}
		for _, version := range entry.Versions {
			versions = append(versions, version.Version)
		}
	}
	return versions
}

// MirroredVersions returns every Version under a Mirrored Folder, including
// old ones and those in the Trash: what the Mirror keeps (ADR-0011).
func (index *Index) MirroredVersions() []content.Version {
	index.mu.RLock()
	defer index.mu.RUnlock()
	var versions []content.Version
	for _, entry := range index.entries {
		if index.mirrored(entry) {
			for _, version := range entry.Versions {
				versions = append(versions, version.Version)
			}
		}
	}
	return versions
}

// Relocate sets every stored object's ref to where(it), as when `obsignet
// restore` moves the drive to a new Storage Backend. Each becomes a whole
// object at that ref, whatever Places it had (#356).
func (index *Index) Relocate(where func(content.Chunk) string) {
	index.mu.Lock()
	defer index.mu.Unlock()
	for _, entry := range index.entries {
		for i := range entry.Versions {
			version := &entry.Versions[i]
			version.Chunks = slices.Clone(version.Chunks)
			for j := range version.Chunks {
				version.Chunks[j] = relocated(version.Chunks[j], where)
			}
			if version.Thumbnail != nil {
				thumbnail := *version.Thumbnail
				thumbnail = relocated(thumbnail, where)
				version.Thumbnail = &thumbnail
			}
		}
	}
}

func relocated(chunk content.Chunk, where func(content.Chunk) string) content.Chunk {
	chunk.Ref, chunk.Scheme, chunk.Places = where(chunk), nil, nil
	return chunk
}
