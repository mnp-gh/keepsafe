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
	// Run connects, calls connected with the account it is connected as, and
	// then blocks until ctx ends or the connection fails. A backend with no
	// lasting connection calls connected at once and waits for ctx.
	Run(ctx context.Context, connected func(account string)) error

	// Store finds the Store with this name, creating it if there is none. It
	// works only while Run is connected.
	Store(ctx context.Context, name string) (Store, error)
}

// Interactive is a Backend that needs a one-time login at a terminal, such
// as Telegram's phone, code and password. `keepsafe login` runs it.
type Interactive interface {
	Login(ctx context.Context, in io.Reader, out io.Writer, readSecret func() (string, error)) error
}

// ErrNotFound means an object is not in the Store, for example because it
// was deleted.
var ErrNotFound = errors.New("storage: object not found")

// Object is one stored object.
type Object struct {
	Ref     string // where the backend keeps it; opaque to everyone else
	Name    string // as given to Put; several objects may share one
	Size    int64
	Created time.Time
}

// Store is one of the drive's two named sets of objects, the Content Store
// and the Journal Store (ADR-0007). Each object holds one sealed object.
type Store interface {
	// Put uploads size bytes from data as a new object called name, and
	// returns its ref.
	Put(ctx context.Context, name string, data io.Reader, size int64) (ref string, err error)
	// Get returns length bytes of an object starting at offset, fetching only
	// that range. A missing object gives ErrNotFound.
	Get(ctx context.Context, ref string, offset, length int64) ([]byte, error)
	// Delete removes objects. Refs that are already gone are ignored.
	Delete(ctx context.Context, refs ...string) error
	// List returns every object in the Store, in no particular order.
	List(ctx context.Context) ([]Object, error)
}
