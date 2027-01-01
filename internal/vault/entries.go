package vault

import (
	"context"
	"errors"
	"strings"
	"time"

	"obsignet/internal/cache"
	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/files"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/name"
	"obsignet/internal/staging"
)

const (
	// defaultPage and maxPage are how many Entries a listing page holds by
	// default and at most.
	defaultPage = 200
	maxPage     = 1000
	// root names the drive's root in URLs.
	root = "root"
)

// ErrRefused means a change doesn't fit the drive as it is, such as moving
// a folder into itself or Purging what is not in the Trash.
var ErrRefused = errors.New("vault: that change doesn't fit the drive")

// listBody asks for one page of a listing.
type listBody struct {
	Cursor *files.Cursor `json:"cursor"`
	Limit  int           `json:"limit"`
}

type pageBody struct {
	Entries []item        `json:"entries"`
	Cursor  *files.Cursor `json:"cursor"` // null after the last page
	// The listed folder's Totals, or the drive's for the root; absent for the Trash.
	Size         *int64 `json:"size,omitempty"`
	VersionsSize *int64 `json:"versions_size,omitempty"`
}

// item is one listed Entry. Size, Version and Modified are the newest
// Version's, Staged or Stored.
type item struct {
	ID           journal.EntryID `json:"id"`
	Name         string          `json:"name"`
	Folder       bool            `json:"folder"`
	State        string          `json:"state"` // "stored" or "staged"
	Version      string          `json:"version,omitempty"`
	Size         int64           `json:"size"`                    // a folder's: its files' newest Versions, the Trash left out
	VersionsSize *int64          `json:"versions_size,omitempty"` // a folder's: every Version its files keep
	Modified     time.Time       `json:"modified,omitzero"`
	Mirror       bool            `json:"mirror"`                   // marked for the Mirror
	OneCopy      bool            `json:"one_copy,omitempty"`       // a folder whose new files keep one copy (#362)
	OneCopyWhere string          `json:"one_copy_where,omitempty"` // where its One copy files go, "" for the account with the most room (#482)
	Trashed      time.Time       `json:"trashed,omitzero"`
	Protected    bool            `json:"protected"`          // the newest Version has a File Password
	Thumbnail    bool            `json:"thumbnail"`          // the newest Version has a thumbnail
	AddedBy      string          `json:"added_by,omitempty"` // the Guest who may change it; empty for the Owner
	Cached       *float64        `json:"cached,omitempty"`   // how much of the newest Version opens without a download, 0 to 1; nil for folders
}

type versionItem struct {
	ID        string    `json:"id"`
	Size      int64     `json:"size"`
	Added     time.Time `json:"added"` // Staged or Stored
	State     string    `json:"state"`
	Protected bool      `json:"protected"`
}

type nameBody struct {
	Name    string `json:"name"`
	OnClash string `json:"on_clash"` // "keep_both" or "skip"
}

type parentBody struct {
	Parent  journal.EntryID `json:"parent"`
	OnClash string          `json:"on_clash"` // "keep_both" or "skip"
}

// entryBody answers a create, rename or move: the Entry and the name it
// now has, or, if skipped, the Entry that has the name.
type entryBody struct {
	Entry   journal.EntryID `json:"entry"`
	Name    string          `json:"name"`
	Skipped bool            `json:"skipped,omitempty"`
}

// answer runs one Files API request: it checks the session, opens the
// sealed body into in (unless in is nil), and seals what do returns. It
// returns nil when do has nothing to say.
func (vault *Vault) answer(request Request, in any, do func(*files.Files) (any, error)) ([]byte, error) {
	return vault.respond(request, in, func(session opened) (any, error) { return do(session.files) })
}

// respond is answer for any request made in a session.
func (vault *Vault) respond(request Request, in any, do func(opened) (any, error)) ([]byte, error) {
	session, err := vault.open(request)
	if err != nil {
		return nil, err
	}
	defer clear(session.secret)
	if in != nil {
		if err := openBody(session.secret, request, in); err != nil {
			return nil, err
		}
	}
	out, err := do(session)
	switch {
	case errors.Is(err, files.ErrNotFound), errors.Is(err, files.ErrNotFolder), errors.Is(err, staging.ErrNotFound), errors.Is(err, drive.ErrNotFound):
		return nil, ErrNotFound
	case errors.Is(err, index.ErrDoesNotFit):
		return nil, ErrRefused
	case err != nil:
		return nil, err
	case out == nil:
		return nil, nil
	}
	return sealBody(session.secret, request, out)
}

// entryID reads an Entry ID from a URL, where "root" is the drive's root.
func entryID(id string) journal.EntryID {
	if id == root {
		return ""
	}
	return journal.EntryID(id)
}

// ListChildren answers one page of a folder's listing.
func (vault *Vault) ListChildren(request Request, parent string) ([]byte, error) {
	var body listBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		children, err := session.files.Children(entryID(parent))
		if err != nil {
			return nil, err
		}
		answer := vault.page(session, children, body)
		totals := session.files.Totals(entryID(parent))
		answer.Size, answer.VersionsSize = &totals.Size, &totals.VersionsSize
		return answer, nil
	})
}

// ListTrash answers one page of the Trash.
func (vault *Vault) ListTrash(request Request) ([]byte, error) {
	var body listBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		return vault.page(session, session.files.Trash(), body), nil
	})
}

func (vault *Vault) page(session opened, entries []files.Entry, body listBody) pageBody {
	limit := body.Limit
	if limit <= 0 {
		limit = defaultPage
	}
	listed, next := files.Page(entries, body.Cursor, min(limit, maxPage))
	answer := pageBody{Entries: []item{}, Cursor: next}
	store := vault.cacheIDs(session)
	for _, entry := range listed {
		answer.Entries = append(answer.Entries, vault.listItem(session.files, store, entry))
	}
	return answer
}

func (vault *Vault) listItem(f *files.Files, store cacheIDs, entry files.Entry) item {
	listed := item{ID: entry.ID, Name: entry.Name, Folder: entry.Folder, State: "stored", Mirror: f.Marked(entry), Trashed: entry.Trashed, AddedBy: entry.Adder()}
	if entry.Folder {
		listed.Size, listed.VersionsSize = entry.Totals.Size, &entry.Totals.VersionsSize
		listed.OneCopy = f.OneCopy(entry.ID)
		if listed.OneCopy {
			listed.OneCopyWhere = f.OneCopyWhere(entry.ID)
		}
	}
	if staged := len(entry.Staged); staged > 0 {
		newest := entry.Staged[staged-1]
		listed.State, listed.Version, listed.Size, listed.Modified = "staged", newest.ID, newest.Size, newest.Staged
		listed.Protected, listed.Thumbnail = newest.Protected, newest.Thumbnail != nil
		whole := 1.0 // read from the Gateway's disk
		listed.Cached = &whole
	} else if stored := len(entry.Versions); stored > 0 {
		newest := entry.Versions[stored-1]
		listed.Version, listed.Size, listed.Modified = newest.ID, newest.Size, newest.Added
		listed.Protected, listed.Thumbnail = newest.Protected, newest.Thumbnail != nil
		share := vault.cached(store, newest.Version)
		listed.Cached = &share
	}
	return listed
}

// cached is how much of a Stored Version's Chunks, in the Content Store with
// ID store, the read cache holds: 0 to 1, and 1 with no Chunks to fetch.
func (vault *Vault) cached(store cacheIDs, version content.Version) float64 {
	var size, held int64
	for _, chunk := range version.Chunks {
		size += chunk.Size
		if vault.cache != nil {
			var chunkHeld int64
			for _, key := range store.keys(chunk) {
				chunkHeld += vault.cache.Cached(key)
			}
			held += min(chunkHeld, chunk.Size) // the pieces read, or one copy
		}
	}
	if size == 0 {
		return 1
	}
	return float64(held) / float64(size)
}

// cacheStore is the ID the read cache knows session's Content Store by.
func (vault *Vault) cacheStore(session opened) string {
	if session.store != "" {
		return session.store
	}
	vault.mu.Lock()
	masterKey := vault.masterKey()
	vault.mu.Unlock()
	defer masterKey.Clear()
	return masterKey.ContentStoreName()
}

// cacheIDs are what the read cache knows a space's objects by: its Content
// Store's ID, and its Stores' name on the accounts (#463).
type cacheIDs struct{ store, accounts string }

// keys are the read cache's keys for chunk's objects.
func (ids cacheIDs) keys(chunk content.Chunk) []string {
	return content.CacheKeys(chunk, ids.store, ids.accounts, cache.Key)
}

// cacheIDs are the session's space's, for the read cache.
func (vault *Vault) cacheIDs(session opened) cacheIDs {
	store := vault.cacheStore(session)
	if session.pieces != "" {
		return cacheIDs{store, session.pieces}
	}
	return cacheIDs{store, store} // the drive's Stores on the accounts share its Content Store's name
}

// MakeFolder makes a folder in parent.
func (vault *Vault) MakeFolder(ctx context.Context, request Request, parent string) ([]byte, error) {
	var body nameBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		f, in := session.files, entryID(parent)
		folderName, skipped, err := place(f, in, body.Name, true, "", body.OnClash)
		if err != nil || skipped != nil {
			return skipped, err
		}
		id, err := f.MakeFolder(ctx, in, folderName, session.by)
		return entryBody{Entry: id, Name: folderName}, err
	})
}

// Rename renames a file or folder.
func (vault *Vault) Rename(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body nameBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		f, id := session.files, journal.EntryID(entry)
		if err := session.mayChange(id); err != nil {
			return nil, err
		}
		renamed, ok := f.Entry(id)
		if !ok {
			return nil, files.ErrNotFound
		}
		newName, skipped, err := place(f, renamed.Parent, body.Name, renamed.Folder, id, body.OnClash)
		if err != nil || skipped != nil {
			return skipped, err
		}
		return entryBody{Entry: id, Name: newName}, f.Rename(ctx, id, newName)
	})
}

// Move moves a file or folder into another folder. If its name is taken
// there, Keep Both renames it in the same step.
func (vault *Vault) Move(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body parentBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		f, id := session.files, journal.EntryID(entry)
		if err := session.mayChange(id); err != nil {
			return nil, err
		}
		moved, ok := f.Entry(id)
		if !ok {
			return nil, files.ErrNotFound
		}
		newName, skipped, err := place(f, body.Parent, moved.Name, moved.Folder, id, body.OnClash)
		if err != nil || skipped != nil {
			return skipped, err
		}
		renamed := ""
		if newName != moved.Name {
			renamed = newName
		}
		return entryBody{Entry: id, Name: newName}, f.Move(ctx, id, body.Parent, renamed)
	})
}

// place works out the name an Entry takes in parent: childName, cleaned,
// unless another Entry than self has it. Then Keep Both picks a free
// "name (2)" and Skip answers with the Entry that has it; anything else,
// Replace included, is ErrConflict.
func place(f *files.Files, parent journal.EntryID, childName string, folder bool, self journal.EntryID, onClash string) (string, *entryBody, error) {
	cleaned, err := name.Clean(childName)
	if err != nil {
		return "", nil, err
	}
	clash, taken := f.Child(parent, cleaned)
	switch {
	case !taken || clash.ID == self:
		return cleaned, nil, nil
	case onClash == "skip":
		return "", &entryBody{Entry: clash.ID, Name: clash.Name, Skipped: true}, nil
	case onClash == "keep_both":
		return freeName(f, parent, cleaned, folder), nil, nil
	}
	return "", nil, ErrConflict
}

// Delete moves a file or folder to the Trash, or discards a file that is
// only Staged.
func (vault *Vault) Delete(ctx context.Context, request Request, entry string) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if err := session.mayChange(journal.EntryID(entry)); err != nil {
			return nil, err
		}
		return nil, session.files.Delete(ctx, journal.EntryID(entry))
	})
}

// entriesBody names the Entries of a bulk Delete or Restore.
type entriesBody struct {
	Entries []journal.EntryID `json:"entries"`
}

// failedBody answers a bulk Delete or Restore with the Entries it left alone.
type failedBody struct {
	Failed []failedEntry `json:"failed"`
}

type failedEntry struct {
	Entry journal.EntryID `json:"entry"`
	Error string          `json:"error"` // "not_found", "forbidden" or "refused"
}

// TrashEach moves many Entries to the Trash in one Journal append, each one
// it can (#287). partial says some were left alone; the answer names them.
func (vault *Vault) TrashEach(ctx context.Context, request Request) (answer []byte, partial bool, err error) {
	return vault.each(request, func(session opened, ids []journal.EntryID) (map[journal.EntryID]error, error) {
		return session.files.DeleteEach(ctx, ids)
	})
}

// RestoreEach brings many Entries back from the Trash in one Journal
// append, each one it can, as TrashEach does.
func (vault *Vault) RestoreEach(ctx context.Context, request Request) (answer []byte, partial bool, err error) {
	return vault.each(request, func(session opened, ids []journal.EntryID) (map[journal.EntryID]error, error) {
		return session.files.RestoreEach(ctx, ids)
	})
}

func (vault *Vault) each(request Request, do func(opened, []journal.EntryID) (map[journal.EntryID]error, error)) ([]byte, bool, error) {
	var body entriesBody
	var answer failedBody
	sealed, err := vault.respond(request, &body, func(session opened) (any, error) {
		answer.Failed = []failedEntry{}
		var allowed []journal.EntryID
		for _, id := range body.Entries {
			if err := session.mayChange(id); err != nil {
				answer.Failed = append(answer.Failed, failedEntry{id, leftAlone(err)})
				continue
			}
			allowed = append(allowed, id)
		}
		left, err := do(session, allowed)
		if err != nil {
			return nil, err
		}
		for _, id := range allowed {
			if err := left[id]; err != nil {
				answer.Failed = append(answer.Failed, failedEntry{id, leftAlone(err)})
			}
		}
		return answer, nil
	})
	return sealed, len(answer.Failed) > 0, err
}

// leftAlone names why a bulk change left an Entry alone.
func leftAlone(err error) string {
	switch {
	case errors.Is(err, files.ErrNotFound), errors.Is(err, staging.ErrNotFound), errors.Is(err, drive.ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrForbidden):
		return "forbidden"
	}
	return "refused"
}

// Restore brings a file or folder back from the Trash.
func (vault *Vault) Restore(ctx context.Context, request Request, entry string) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if err := session.mayChange(journal.EntryID(entry)); err != nil {
			return nil, err
		}
		return nil, session.files.Restore(ctx, journal.EntryID(entry))
	})
}

// Purge is Delete Permanently.
func (vault *Vault) Purge(ctx context.Context, request Request, entry string) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if session.by != "" {
			return nil, ErrForbidden
		}
		return nil, session.files.Purge(ctx, journal.EntryID(entry))
	})
}

// EmptyTrash Purges everything in the Trash.
func (vault *Vault) EmptyTrash(ctx context.Context, request Request) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if session.by != "" {
			return nil, ErrForbidden
		}
		return nil, session.files.EmptyTrash(ctx)
	})
}

// ListVersions lists a file's Versions, oldest first: the Stored ones, then
// the Staged ones.
func (vault *Vault) ListVersions(request Request, entry string) ([]byte, error) {
	return vault.answer(request, nil, func(f *files.Files) (any, error) {
		id := journal.EntryID(entry)
		for _, listed := range f.Entries() {
			if listed.ID != id || listed.Folder {
				continue
			}
			versions := []versionItem{}
			for _, version := range listed.Versions {
				versions = append(versions, versionItem{version.ID, version.Size, version.Added, "stored", version.Protected})
			}
			for _, version := range listed.Staged {
				versions = append(versions, versionItem{version.ID, version.Size, version.Staged, "staged", version.Protected})
			}
			return map[string]any{"versions": versions}, nil
		}
		return nil, files.ErrNotFound
	})
}

// RestoreVersion makes an earlier Version of a file its newest.
func (vault *Vault) RestoreVersion(ctx context.Context, request Request, entry, version string) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if session.by != "" {
			return nil, ErrForbidden
		}
		return nil, session.files.RestoreVersion(ctx, journal.EntryID(entry), version)
	})
}

// AddThumbnail gives a Stored Version without a thumbnail the one the
// Owner's browser made from it (#339).
func (vault *Vault) AddThumbnail(ctx context.Context, request Request, entry, version string) ([]byte, error) {
	var body struct {
		Thumbnail []byte `json:"thumbnail"` // a JPEG of at most content.MaxThumbnail
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case len(body.Thumbnail) == 0 || len(body.Thumbnail) > content.MaxThumbnail:
			return nil, ErrBadRequest
		}
		masterKey, err := vault.keyFor(session)
		if err != nil {
			return nil, err
		}
		defer masterKey.Clear()
		err = session.files.AddThumbnail(ctx, masterKey, journal.EntryID(entry), version, body.Thumbnail)
		if errors.Is(err, files.ErrProtected) {
			return nil, ErrRefused
		}
		return nil, err
	})
}

// oneCopyBody turns One copy on or off for a folder (#362).
type oneCopyBody struct {
	OneCopy bool `json:"one_copy"`
}

// SetOneCopy makes new files in a folder and below keep one copy, or not;
// only the Owner may.
func (vault *Vault) SetOneCopy(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body oneCopyBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if session.by != "" {
			return nil, ErrForbidden
		}
		return nil, session.files.SetOneCopy(ctx, journal.EntryID(entry), body.OneCopy)
	})
}

// SetOneCopyWhere chooses where a folder's One copy files go (#482): ""
// for the account with the most room, journal.WhereSpread, or
// journal.WhereAccount and a listed account's ID. Only the Owner may.
func (vault *Vault) SetOneCopyWhere(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body struct {
		Where string `json:"where"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		if session.by != "" {
			return nil, ErrForbidden
		}
		if account, ok := strings.CutPrefix(body.Where, journal.WhereAccount); ok && (open == nil || !open.Listed(account)) {
			return nil, ErrBadRequest
		} else if !ok && body.Where != "" && body.Where != journal.WhereSpread {
			return nil, ErrBadRequest
		}
		return nil, session.files.SetOneCopyWhere(ctx, journal.EntryID(entry), body.Where)
	})
}

// Stored says which accounts hold an Entry, and what each holds (#470).
func (vault *Vault) Stored(request Request, entry string) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if _, ok := session.files.Entry(journal.EntryID(entry)); !ok {
			return nil, files.ErrNotFound
		}
		return struct {
			Held map[string]content.Holding `json:"held"`
		}{session.files.Held(journal.EntryID(entry))}, nil
	})
}

// Mirror marks a folder as a Mirrored Folder, or unmarks it.
func (vault *Vault) Mirror(ctx context.Context, request Request, entry string, marked bool) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused // Compartments are never Mirrored (ADR-0010)
		}
		return nil, session.files.Mirror(ctx, journal.EntryID(entry), marked)
	})
}
