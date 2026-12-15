// Package index is the Gateway's Index: what the drive holds and where it is
// stored. It lives in memory only and is rebuilt from the Journal on every
// Unlock (ADR-0001), so nothing here is ever written to the Gateway's disk.
package index

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"keepsafe/internal/content"
	"keepsafe/internal/journal"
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
	By       string          `json:"by,omitempty"`       // the Guest who created it; empty for the Owner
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
	asking  string // the last Ask Change's, or "" for journal.AskAlways
}

// withSettings is the Snapshot format once a setting has been changed; until
// then a Snapshot is the bare map of Entries, as it always was.
type withSettings struct {
	Entries map[journal.EntryID]*Entry `json:"entries"`
	Asking  string                     `json:"asking"`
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
	index.entries, index.asking = restored.Entries, restored.Asking
	return nil
}

func (index *Index) Snapshot() ([]byte, error) {
	index.mu.RLock()
	defer index.mu.RUnlock()
	if index.asking == "" {
		return json.Marshal(index.entries) // map keys are sorted, so equal Indexes give equal bytes
	}
	return json.Marshal(withSettings{index.entries, index.asking})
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

// Fits reports whether changes would all apply, in order, without applying
// them.
//
// shortcut: it copies every Entry; keep a log of undoable Changes instead if
// the Index grows past a few hundred thousand Entries.
func (index *Index) Fits(changes ...journal.Change) error {
	index.mu.RLock()
	trial := &Index{entries: make(map[journal.EntryID]*Entry, len(index.entries))}
	for id, entry := range index.entries {
		copied := *entry
		copied.Versions = slices.Clip(copied.Versions) // appends in the trial must not reach the real Index
		trial.entries[id] = &copied
	}
	index.mu.RUnlock()
	if err := trial.Apply(journal.Record{Time: time.Now(), Changes: changes}); err != nil { // a zero time would make Delete a no-op
		return fmt.Errorf("%w: %w", ErrDoesNotFit, err)
	}
	return nil
}

// Apply skips any Change that doesn't fit the Index, and reports it.
func (index *Index) Apply(record journal.Record) error {
	index.mu.Lock()
	defer index.mu.Unlock()
	var rejected []error
	for _, change := range record.Changes {
		if err := index.apply(change, record.Time); err != nil {
			rejected = append(rejected, fmt.Errorf("index: %s %s: %w", change.Kind, change.Entry, err))
		}
	}
	return errors.Join(rejected...)
}

func (index *Index) apply(change journal.Change, at time.Time) error {
	if change.Kind == journal.Ask {
		if change.Asking != journal.AskAlways && change.Asking != journal.AskOptional {
			return errors.New("unknown way of asking")
		}
		index.asking = change.Asking
		return nil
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
		entry.Versions = append(entry.Versions, Version{*change.Version, at, change.By})
	case journal.Rename:
		entry.Name = change.Name
	case journal.Move:
		if err := index.checkMove(entry, change.Parent); err != nil {
			return err
		}
		entry.Parent = change.Parent
	case journal.Delete:
		entry.Trashed = at
	case journal.Restore:
		if entry.Trashed.IsZero() {
			return errors.New("not in the Trash")
		}
		entry.Trashed = time.Time{}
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
		entry.Versions = slices.Delete(slices.Clone(entry.Versions), position, position+1)
	case journal.Purge:
		if !index.inTrash(entry) {
			return errors.New("only an Entry in the Trash can be Purged")
		}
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

// Relocate sets every stored object's ref to where(it), as when `keepsafe
// restore` moves the drive to a new Storage Backend.
func (index *Index) Relocate(where func(content.Chunk) string) {
	index.mu.Lock()
	defer index.mu.Unlock()
	for _, entry := range index.entries {
		for i := range entry.Versions {
			version := &entry.Versions[i]
			version.Chunks = slices.Clone(version.Chunks)
			for j := range version.Chunks {
				version.Chunks[j].Ref = where(version.Chunks[j])
			}
			if version.Thumbnail != nil {
				thumbnail := *version.Thumbnail
				thumbnail.Ref = where(thumbnail)
				version.Thumbnail = &thumbnail
			}
		}
	}
}
