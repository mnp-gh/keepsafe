package vault

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/files"
	"obsignet/internal/journal"
	"obsignet/internal/seal"
	"obsignet/internal/session"
	"obsignet/internal/storage"
	"obsignet/internal/transport"
)

// MaxDownload is the most plaintext one download holds; the browser asks
// again for the rest.
const MaxDownload = 8 << 20

// TooManySessions means the identity opened too many sessions in the last
// minute, and must wait its Wait before opening another.
type TooManySessions = session.TooMany

var (
	// ErrNoSession means the session is unknown, expired, evicted, ended or
	// another identity's. The browser opens a new one.
	ErrNoSession = session.ErrNoSession
	// ErrNotReady means the Index is still being rebuilt after Unlock.
	ErrNotReady = errors.New("vault: the Index is not ready yet")
	// ErrNotFound means there is no such Entry, or no such Version of it.
	ErrNotFound = errors.New("vault: no such Entry or Version")
	// ErrRange means the requested range starts outside the Version.
	ErrRange = errors.New("vault: range outside the Version")
	// ErrContentMissing means a Chunk is gone from the Storage Backend for
	// good; retrying won't help.
	ErrContentMissing = content.ErrContentMissing
)

// OpenSession takes a Session Secret the browser handed off to the transport
// key pairs for email, and keeps it until expires, the end of the identity
// provider's session. It returns the session's ID, which is not secret.
func (vault *Vault) OpenSession(wrapped []byte, email string, owner bool, expires time.Time) (string, error) {
	vault.mu.Lock()
	sessions := vault.sessions
	var seed []byte
	if vault.seed != nil {
		seed = bytes.Clone(vault.seed.Bytes())
	}
	vault.mu.Unlock()
	defer clear(seed)
	if sessions == nil {
		return "", ErrLocked
	}
	transportPairs, err := transportKeys(seed)
	if err != nil {
		return "", err
	}
	return sessions.Open(transportPairs, wrapped, email, owner, expires)
}

// EndSession is logout. Ending a session that is already gone, or that
// isn't identity's, does nothing.
func (vault *Vault) EndSession(id, identity string) {
	vault.mu.Lock()
	sessions := vault.sessions
	vault.mu.Unlock()
	if sessions != nil {
		sessions.End(id, identity)
	}
}

// Range is a requested plaintext range: from Start to End, inclusive, or to
// the end of the Version if End is negative.
type Range struct{ Start, End int64 }

// DownloadRequest names what to download and for whom.
type DownloadRequest struct {
	Session, Email string
	Owner          bool
	Compartment    string // empty for the drive
	Secure         bool   // sealed with the secure transport secret (#310)
	Entry, Version string
	Path           string // the request path, which the sealed response is bound to
	Range          Range
}

// Download is one download response: up to MaxDownload bytes of plaintext
// from the requested start, sealed for the session and the request.
type Download struct {
	Start, Length int64 // the plaintext range it holds
	Size          int64 // the whole Version's
	Sealed        []byte
}

// Download reads the range and seals it (ADR-0006). A Version in the Trash
// can be downloaded too, so it can be previewed.
func (vault *Vault) Download(ctx context.Context, request DownloadRequest) (Download, error) {
	vault.browsing.opened()
	session, err := vault.open(request.asked())
	if err != nil {
		return Download{}, err
	}
	sessionSecret, withStaging := session.secret, session.files
	defer clear(sessionSecret)

	version, found := withStaging.Version(journal.EntryID(request.Entry), request.Version)
	if !found {
		return Download{}, ErrNotFound
	}
	start, length, ok := clamp(request.Range, version.Size)
	if !ok {
		return Download{}, ErrRange
	}

	masterKey, err := vault.keyFor(session)
	if err != nil {
		return Download{}, err
	}
	plaintext, err := content.ReadFrom(withStaging.Chunks(ctx, version.ID), masterKey, version, start, length)
	if errors.Is(err, fs.ErrNotExist) {
		// Stored and removed from Staging while we read: read it from where it is now.
		if version, found = withStaging.Version(journal.EntryID(request.Entry), request.Version); found {
			plaintext, err = content.ReadFrom(withStaging.Chunks(ctx, version.ID), masterKey, version, start, length)
		}
	}
	if (errors.Is(err, seal.ErrAuth) || errors.Is(err, seal.ErrMalformed) || errors.Is(err, seal.ErrUnsupported)) && vault.cache != nil {
		// A cached block may be bad: drop the Version's Chunks from the
		// cache and read once more from the Storage Backend.
		store := vault.cacheIDs(session)
		for _, chunk := range version.Chunks {
			vault.cache.Forget(store.keys(chunk)...)
		}
		plaintext, err = content.ReadFrom(withStaging.Chunks(ctx, version.ID), masterKey, version, start, length)
	}
	masterKey.Clear()
	if err != nil {
		return Download{}, err
	}
	defer clear(plaintext)

	var sealed bytes.Buffer
	sealing, err := transport.SealDownload(&sealed, sessionSecret, request.Path, version.ID, start)
	if err == nil {
		_, err = sealing.Write(plaintext)
	}
	if err == nil {
		err = sealing.Close()
	}
	return Download{Start: start, Length: length, Size: version.Size, Sealed: sealed.Bytes()}, err
}

// Thumbnail answers a Version's thumbnail, Staged or Stored, sealed for the
// session and the request like a download of its first byte.
func (vault *Vault) Thumbnail(ctx context.Context, request DownloadRequest) ([]byte, error) {
	vault.browsing.opened()
	session, err := vault.open(request.asked())
	if err != nil {
		return nil, err
	}
	defer clear(session.secret)
	masterKey, err := vault.keyFor(session)
	if err != nil {
		return nil, err
	}
	thumbnail, err := session.files.Thumbnail(ctx, masterKey, journal.EntryID(request.Entry), request.Version)
	masterKey.Clear()
	if errors.Is(err, files.ErrNotFound) || errors.Is(err, content.ErrNoThumbnail) || errors.Is(err, storage.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var sealed bytes.Buffer
	sealing, err := transport.SealDownload(&sealed, session.secret, request.Path, request.Version, 0)
	if err == nil {
		_, err = sealing.Write(thumbnail)
	}
	if err == nil {
		err = sealing.Close()
	}
	return sealed.Bytes(), err
}

// asked is who asks for the download, as open needs it.
func (request DownloadRequest) asked() Request {
	return Request{Session: request.Session, Email: request.Email, Owner: request.Owner, Compartment: request.Compartment, Secure: request.Secure}
}

// clamp fits a range to a Version of size bytes and to MaxDownload. An
// empty Version gives an empty range from 0.
func clamp(want Range, size int64) (start, length int64, ok bool) {
	if size == 0 && want.Start == 0 {
		return 0, 0, true
	}
	if want.Start < 0 || want.Start >= size {
		return 0, 0, false
	}
	end := size - 1
	if want.End >= 0 {
		end = min(want.End, end)
	}
	if end < want.Start {
		return 0, 0, false
	}
	return want.Start, min(end-want.Start+1, MaxDownload), true
}
