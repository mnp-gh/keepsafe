package storage

import (
	"context"
	"io"
	"log"
	"sync"
)

// ByName makes a Store whose refs aren't its objects' names, such as a
// Telegram one, name them by their names as rclone's Stores do, so it can
// be a side of Both (#424). A Put replaces any object of the same name.
func ByName(store Store) NamedStore { return &byName{store: store} }

type byName struct {
	store Store
	mu    sync.Mutex
	refs  map[string][]string // each name's refs in the Store, oldest first; nil until listed
}

func (named *byName) List(ctx context.Context) ([]Object, error) {
	objects, err := named.store.List(ctx)
	if err != nil {
		return nil, err
	}
	refs := map[string][]string{}
	var listed []Object
	for _, object := range objects {
		if _, seen := refs[object.Name]; !seen {
			listed = append(listed, Object{Name: object.Name, Ref: object.Name, Size: object.Size, Created: object.Created})
		}
		refs[object.Name] = append(refs[object.Name], object.Ref)
	}
	named.mu.Lock()
	named.refs = refs
	named.mu.Unlock()
	return listed, nil
}

// refsOf are name's refs, listing the Store if it hasn't been or name is
// new to it.
func (named *byName) refsOf(ctx context.Context, name string) ([]string, error) {
	named.mu.Lock()
	refs, ok := named.refs[name]
	listed := named.refs != nil
	named.mu.Unlock()
	if ok || listed && ctx.Value(relist{}) == nil {
		return refs, nil
	}
	if _, err := named.List(ctx); err != nil {
		return nil, err
	}
	named.mu.Lock()
	defer named.mu.Unlock()
	return named.refs[name], nil
}

type relist struct{}

func (named *byName) RefIsName() {}

func (named *byName) Get(ctx context.Context, name string, offset, length int64) ([]byte, error) {
	refs, err := named.refsOf(context.WithValue(ctx, relist{}, true), name)
	if err != nil {
		return nil, err
	}
	if len(refs) == 0 {
		return nil, ErrNotFound
	}
	return named.store.Get(ctx, refs[len(refs)-1], offset, length)
}

func (named *byName) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	old, err := named.refsOf(ctx, name)
	if err != nil {
		return "", err
	}
	ref, err := named.store.Put(ctx, name, data, size)
	if err != nil {
		return "", err
	}
	kept := []string{ref}
	if len(old) > 0 {
		if err := named.store.Delete(ctx, old...); err != nil {
			log.Printf("Storage: %s replaced, the one before left: %v", name, err)
			kept = append(old, ref)
		}
	}
	named.mu.Lock()
	if named.refs == nil {
		named.refs = map[string][]string{}
	}
	named.refs[name] = kept
	named.mu.Unlock()
	return name, nil
}

func (named *byName) Delete(ctx context.Context, names ...string) error {
	var refs []string
	for _, name := range names {
		each, err := named.refsOf(ctx, name)
		if err != nil {
			return err
		}
		refs = append(refs, each...)
	}
	if len(refs) == 0 {
		return nil
	}
	if err := named.store.Delete(ctx, refs...); err != nil {
		return err
	}
	named.mu.Lock()
	for _, name := range names {
		delete(named.refs, name)
	}
	named.mu.Unlock()
	return nil
}
