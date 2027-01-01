package vault

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"obsignet/internal/content"
	"obsignet/internal/files"
	"obsignet/internal/journal"
	"obsignet/internal/name"
	"obsignet/internal/session"
	"obsignet/internal/staging"
	"obsignet/internal/transport"
	"obsignet/internal/upload"
)

var (
	// ErrBadRequest means a body did not open for its request, or is not
	// what the request takes.
	ErrBadRequest = errors.New("vault: malformed request")
	// ErrConflict means the name is taken and the Owner made no choice
	// that resolves it.
	ErrConflict = errors.New("vault: a file or folder already has that name")
	// ErrInvalidName means a name breaks the naming rules.
	ErrInvalidName = name.ErrInvalid
	// ErrFull means Staging is full; the Gateway is catching up.
	ErrFull = staging.ErrFull
	// ErrNoUpload means the upload is unknown, finished or deleted.
	ErrNoUpload = upload.ErrNotFound
	// ErrOffset means an Upload Part does not start where the upload has
	// got to.
	ErrOffset = upload.ErrOffset
	// ErrTooLong means an Upload Part goes past the upload's size.
	ErrTooLong = upload.ErrTooLong
	// ErrForbidden means a Guest asked for what only the Owner, or whoever
	// added the Entry, may do, or for a Compartment they are not a Guest of.
	ErrForbidden = errors.New("vault: not allowed")
)

// Request is a request from a session, with a body sealed for it.
type Request struct {
	Session, Email string
	Owner          bool   // the request came from the Owner, not a Guest
	Compartment    string // the Compartment it is about; empty for the drive
	// Secure says its body and response are sealed with the session's
	// secure transport secret, in suite 2 (#310): what it carries is about
	// a secure Compartment.
	Secure       bool
	ID           string // the request ID its body and response are sealed for
	Method, Path string
	Body         []byte
}

// opened is what a request from a valid session works with.
type opened struct {
	secret      []byte // the Session Secret; clear it when done
	files       *files.Files
	uploads     *upload.Table
	by          string // the Guest asking, or empty for the Owner
	compartment bool   // files is a Compartment's
	store       string // its Content Store's ID for the read cache; empty for the drive's
	pieces      string // its Stores' name on the accounts, for the read cache; empty for the drive's
	secure      bool   // files is a secure Compartment's, sealed under Master Key C too
}

// open checks the session and returns what its request works with: the
// drive, or the Compartment it names, which only the Owner and its Guests
// may open.
func (vault *Vault) open(request Request) (opened, error) {
	vault.mu.Lock()
	u := vault.current()
	sessions, withStaging, uploads, spaces, opening := vault.sessions, u.files, u.uploads, u.compartments, u.opening
	vault.mu.Unlock()
	if sessions == nil {
		return opened{}, ErrLocked
	}
	secret, err := sessions.Secret(request.Session, request.Email)
	if err == nil && request.Secure {
		clear(secret)
		secret, err = sessions.SecureSecret(request.Session, request.Email)
	}
	if errors.Is(err, session.ErrNoSecure) {
		return opened{}, ErrNeedsSecure
	}
	if err != nil {
		return opened{}, err
	}
	if withStaging == nil {
		clear(secret)
		return opened{}, ErrNotReady
	}
	session := opened{secret: secret, files: withStaging, uploads: uploads}
	if !request.Owner {
		session.by = request.Email
	}
	if request.Compartment == "" {
		return session, nil
	}
	for _, space := range spaces {
		if space.ID == request.Compartment {
			if !request.Owner && !space.HasGuest(request.Email) {
				break
			}
			if space.Secure() && !request.Secure {
				clear(secret)
				return opened{}, ErrNeedsSecure
			}
			session.files, session.uploads, session.compartment, session.store, session.secure = space.files, space.uploads, true, space.ContentStore(), space.Secure()
			session.pieces = space.PiecesName()
			return session, nil
		}
	}
	clear(secret)
	if opening {
		return opened{}, ErrNotReady // it may be one still opening (#459)
	}
	if request.Owner {
		return opened{}, ErrNotFound
	}
	return opened{}, ErrForbidden
}

// mayChange says whether the session may rename, move, Trash or replace an
// Entry: the Owner may change anything, a Guest only what they added.
func (session opened) mayChange(id journal.EntryID) error {
	if session.by == "" {
		return nil
	}
	entry, ok := session.files.Entry(id)
	if !ok {
		return files.ErrNotFound
	}
	if !strings.EqualFold(entry.Adder(), session.by) {
		return ErrForbidden
	}
	return nil
}

// openBody opens the request's sealed JSON body into v, and clears the
// plaintext, which can hold a Recovery Phrase or a password (#204).
func openBody(secret []byte, request Request, v any) error {
	plaintext, err := transport.OpenRequest(secret, request.ID, request.Method, request.Path, request.Body)
	defer clear(plaintext)
	if err != nil || json.Unmarshal(plaintext, v) != nil {
		return ErrBadRequest
	}
	return nil
}

// sealBody seals v as the JSON response to the request.
func sealBody(secret []byte, request Request, v any) ([]byte, error) {
	plaintext, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return transport.SealResponse(secret, request.ID, request.Method, request.Path, plaintext)
}

// createUpload is the sealed body of POST /uploads. Entry names an existing
// file to save a new Version of; otherwise it is a new file named Name in
// Parent.
type createUpload struct {
	Parent    journal.EntryID `json:"parent"`
	Name      string          `json:"name"`
	Size      int64           `json:"size"`
	Entry     journal.EntryID `json:"entry"`
	Base      string          `json:"base"`      // the Version the save started from
	Thumbnail []byte          `json:"thumbnail"` // a JPEG for an unprotected image or video
	Protected bool            `json:"protected"` // sealed in the browser under a File Password
	OnClash   string          `json:"on_clash"`  // "replace", "keep_both" or "skip"
}

// Created answers POST /uploads.
type Created struct {
	Upload string // empty when nothing is left to send: skipped, or an empty file
	Sealed []byte // the sealed response body
}

type createdBody struct {
	Upload   string          `json:"upload,omitempty"`
	Entry    journal.EntryID `json:"entry"`
	Skipped  bool            `json:"skipped,omitempty"`
	Conflict bool            `json:"conflict,omitempty"` // saved as a Conflict Copy
}

// CreateUpload starts an upload as its sealed body asks. A name clash is
// resolved by the Owner's choice: Replace saves a new Version of the file
// that has the name, Keep Both picks a free "name (2)", and Skip uploads
// nothing. With no choice, or Replace over a folder, it is ErrConflict. A
// new Version based on one that is no longer the newest is saved as a
// Conflict Copy beside the file instead. Staging's cap is checked here,
// before any bytes are sent.
func (vault *Vault) CreateUpload(request Request) (_ Created, err error) {
	defer lockedIfClosed(&err)
	session, err := vault.open(request)
	if err != nil {
		return Created{}, err
	}
	defer clear(session.secret)
	var body createUpload
	if err := openBody(session.secret, request, &body); err != nil {
		return Created{}, err
	}
	if body.Size < 0 || len(body.Thumbnail) > content.MaxThumbnail || body.Protected && len(body.Thumbnail) > 0 {
		return Created{}, ErrBadRequest
	}
	if body.Entry == "" {
		if body.Name, err = name.Clean(body.Name); err != nil {
			return Created{}, err
		}
	}

	masterKey, err := vault.keyFor(session)
	if err != nil {
		return Created{}, err
	}
	defer masterKey.Clear()
	var staged *staging.Upload
	conflict := false
	// save saves a new Version of entry, or a Conflict Copy beside it.
	save := func(entry journal.EntryID) (*staging.Upload, error) {
		if err := session.mayChange(entry); err != nil {
			return nil, err
		}
		existing, ok := session.files.Entry(entry)
		if !ok || body.Base == "" || body.Base == session.files.Newest(entry) {
			return session.files.NewVersion(masterKey, entry, body.Base, body.Size, body.Thumbnail, body.Protected, session.by)
		}
		conflict = true
		copyName := name.ConflictCopy(existing.Name, vault.now(), func(candidate string) bool {
			_, taken := session.files.Child(existing.Parent, candidate)
			return taken
		})
		return session.files.NewFile(masterKey, existing.Parent, copyName, body.Size, body.Thumbnail, body.Protected, session.by)
	}
	switch clash, taken := session.files.Child(body.Parent, body.Name); {
	case body.Entry != "":
		staged, err = save(body.Entry)
	case !taken:
		staged, err = session.files.NewFile(masterKey, body.Parent, body.Name, body.Size, body.Thumbnail, body.Protected, session.by)
	case body.OnClash == "skip":
		sealed, err := sealBody(session.secret, request, createdBody{Entry: clash.ID, Skipped: true})
		return Created{Sealed: sealed}, err
	case body.OnClash == "replace" && !clash.Folder:
		staged, err = save(clash.ID)
	case body.OnClash == "keep_both":
		staged, err = session.files.NewFile(masterKey, body.Parent, freeName(session.files, body.Parent, body.Name, false), body.Size, body.Thumbnail, body.Protected, session.by)
	default:
		return Created{}, ErrConflict
	}
	if errors.Is(err, files.ErrNotFound) || errors.Is(err, files.ErrNotFolder) {
		return Created{}, ErrNotFound
	}
	if err != nil {
		return Created{}, err
	}

	var id string
	if body.Size == 0 {
		err = staged.Commit()
	} else {
		id = session.uploads.Add(staged, body.Size, request.Email)
	}
	if err != nil {
		return Created{}, err
	}
	sealed, err := sealBody(session.secret, request, createdBody{Upload: id, Entry: staged.Entry(), Conflict: conflict})
	return Created{Upload: id, Sealed: sealed}, err
}

// freeName is childName, or the first free Keep Both name for it in parent.
func freeName(f *files.Files, parent journal.EntryID, childName string, folder bool) string {
	return name.KeepBoth(childName, folder, func(candidate string) bool {
		_, taken := f.Child(parent, candidate)
		return taken
	})
}

// UploadOffset is how far an upload has got, for the browser to resume from.
// request has no body.
func (vault *Vault) UploadOffset(request Request, uploadID string) (_ int64, err error) {
	opened, err := vault.open(request)
	if err != nil {
		return 0, err
	}
	clear(opened.secret)
	defer vault.lockedIfGone(opened.uploads, &err)
	return opened.uploads.Offset(uploadID, request.Email)
}

// CancelUpload deletes an unfinished upload at once, by any session of the
// identity that started it, freeing its Staging space (#325). request has no
// body.
func (vault *Vault) CancelUpload(request Request, uploadID string) (err error) {
	opened, err := vault.open(request)
	if err != nil {
		return err
	}
	clear(opened.secret)
	defer vault.lockedIfGone(opened.uploads, &err)
	return opened.uploads.Delete(uploadID, request.Email)
}

// UploadPart opens an Upload Part of sealedSize bytes sealed for the upload
// at offset, by any session of the identity that started it, and Stages its
// plaintext segment by segment as it arrives; the session and upload are
// checked before any of it is read. A Part that breaks off or fails to open
// partway keeps the segments that opened before it. It returns the upload's
// new offset; the upload is committed once it has all its bytes.
func (vault *Vault) UploadPart(request Request, uploadID string, offset int64, sealed io.Reader, sealedSize int64) (_ int64, err error) {
	defer lockedIfClosed(&err)
	opened, err := vault.open(request)
	if err != nil {
		return 0, err
	}
	part, err := transport.NewUploadPartReader(opened.secret, uploadID, offset, sealed, sealedSize)
	clear(opened.secret)
	if err != nil {
		return 0, ErrBadRequest
	}
	defer vault.lockedIfGone(opened.uploads, &err)
	offset, err = opened.uploads.Write(uploadID, request.Email, offset, part, part.Size())
	if errors.Is(err, upload.ErrBadPart) {
		return offset, fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	return offset, err
}

// lockedIfGone reports an upload missing from uploads, a table a Lock has
// since closed, as ErrLocked: the Lock deleted it while the call was under
// way. Lock holds mu throughout, so taking mu waits for it to finish.
func (vault *Vault) lockedIfGone(uploads *upload.Table, err *error) {
	if !errors.Is(*err, upload.ErrNotFound) {
		return
	}
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u := vault.current()
	if u.uploads == uploads {
		return
	}
	for _, each := range u.compartments {
		if each.uploads == uploads {
			return
		}
	}
	*err = ErrLocked
}

// lockedIfClosed reports Staging closed by a Lock while a call was under way
// as ErrLocked, so the browser sees 423 rather than a storage error (#219).
func lockedIfClosed(err *error) {
	if errors.Is(*err, staging.ErrClosed) {
		*err = ErrLocked
	}
}
