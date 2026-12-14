package vault

import (
	"encoding/json"
	"errors"

	"keepsafe/internal/drive"
	"keepsafe/internal/files"
	"keepsafe/internal/journal"
	"keepsafe/internal/staging"
	"keepsafe/internal/transport"
	"keepsafe/internal/upload"
)

// maxThumbnail is the largest thumbnail a creation body may carry.
const maxThumbnail = 64 << 10

var (
	// ErrBadRequest means a body did not open for its request, or is not
	// what the request takes.
	ErrBadRequest = errors.New("vault: malformed request")
	// ErrConflict means the name is taken and the Owner made no choice
	// that resolves it.
	ErrConflict = errors.New("vault: a file or folder already has that name")
	// ErrFull means Staging is full; the Gateway is catching up.
	ErrFull = staging.ErrFull
	// ErrNoUpload means the upload is unknown, finished or deleted.
	ErrNoUpload = upload.ErrNotFound
	// ErrOffset means an Upload Part does not start where the upload has
	// got to.
	ErrOffset = upload.ErrOffset
	// ErrTooLong means an Upload Part goes past the upload's size.
	ErrTooLong = upload.ErrTooLong
)

// Request is a request from a session, with a body sealed for it.
type Request struct {
	Session, Email string
	ID             string // the request ID its body and response are sealed for
	Method, Path   string
	Body           []byte
}

// opened is what a request from a valid session works with.
type opened struct {
	secret  []byte // the Session Secret; clear it when done
	files   *files.Files
	uploads *upload.Table
}

// open checks the session and returns what its request works with.
func (vault *Vault) open(session, email string) (opened, error) {
	vault.mu.Lock()
	sessions, withStaging, uploads := vault.sessions, vault.files, vault.uploads
	vault.mu.Unlock()
	if sessions == nil {
		return opened{}, ErrLocked
	}
	secret, err := sessions.Secret(session, email)
	if err != nil {
		return opened{}, err
	}
	if withStaging == nil {
		clear(secret)
		return opened{}, ErrNotReady
	}
	return opened{secret, withStaging, uploads}, nil
}

// openBody opens the request's sealed JSON body into v.
func openBody(secret []byte, request Request, v any) error {
	plaintext, err := transport.OpenRequest(secret, request.ID, request.Method, request.Path, request.Body)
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
	Thumbnail []byte          `json:"thumbnail"` // accepted, not kept yet
	OnClash   string          `json:"on_clash"`  // "replace", "keep_both" or "skip"
}

// Created answers POST /uploads.
type Created struct {
	Upload string // empty when nothing is left to send: skipped, or an empty file
	Sealed []byte // the sealed response body
}

type createdBody struct {
	Upload  string          `json:"upload,omitempty"`
	Entry   journal.EntryID `json:"entry"`
	Skipped bool            `json:"skipped,omitempty"`
}

// CreateUpload starts an upload as its sealed body asks. A name clash is
// resolved by the Owner's choice: Replace saves a new Version of the file
// that has the name, Keep Both picks a free "name (2)", and Skip uploads
// nothing. With no choice, or Replace over a folder, it is ErrConflict.
// Staging's cap is checked here, before any bytes are sent.
func (vault *Vault) CreateUpload(request Request) (Created, error) {
	session, err := vault.open(request.Session, request.Email)
	if err != nil {
		return Created{}, err
	}
	defer clear(session.secret)
	var body createUpload
	if err := openBody(session.secret, request, &body); err != nil {
		return Created{}, err
	}
	if body.Size < 0 || body.Entry == "" && body.Name == "" || len(body.Thumbnail) > maxThumbnail {
		return Created{}, ErrBadRequest
	}

	vault.mu.Lock()
	masterKey := vault.masterKey()
	vault.mu.Unlock()
	defer clear(masterKey[:])
	var staged *staging.Upload
	switch clash, taken := session.files.Child(body.Parent, body.Name); {
	case body.Entry != "":
		staged, err = session.files.NewVersion(masterKey, body.Entry, body.Base, body.Size)
	case !taken:
		staged, err = session.files.NewFile(masterKey, body.Parent, body.Name, body.Size)
	case body.OnClash == "skip":
		sealed, err := sealBody(session.secret, request, createdBody{Entry: clash.ID, Skipped: true})
		return Created{Sealed: sealed}, err
	case body.OnClash == "replace" && !clash.Folder:
		staged, err = session.files.NewVersion(masterKey, clash.ID, body.Base, body.Size)
	case body.OnClash == "keep_both":
		name := drive.KeepBoth(body.Name, false, func(name string) bool {
			_, taken := session.files.Child(body.Parent, name)
			return taken
		})
		staged, err = session.files.NewFile(masterKey, body.Parent, name, body.Size)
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
		id = session.uploads.Add(staged, body.Size)
	}
	if err != nil {
		return Created{}, err
	}
	sealed, err := sealBody(session.secret, request, createdBody{Upload: id, Entry: staged.Entry()})
	return Created{Upload: id, Sealed: sealed}, err
}

// UploadOffset is how far an upload has got, for the browser to resume from.
func (vault *Vault) UploadOffset(session, email, uploadID string) (int64, error) {
	opened, err := vault.open(session, email)
	if err != nil {
		return 0, err
	}
	clear(opened.secret)
	return opened.uploads.Offset(uploadID)
}

// UploadPart opens an Upload Part sealed for the upload at offset, by any
// session, and Stages its plaintext. A Part that does not open is refused
// before anything reaches Staging. It returns the upload's new offset; the
// upload is committed once it has all its bytes.
func (vault *Vault) UploadPart(request Request, uploadID string, offset int64) (int64, error) {
	opened, err := vault.open(request.Session, request.Email)
	if err != nil {
		return 0, err
	}
	plaintext, err := transport.OpenUploadPart(opened.secret, uploadID, offset, request.Body)
	clear(opened.secret)
	if err != nil {
		return 0, ErrBadRequest
	}
	defer clear(plaintext)
	return opened.uploads.Write(uploadID, offset, plaintext)
}
