// Package storage is the seam between the Gateway and its Storage Backend.
// The rest of the Gateway speaks only these interfaces; an adapter such as
// storage/telegram implements them for one service.
package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

// Backend is a connection to the Storage Backend.
type Backend interface {
	// Run connects, calls connected with the account it is connected as,
	// as shown, and the user that is, as a stable ID or "" (#544), and then
	// blocks until ctx ends or the connection fails. A backend with no
	// lasting connection calls connected at once and waits for ctx.
	Run(ctx context.Context, connected func(account, user string)) error

	// Store finds the Store with this name, creating it if there is none. It
	// works only while Run is connected.
	Store(ctx context.Context, name string) (Store, error)
}

// Interactive is a Backend that needs a one-time login at a terminal, such
// as Telegram's phone, code and password. `obsignet login` runs it.
type Interactive interface {
	Login(ctx context.Context, in io.Reader, out io.Writer, readSecret func() (string, error)) error
}

// Throttled is a Backend that can be told to slow down, as Telegram's
// FLOOD_WAIT does, and waits it out (#474).
type Throttled interface {
	Waits() Waits
}

// Waits are the slow-downs a Throttled Backend has waited out since it
// started: Last is the latest wait asked for, and At when. Timeouts counts
// apart the Puts and Gets that ran out of time (#639).
type Waits struct {
	Count    int
	Last     time.Duration
	At       time.Time
	Timeouts int
}

// ErrNotFound means an object is not in the Store, for example because it
// was deleted.
var ErrNotFound = errors.New("storage: object not found")

// ErrStoreGone means a Store opened by ID no longer exists, for example
// because its owner deleted it.
var ErrStoreGone = errors.New("storage: Store gone")

// ErrRefused means the Storage Backend refused a Hand, for example over a
// wrong password or the other account's privacy settings. Retrying the same
// request won't help.
var ErrRefused = errors.New("storage: refused")

// StoreInfo names a Store for Sharing. ID is opaque and stable, even if the
// Store is renamed; Title is visible to the Storage Backend and whoever owns
// the Store.
type StoreInfo struct {
	ID    string
	Title string
}

// Sharing is a Backend that makes and lists Stores for Compartments
// (ADR-0010). A Store handed to another account before Keepers were
// removed (#485) refuses Drop.
type Sharing interface {
	// Stores lists every Store this account can post to and delete from,
	// the drive's own included.
	Stores(ctx context.Context) ([]StoreInfo, error)
	// Open finds a Store by ID, never creating one; a missing Store gives
	// ErrStoreGone.
	Open(ctx context.Context, id string) (Store, error)
	// Create makes a new Store, even if another has the same title.
	Create(ctx context.Context, title string) (StoreInfo, Store, error)
	// Drop deletes a Store this account still owns, with everything in it.
	// One handed to another account gives ErrRefused; a missing one
	// ErrStoreGone.
	Drop(ctx context.Context, id string) error
}

// Object is one stored object. Ref is where the backend keeps it, opaque to
// everyone else; Name is as given to Put, and several objects may share one.
type Object struct {
	Ref     string
	Name    string
	Size    int64
	Created time.Time
}

// Hashing is a Store that keeps each object's SHA-256, in hex, beside it:
// given at Put and read back without downloading the object (#228).
type Hashing interface {
	PutHashed(ctx context.Context, name string, data io.Reader, size int64, sha256 string) (ref string, err error)
	// Hash is the SHA-256 the object was put with, or "" for one put
	// without. A missing object gives ErrNotFound.
	Hash(ctx context.Context, ref string) (string, error)
}

// Store is one of the drive's two named sets of objects, the Content Store
// and the Journal Store (ADR-0007). Each object holds one sealed object.
type Store interface {
	// Put uploads size bytes from data as a new object called name, and
	// returns its ref.
	Put(ctx context.Context, name string, data io.Reader, size int64) (ref string, err error)
	// Get returns length bytes of an object starting at offset, fetching only
	// that range. A missing object, or a ref that isn't one of this Store's,
	// gives ErrNotFound. A read outside the object, past its end or with a
	// negative offset or length, gives io.ErrUnexpectedEOF.
	Get(ctx context.Context, ref string, offset, length int64) ([]byte, error)
	// Delete removes objects. Refs that are already gone, or that aren't
	// this Store's, are ignored.
	Delete(ctx context.Context, refs ...string) error
	// List returns every object in the Store, in no particular order.
	List(ctx context.Context) ([]Object, error)
}

// NamedStore is a Store whose ref for an object is the object's name, and
// whose Put replaces any object of that name, as S3's does. Both needs it.
type NamedStore interface {
	Store
	// RefIsName marks the Store as named; it does nothing.
	RefIsName()
}

// Named asserts, without checking, that store's refs are its objects'
// names and that its Put replaces any object of the same name, for a
// Store wrapped on its way out of an adapter that is named. A Hashing
// store stays Hashing.
func Named(store Store) NamedStore {
	if hashing, ok := store.(Hashing); ok {
		return namedHashing{named{store}, hashing}
	}
	return named{store}
}

type named struct{ Store }

func (named) RefIsName() {}

type namedHashing struct {
	named
	Hashing
}

type uncachedKey struct{}

// Uncached marks ctx so that a Get under it skips any read cache: it neither
// reads from the cache nor adds to it (#661).
func Uncached(ctx context.Context) context.Context {
	return context.WithValue(ctx, uncachedKey{}, true)
}

// IsUncached says whether ctx is marked by Uncached.
func IsUncached(ctx context.Context) bool { return ctx.Value(uncachedKey{}) != nil }
