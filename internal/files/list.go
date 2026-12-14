package files

import (
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"keepsafe/internal/index"
	"keepsafe/internal/journal"
)

// Cursor is where a page of a listing ends: its last Entry. The Gateway
// keeps no listing state; the browser sends the cursor back for the next
// page.
type Cursor struct {
	Folder bool            `json:"folder"`
	Name   string          `json:"name"`
	ID     journal.EntryID `json:"id"`
}

// Children lists what is in a folder outside the Trash, or everything in a
// folder that is in the Trash. "" is the drive's root.
func (files *Files) Children(parent journal.EntryID) ([]Entry, error) {
	inTrash := false
	if parent != "" {
		folder, ok := files.drive.Index.Entry(parent)
		if !ok || !folder.Folder {
			return nil, ErrNotFound
		}
		inTrash = files.inTrash(folder)
	}
	var children []Entry
	for _, entry := range files.Entries() {
		if entry.Parent == parent && entry.ID != "" && (inTrash || entry.Trashed.IsZero()) {
			children = append(children, entry)
		}
	}
	return children, nil
}

// Trash lists what was deleted: each Entry in the Trash whose folder is
// not. What is inside a deleted folder is listed with Children.
func (files *Files) Trash() []Entry {
	var deleted []Entry
	for _, entry := range files.Entries() {
		if entry.Trashed.IsZero() {
			continue
		}
		if parent, ok := files.drive.Index.Entry(entry.Parent); !ok || !files.inTrash(parent) {
			deleted = append(deleted, entry)
		}
	}
	return deleted
}

// Marked says whether an Entry is marked for the Mirror: a Mirrored Folder,
// or inside one.
func (files *Files) Marked(entry Entry) bool {
	if entry.Mirrored {
		return true
	}
	if parent, ok := files.drive.Index.Entry(entry.Parent); ok {
		return parent.Mirrored || slices.ContainsFunc(files.drive.Index.Ancestors(parent.ID), func(ancestor index.Entry) bool { return ancestor.Mirrored })
	}
	return false
}

// inTrash says whether a Stored Entry is in the Trash, itself or through a
// folder above it.
func (files *Files) inTrash(entry index.Entry) bool {
	return !entry.Trashed.IsZero() || slices.ContainsFunc(files.drive.Index.Ancestors(entry.ID), func(ancestor index.Entry) bool { return !ancestor.Trashed.IsZero() })
}

// Page sorts entries folders first, then by case-folded NFC name, then by
// ID, and returns up to limit of them after the cursor (nil for the first
// page), with the cursor for the next page, or nil after the last.
func Page(entries []Entry, after *Cursor, limit int) ([]Entry, *Cursor) {
	keyed := make([]keyedEntry, len(entries))
	for i, entry := range entries {
		keyed[i] = keyedEntry{key(Cursor{entry.Folder, entry.Name, entry.ID}), entry}
	}
	slices.SortFunc(keyed, func(a, b keyedEntry) int { return compare(a.key, b.key) })
	start := 0
	if after != nil {
		from := key(*after)
		start, _ = slices.BinarySearchFunc(keyed, from, func(entry keyedEntry, from sortKey) int {
			if compare(entry.key, from) <= 0 {
				return -1
			}
			return 1
		})
	}
	end := min(start+limit, len(keyed))
	page := make([]Entry, 0, end-start)
	for _, entry := range keyed[start:end] {
		page = append(page, entry.Entry)
	}
	if end == len(keyed) || end == start {
		return page, nil
	}
	last := page[len(page)-1]
	return page, &Cursor{last.Folder, last.Name, last.ID}
}

type sortKey struct {
	folder bool
	name   string // case-folded NFC
	id     journal.EntryID
}

type keyedEntry struct {
	key sortKey
	Entry
}

func key(cursor Cursor) sortKey {
	return sortKey{cursor.Folder, cases.Fold().String(norm.NFC.String(cursor.Name)), cursor.ID}
}

func compare(a, b sortKey) int {
	if a.folder != b.folder {
		if a.folder {
			return -1
		}
		return 1
	}
	if order := strings.Compare(a.name, b.name); order != 0 {
		return order
	}
	return strings.Compare(string(a.id), string(b.id))
}
