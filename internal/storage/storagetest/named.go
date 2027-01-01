package storagetest

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"obsignet/internal/storage"
)

// ErrDown is what a Named Store set Down answers.
var ErrDown = errors.New("storagetest: unreachable")

// Named is a Store that refs objects by name, as rclone's S3 does, and
// replaces an object put again under the same name.
type Named struct {
	mu      sync.Mutex
	down    bool
	objects map[string][]byte
}

// RefIsName implements storage.NamedStore.
func (store *Named) RefIsName() {}

// Data returns an object's stored bytes, which a test may change in
// place, or nil if it is gone.
func (store *Named) Data(name string) []byte {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.objects[name]
}

// SetDown makes every call fail with ErrDown, or work again.
func (store *Named) SetDown(down bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.down = down
}

// Names are the objects' names, sorted.
func (store *Named) Names() []string {
	store.mu.Lock()
	defer store.mu.Unlock()
	return slices.Sorted(maps.Keys(store.objects))
}

func (store *Named) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	body, err := io.ReadAll(io.LimitReader(data, size))
	if err != nil {
		return "", err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.down {
		return "", ErrDown
	}
	if store.objects == nil {
		store.objects = map[string][]byte{}
	}
	store.objects[name] = body
	return name, nil
}

func (store *Named) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.down {
		return nil, ErrDown
	}
	body, ok := store.objects[ref]
	if !ok {
		return nil, storage.ErrNotFound
	}
	if offset < 0 || length < 0 || offset+length > int64(len(body)) {
		return nil, io.ErrUnexpectedEOF
	}
	return slices.Clone(body[offset : offset+length]), nil
}

func (store *Named) Delete(ctx context.Context, refs ...string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.down {
		return ErrDown
	}
	for _, ref := range refs {
		delete(store.objects, ref)
	}
	return nil
}

func (store *Named) List(ctx context.Context) ([]storage.Object, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.down {
		return nil, ErrDown
	}
	var list []storage.Object
	for name, body := range store.objects {
		list = append(list, storage.Object{Ref: name, Name: name, Size: int64(len(body)), Created: time.Time{}})
	}
	return list, nil
}
