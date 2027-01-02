package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"maps"
	"slices"
	"sync"
	"time"
)

// Copies is a Store kept on several Stores at once, as the Journal is on
// the Journal Accounts (#360). An object counts as stored once all hold it:
// if one can't be reached, Put retries it until it can, it is dropped or ctx
// ends, rather than let them differ. Reads use any. The Stores name objects
// by the name given to Put, so that a ref fits each.
type Copies struct {
	mu   sync.Mutex
	each map[string]copyStore
}

type copyStore struct {
	NamedStore
	kept context.Context
	drop context.CancelFunc
}

// Both is a Store kept on two Stores at once.
func Both(a, b NamedStore) *Copies { return CopiesOn(map[string]NamedStore{"a": a, "b": b}) }

// CopiesOn is a Store kept on all of stores, by any ID.
func CopiesOn(stores map[string]NamedStore) *Copies {
	copies := &Copies{each: map[string]copyStore{}}
	for id, store := range stores {
		copies.Join(id, store)
	}
	return copies
}

// Join adds a Store that already holds what the others do, for every Put
// from now on (#554).
func (copies *Copies) Join(id string, store NamedStore) {
	copies.mu.Lock()
	defer copies.mu.Unlock()
	kept, drop := context.WithCancel(context.Background())
	copies.each[id] = copyStore{store, kept, drop}
}

// Drop takes a Store out: no Put waits for it any more, not even one under
// way (#554).
func (copies *Copies) Drop(id string) {
	copies.mu.Lock()
	defer copies.mu.Unlock()
	if each, ok := copies.each[id]; ok {
		each.drop()
		delete(copies.each, id)
	}
}

func (copies *Copies) stores() []copyStore {
	copies.mu.Lock()
	defer copies.mu.Unlock()
	var stores []copyStore
	for _, id := range slices.Sorted(maps.Keys(copies.each)) {
		stores = append(stores, copies.each[id])
	}
	return stores
}

func (copies *Copies) onEach(do func(copyStore) error) error {
	stores := copies.stores()
	failed := make([]error, len(stores))
	var running sync.WaitGroup
	for i, store := range stores {
		running.Go(func() { failed[i] = do(store) })
	}
	running.Wait()
	return errors.Join(failed...)
}

// RefIsName implements NamedStore.
func (copies *Copies) RefIsName() {}

var retryUpTo = 30 * time.Second

func (copies *Copies) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	body, err := io.ReadAll(io.LimitReader(data, size))
	if err != nil {
		return "", err
	}
	return name, copies.onEach(func(store copyStore) error { return store.putUntilDone(ctx, name, body) })
}

func (store copyStore) putUntilDone(ctx context.Context, name string, body []byte) error {
	putting, stop := context.WithCancel(ctx)
	defer stop()
	defer context.AfterFunc(store.kept, stop)()
	wait := time.Second
	for {
		_, err := store.Put(putting, name, bytes.NewReader(body), int64(len(body)))
		if err == nil || store.kept.Err() != nil {
			return nil
		}
		log.Printf("Storage: %s: %v; trying again in %v", name, err, wait)
		select {
		case <-store.kept.Done():
			return nil
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(wait):
		}
		wait = min(2*wait, retryUpTo)
	}
}

func (copies *Copies) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	var failed []error
	for _, store := range copies.stores() {
		data, err := store.Get(ctx, ref, offset, length)
		if err == nil {
			return data, nil
		}
		failed = append(failed, err)
	}
	return nil, errors.Join(failed...)
}

func (copies *Copies) Delete(ctx context.Context, refs ...string) error {
	return copies.onEach(func(store copyStore) error { return store.Delete(ctx, refs...) })
}

// List lists all at once and merges them by name, from those that answer.
func (copies *Copies) List(ctx context.Context) ([]Object, error) {
	var mu sync.Mutex
	seen := map[string]bool{}
	var merged []Object
	answered := false
	err := copies.onEach(func(store copyStore) error {
		listed, err := store.List(ctx)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		answered = true
		for _, object := range listed {
			if !seen[object.Name] {
				seen[object.Name] = true
				merged = append(merged, object)
			}
		}
		return nil
	})
	if !answered && err != nil {
		return nil, err
	}
	return merged, nil
}

// Reachable says whether every Store answers a List.
func (copies *Copies) Reachable(ctx context.Context) error {
	return copies.onEach(func(store copyStore) error {
		_, err := store.List(ctx)
		return err
	})
}

// Even copies to each Store what only others hold, such as a Journal
// Record a Put cut short left on one.
func (copies *Copies) Even(ctx context.Context) error {
	return copies.onEach(func(store copyStore) error { return CopyMissing(ctx, copies, store, nil) })
}
