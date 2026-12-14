package vault

import (
	"context"
	"errors"
	"time"

	"keepsafe/internal/drive"
	"keepsafe/internal/files"
	"keepsafe/internal/index"
	"keepsafe/internal/journal"
	"keepsafe/internal/staging"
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
}

// item is one listed Entry. Size, Version and Modified are the newest
// Version's, Staged or Stored.
type item struct {
	ID       journal.EntryID `json:"id"`
	Name     string          `json:"name"`
	Folder   bool            `json:"folder"`
	State    string          `json:"state"` // "stored" or "staged"
	Version  string          `json:"version,omitempty"`
	Size     int64           `json:"size"`
	Modified time.Time       `json:"modified,omitzero"`
	Mirror   bool            `json:"mirror"` // marked for the Mirror
	Trashed  time.Time       `json:"trashed,omitzero"`
}

type versionItem struct {
	ID    string    `json:"id"`
	Size  int64     `json:"size"`
	Added time.Time `json:"added"` // Staged or Stored
	State string    `json:"state"`
}

type nameBody struct {
	Name    string `json:"name"`
	OnClash string `json:"on_clash"` // folders: "keep_both" or "skip"
}

type parentBody struct {
	Parent journal.EntryID `json:"parent"`
}

type entryBody struct {
	Entry   journal.EntryID `json:"entry"`
	Skipped bool            `json:"skipped,omitempty"`
}

// answer runs one Files API request: it checks the session, opens the
// sealed body into in (unless in is nil), and seals what do returns. It
// returns nil when do has nothing to say.
func (vault *Vault) answer(request Request, in any, do func(*files.Files) (any, error)) ([]byte, error) {
	session, err := vault.open(request.Session, request.Email)
	if err != nil {
		return nil, err
	}
	defer clear(session.secret)
	if in != nil {
		if err := openBody(session.secret, request, in); err != nil {
			return nil, err
		}
	}
	out, err := do(session.files)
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
	return vault.answer(request, &body, func(f *files.Files) (any, error) {
		children, err := f.Children(entryID(parent))
		if err != nil {
			return nil, err
		}
		return page(f, children, body), nil
	})
}

// ListTrash answers one page of the Trash.
func (vault *Vault) ListTrash(request Request) ([]byte, error) {
	var body listBody
	return vault.answer(request, &body, func(f *files.Files) (any, error) {
		return page(f, f.Trash(), body), nil
	})
}

func page(f *files.Files, entries []files.Entry, body listBody) pageBody {
	limit := body.Limit
	if limit <= 0 {
		limit = defaultPage
	}
	listed, next := files.Page(entries, body.Cursor, min(limit, maxPage))
	answer := pageBody{Entries: []item{}, Cursor: next}
	for _, entry := range listed {
		answer.Entries = append(answer.Entries, listItem(f, entry))
	}
	return answer
}

func listItem(f *files.Files, entry files.Entry) item {
	listed := item{ID: entry.ID, Name: entry.Name, Folder: entry.Folder, State: "stored", Mirror: f.Marked(entry), Trashed: entry.Trashed}
	if staged := len(entry.Staged); staged > 0 {
		newest := entry.Staged[staged-1]
		listed.State, listed.Version, listed.Size, listed.Modified = "staged", newest.ID, newest.Size, newest.Staged
	} else if stored := len(entry.Versions); stored > 0 {
		newest := entry.Versions[stored-1]
		listed.Version, listed.Size, listed.Modified = newest.ID, newest.Size, newest.Added
	}
	return listed
}

// MakeFolder makes a folder in parent. If the name is taken, Keep Both
// picks a free "name (2)" and Skip answers with the Entry that has it;
// otherwise it is ErrConflict.
func (vault *Vault) MakeFolder(ctx context.Context, request Request, parent string) ([]byte, error) {
	var body nameBody
	return vault.answer(request, &body, func(f *files.Files) (any, error) {
		in := entryID(parent)
		name := body.Name
		if clash, taken := f.Child(in, name); taken {
			switch body.OnClash {
			case "skip":
				return entryBody{Entry: clash.ID, Skipped: true}, nil
			case "keep_both":
				name = drive.KeepBoth(name, true, func(name string) bool {
					_, taken := f.Child(in, name)
					return taken
				})
			default:
				return nil, ErrConflict
			}
		}
		id, err := f.MakeFolder(ctx, in, name)
		return entryBody{Entry: id}, err
	})
}

// Rename renames a file or folder.
func (vault *Vault) Rename(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body nameBody
	return vault.answer(request, &body, func(f *files.Files) (any, error) {
		return nil, f.Rename(ctx, journal.EntryID(entry), body.Name)
	})
}

// Move moves a file or folder into another folder.
func (vault *Vault) Move(ctx context.Context, request Request, entry string) ([]byte, error) {
	var body parentBody
	return vault.answer(request, &body, func(f *files.Files) (any, error) {
		return nil, f.Move(ctx, journal.EntryID(entry), body.Parent)
	})
}

// Delete moves a file or folder to the Trash, or discards a file that is
// only Staged.
func (vault *Vault) Delete(ctx context.Context, request Request, entry string) ([]byte, error) {
	return vault.answer(request, nil, func(f *files.Files) (any, error) {
		return nil, f.Delete(ctx, journal.EntryID(entry))
	})
}

// Restore brings a file or folder back from the Trash.
func (vault *Vault) Restore(ctx context.Context, request Request, entry string) ([]byte, error) {
	return vault.answer(request, nil, func(f *files.Files) (any, error) {
		return nil, f.Restore(ctx, journal.EntryID(entry))
	})
}

// Purge is Delete Permanently.
func (vault *Vault) Purge(ctx context.Context, request Request, entry string) ([]byte, error) {
	return vault.answer(request, nil, func(f *files.Files) (any, error) {
		return nil, f.Purge(ctx, journal.EntryID(entry))
	})
}

// EmptyTrash Purges everything in the Trash.
func (vault *Vault) EmptyTrash(ctx context.Context, request Request) ([]byte, error) {
	return vault.answer(request, nil, func(f *files.Files) (any, error) {
		return nil, f.EmptyTrash(ctx)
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
				versions = append(versions, versionItem{version.ID, version.Size, version.Added, "stored"})
			}
			for _, version := range listed.Staged {
				versions = append(versions, versionItem{version.ID, version.Size, version.Staged, "staged"})
			}
			return map[string]any{"versions": versions}, nil
		}
		return nil, files.ErrNotFound
	})
}

// RestoreVersion makes an earlier Version of a file its newest.
func (vault *Vault) RestoreVersion(ctx context.Context, request Request, entry, version string) ([]byte, error) {
	return vault.answer(request, nil, func(f *files.Files) (any, error) {
		return nil, f.RestoreVersion(ctx, journal.EntryID(entry), version)
	})
}

// Mirror marks a folder as a Mirrored Folder, or unmarks it.
func (vault *Vault) Mirror(ctx context.Context, request Request, entry string, marked bool) ([]byte, error) {
	return vault.answer(request, nil, func(f *files.Files) (any, error) {
		return nil, f.Mirror(ctx, journal.EntryID(entry), marked)
	})
}
