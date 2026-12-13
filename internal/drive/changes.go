package drive

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/mnp-gh/keepsafe/internal/index"
	"github.com/mnp-gh/keepsafe/internal/journal"
)

// Retention is how long the Trash and superseded Versions are kept.
const Retention = 30 * 24 * time.Hour

var errNoEntry = errors.New("drive: no such Entry")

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
	if err := drive.Index.Fits(changes...); err != nil {
		return err
	}
	before := drive.referencedChunks()
	if err := drive.Journal.Append(ctx, changes...); err != nil {
		return err
	}
	after := drive.referencedChunks()
	var unused []int
	for messageID := range before {
		if !after[messageID] {
			unused = append(unused, messageID)
		}
	}
	// The Changes are recorded either way; Chunks left behind are orphans
	// that Cleanup deletes after a later Unlock.
	if err := drive.Content.Delete(ctx, unused...); err != nil {
		log.Printf("drive: deleting %d unused Chunks: %v", len(unused), err)
	}
	return nil
}

// referencedChunks is the message IDs of every Chunk a Version in the Index
// refers to. Restored Versions share Chunks, so a Chunk goes only when no
// Version is left that uses it.
func (drive *Drive) referencedChunks() map[int]bool {
	referenced := map[int]bool{}
	for _, version := range drive.Index.Versions() {
		for _, chunk := range version.Chunks {
			referenced[chunk.MessageID] = true
		}
	}
	return referenced
}

// Restore brings an Entry back from the Trash, together with any folders
// above it that are also in the Trash. Each one whose name has been taken
// since is renamed Keep Both style, with no prompt.
func (drive *Drive) Restore(ctx context.Context, id journal.EntryID) error {
	drive.mu.Lock()
	defer drive.mu.Unlock()
	entry, ok := drive.Index.Entry(id)
	if !ok {
		return errNoEntry
	}
	path := []index.Entry{entry}
	for _, ancestor := range drive.Index.Ancestors(id) {
		if !ancestor.Trashed.IsZero() {
			path = append(path, ancestor)
		}
	}

	entries := drive.Index.Entries()
	var changes []journal.Change
	for _, restored := range slices.Backward(path) { // outermost folder first
		name := keepBoth(restored.Name, restored.Folder, func(name string) bool {
			return slices.ContainsFunc(entries, func(sibling index.Entry) bool {
				return sibling.Parent == restored.Parent && sibling.ID != restored.ID &&
					sibling.Trashed.IsZero() && strings.EqualFold(sibling.Name, name)
			})
		})
		change := journal.Change{Kind: journal.Restore, Entry: restored.ID}
		if name != restored.Name {
			change.Name = name
		}
		changes = append(changes, change)
	}
	return drive.record(ctx, changes)
}

// keepBoth returns name, or if taken says it is in use, the first free
// "name (2)", "name (3)"... A file's number goes before its first extension;
// a folder's goes at the end.
func keepBoth(name string, folder bool, taken func(string) bool) string {
	if !taken(name) {
		return name
	}
	base, extension := name, ""
	if !folder {
		withoutLeadingDots := strings.TrimLeft(name, ".") // ".bashrc" has no extension
		if dot := strings.IndexByte(withoutLeadingDots, '.'); dot >= 0 {
			cut := len(name) - len(withoutLeadingDots) + dot
			base, extension = name[:cut], name[cut:]
		}
	}
	for number := 2; ; number++ {
		if candidate := fmt.Sprintf("%s (%d)%s", base, number, extension); !taken(candidate) {
			return candidate
		}
	}
}

// RestoreVersion makes an earlier Version the newest again, as a new Version
// that shares its Chunks and wrapped Data Key.
func (drive *Drive) RestoreVersion(ctx context.Context, id journal.EntryID, versionID string) error {
	drive.mu.Lock()
	defer drive.mu.Unlock()
	entry, ok := drive.Index.Entry(id)
	if !ok {
		return errNoEntry
	}
	at := slices.IndexFunc(entry.Versions, func(version index.Version) bool { return version.ID == versionID })
	if at < 0 {
		return errors.New("drive: no such Version")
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
