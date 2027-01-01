package storage

import (
	"context"
	"errors"
	"io"
)

// ErrNoBackend means something was to be written to the Storage Backend of
// a drive that runs without one (#545).
var ErrNoBackend = errors.New("storage: the Storage Backend was removed")

// None is the Storage Backend of a drive that runs without one, once the
// Owner has removed it (#545). It holds nothing and takes nothing: every
// Store is empty and refuses Put, and as Sharing it lists no Store, opens
// an empty one for any ID, makes one that refuses Put, and drops nothing.
type None struct{}

var (
	_ Backend = None{}
	_ Sharing = None{}
)

// Run implements Backend: connected at once, as nobody.
func (None) Run(ctx context.Context, connected func(account, user string)) error {
	connected("", "")
	<-ctx.Done()
	return nil
}

// Store implements Backend.
func (None) Store(context.Context, string) (Store, error) { return noStore{}, nil }

// Stores implements Sharing.
func (None) Stores(context.Context) ([]StoreInfo, error) { return nil, nil }

// Open implements Sharing.
func (None) Open(context.Context, string) (Store, error) { return noStore{}, nil }

// Create implements Sharing.
func (None) Create(_ context.Context, title string) (StoreInfo, Store, error) {
	return StoreInfo{Title: title}, noStore{}, nil
}

// Drop implements Sharing.
func (None) Drop(context.Context, string) error { return nil }

type noStore struct{}

func (noStore) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", ErrNoBackend
}

func (noStore) Get(context.Context, string, int64, int64) ([]byte, error) { return nil, ErrNotFound }

func (noStore) Delete(context.Context, ...string) error { return nil }

func (noStore) List(context.Context) ([]Object, error) { return nil, nil }
