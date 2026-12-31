package drive

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/name"
)

// Retention is how long the Trash and superseded Versions are kept.
const Retention = 30 * 24 * time.Hour

// ErrNotFound means there is no such Entry, or no such Version of it.
var ErrNotFound = errors.New("drive: no such Entry or Version")

// Record checks changes against the Index, records them in the Journal, and
// then deletes the Chunks no Version refers to any more. Every alteration of
// the drive goes through it, so a Change that doesn't fit is refused before
// it reaches the Journal.
func (drive *Drive) Record(ctx context.Context, changes ...journal.Change) error {
	drive.mu.Lock()
	defer drive.mu.Unlock()
	return drive.record(ctx, changes)
}

// record is Record for callers that hold mu.
func (drive *Drive) record(ctx context.Context, changes []journal.Change) error {
	if len(changes) == 0 {
		return nil
	}
	changes, err := drive.Index.Fits(changes...)
	if err != nil {
		return err
	}
	before := drive.referencedChunks()
	if err := drive.Journal.Append(ctx, changes...); err != nil {
		return err
	}
	if drive.Recorded != nil {
		defer drive.Recorded()
	}
	after := drive.referencedChunks()
	var unused []content.Place
	for place := range before {
		if !after[place] && changes[0].Kind != journal.Reseal { // a re-sealed Version's old Chunks are left for Cleanup (#266)
			unused = append(unused, place)
		}
	}
	// The Changes are recorded either way; Chunks left behind are orphans
	// that Cleanup deletes after a later Unlock.
	if err := drive.Content.DeleteAt(ctx, unused...); err != nil {
		log.Printf("drive: deleting %d unused Chunks: %v", len(unused), err)
	}
	return nil
}

// referencedChunks is the places of every Chunk and thumbnail a Version in
// the Index refers to. Restored Versions share Chunks, so a Chunk goes only when no Version
// is left that uses it.
func (drive *Drive) referencedChunks() map[content.Place]bool {
	referenced := map[content.Place]bool{}
	for _, version := range drive.Index.Versions() {
		for _, chunk := range version.Objects() {
			for _, place := range chunk.Locations() {
				referenced[place] = true
			}
		}
	}
	return referenced
}

// Restore brings an Entry back from the Trash, together with any folders
// above it that are also in the Trash. Each one whose name has been taken
// since is renamed Keep Both style, with no prompt.
func (drive *Drive) Restore(ctx context.Context, id journal.EntryID) error {
	failed, err := drive.RestoreEach(ctx, []journal.EntryID{id})
	if err != nil {
		return err
	}
	return failed[id]
}

// RestoreEach is Restore for many Entries in one Journal append (#287). It
// restores every one it can and answers why each of the others couldn't be.
func (drive *Drive) RestoreEach(ctx context.Context, ids []journal.EntryID) (map[journal.EntryID]error, error) {
	drive.mu.Lock()
	defer drive.mu.Unlock()
	entries := drive.Index.Entries()
	failed := map[journal.EntryID]error{}
	var changes []journal.Change
	back := map[journal.EntryID]string{} // Entries this append restores, by the name each comes back as
	for _, id := range ids {
		entry, ok := drive.Index.Entry(id)
		if !ok {
			failed[id] = ErrNotFound
			continue
		}
		path := []index.Entry{entry}
		for _, ancestor := range drive.Index.Ancestors(id) {
			if !ancestor.Trashed.IsZero() {
				path = append(path, ancestor)
			}
		}
		names := maps.Clone(back)
		var group []journal.Change
		for _, restored := range slices.Backward(path) { // outermost folder first
			if _, done := names[restored.ID]; done {
				continue // already coming back with an Entry before it
			}
			newName := name.KeepBoth(restored.Name, restored.Folder, func(candidate string) bool {
				return slices.ContainsFunc(entries, func(sibling index.Entry) bool {
					if sibling.Parent != restored.Parent || sibling.ID == restored.ID {
						return false
					}
					if returning, ok := names[sibling.ID]; ok {
						return name.Same(returning, candidate)
					}
					return sibling.Trashed.IsZero() && name.Same(sibling.Name, candidate)
				})
			})
			change := journal.Change{Kind: journal.Restore, Entry: restored.ID}
			if newName != restored.Name {
				change.Name = newName
			}
			group = append(group, change)
			names[restored.ID] = newName
		}
		if _, err := drive.Index.Fits(append(slices.Clip(changes), group...)...); err != nil {
			failed[id] = err
			continue
		}
		changes = append(changes, group...)
		back = names
	}
	return failed, drive.record(ctx, changes)
}

// RestoreVersion makes an earlier Version the newest again, as a new Version
// that shares its Chunks and wrapped Data Key.
func (drive *Drive) RestoreVersion(ctx context.Context, id journal.EntryID, versionID string) error {
	drive.mu.Lock()
	defer drive.mu.Unlock()
	entry, ok := drive.Index.Entry(id)
	if !ok {
		return ErrNotFound
	}
	at := slices.IndexFunc(entry.Versions, func(version index.Version) bool { return version.ID == versionID })
	if at < 0 {
		return ErrNotFound
	}
	restored := entry.Versions[at].Restored()
	return drive.record(ctx, []journal.Change{{Kind: journal.NewVersion, Entry: id, Version: &restored}})
}

// Purge removes Entries in the Trash for good, with everything that came
// from inside them, even what went to the Trash separately. Delete
// Permanently and Empty Trash are both Purges.
func (drive *Drive) Purge(ctx context.Context, ids ...journal.EntryID) error {
	drive.mu.Lock()
	defer drive.mu.Unlock()
	return drive.record(ctx, purges(drive.Index.Entries(), ids))
}

// purges lists a Purge for each of ids and everything below them, each Entry
// once and every Entry before the folder it is in, so that the folder is
// still there to put it in the Trash.
func purges(entries []index.Entry, ids []journal.EntryID) []journal.Change {
	children := map[journal.EntryID][]journal.EntryID{}
	for _, entry := range entries {
		children[entry.Parent] = append(children[entry.Parent], entry.ID)
	}
	var changes []journal.Change
	seen := map[journal.EntryID]bool{}
	var visit func(journal.EntryID)
	visit = func(id journal.EntryID) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, child := range children[id] {
			visit(child)
		}
		changes = append(changes, journal.Change{Kind: journal.Purge, Entry: id})
	}
	for _, id := range ids {
		visit(id)
	}
	return changes
}

// Mirror marks a folder as a Mirrored Folder. Marks on folders inside it are
// removed, since its own mark now covers them.
func (drive *Drive) Mirror(ctx context.Context, id journal.EntryID) error {
	drive.mu.Lock()
	defer drive.mu.Unlock()
	var changes []journal.Change
	for _, entry := range drive.Index.Entries() {
		if entry.Mirrored && slices.ContainsFunc(drive.Index.Ancestors(entry.ID), func(ancestor index.Entry) bool { return ancestor.ID == id }) {
			changes = append(changes, journal.Change{Kind: journal.Unmirror, Entry: entry.ID})
		}
	}
	return drive.record(ctx, append(changes, journal.Change{Kind: journal.Mirror, Entry: id}))
}

// Tidy Expires every Version superseded for longer than Retention and Purges
// whatever has been in the Trash that long. The newest Version never
// Expires, and Versions in the Trash Expire like any other.
func (drive *Drive) Tidy(ctx context.Context, now time.Time) error {
	drive.mu.Lock()
	defer drive.mu.Unlock()
	entries := drive.Index.Entries()
	var changes []journal.Change
	var dueForPurge []journal.EntryID
	for _, entry := range entries {
		for i := 0; i+1 < len(entry.Versions); i++ {
			if now.Sub(entry.Versions[i+1].Added) >= Retention { // superseded when the next was added
				changes = append(changes, journal.Change{Kind: journal.Expire, Entry: entry.ID, VersionID: entry.Versions[i].ID})
			}
		}
		if !entry.Trashed.IsZero() && now.Sub(entry.Trashed) >= Retention {
			dueForPurge = append(dueForPurge, entry.ID)
		}
	}
	return drive.record(ctx, append(changes, purges(entries, dueForPurge)...))
}
