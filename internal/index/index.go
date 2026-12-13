// Package index is the Gateway's Index: what the drive holds and where it is
// stored. It lives in memory only and is rebuilt from the Journal on every
// Unlock (ADR-0001), so nothing here is ever written to the Gateway's disk.
package index

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mnp-gh/keepsafe/internal/content"
	"github.com/mnp-gh/keepsafe/internal/journal"
)

// Entry is a file or folder. Its JSON form is part of the Snapshot format.
type Entry struct {
	ID       journal.EntryID   `json:"id"`
	Parent   journal.EntryID   `json:"parent,omitempty"`
	Name     string            `json:"name"`
	Folder   bool              `json:"folder,omitempty"`
	Versions []content.Version `json:"versions,omitempty"` // oldest first
	Trashed  time.Time         `json:"trashed,omitzero"`   // when it went to the Trash; zero if it isn't there
}

// Index implements journal.State.
type Index struct {
	mu      sync.RWMutex
	entries map[journal.EntryID]*Entry
}

func New() *Index { return &Index{entries: map[journal.EntryID]*Entry{}} }

func (index *Index) Restore(snapshot []byte) error {
	entries := map[journal.EntryID]*Entry{}
	if err := json.Unmarshal(snapshot, &entries); err != nil {
		return err
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	index.entries = entries
	return nil
}

func (index *Index) Snapshot() ([]byte, error) {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return json.Marshal(index.entries) // map keys are sorted, so equal Indexes give equal bytes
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
	entry := index.entries[change.Entry]
	if change.Kind == journal.Create {
		if entry != nil {
			return errors.New("already exists")
		}
		index.entries[change.Entry] = &Entry{ID: change.Entry, Parent: change.Parent, Name: change.Name, Folder: change.Folder}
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
		entry.Versions = append(entry.Versions, *change.Version)
	case journal.Rename:
		entry.Name = change.Name
	case journal.Move:
		entry.Parent = change.Parent
	case journal.Delete:
		entry.Trashed = at
	case journal.Purge:
		delete(index.entries, change.Entry)
	default:
		return errors.New("unknown kind of Change")
	}
	return nil
}

// Versions returns every Version the Index refers to, including old ones
// and those in the Trash.
func (index *Index) Versions() []content.Version {
	index.mu.RLock()
	defer index.mu.RUnlock()
	var versions []content.Version
	for _, entry := range index.entries {
		versions = append(versions, entry.Versions...)
	}
	return versions
}
