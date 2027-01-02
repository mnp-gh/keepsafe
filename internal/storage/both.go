package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

// Both is a Store kept on two Stores at once, as the Journal is on the two
// Journal Accounts (#360). An object counts as stored once both hold it: if
// one can't be reached, Put retries it until it can or ctx ends, rather than
// let the two differ. Reads use either. Both Stores name objects by the
// name given to Put, so that a ref fits either.
func Both(a, b NamedStore) *BothStores { return &BothStores{a, b} }

// BothStores is the Store Both gives.
type BothStores struct{ A, B NamedStore }

// RefIsName implements NamedStore.
func (both *BothStores) RefIsName() {}

var retryUpTo = 30 * time.Second

func (both *BothStores) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	body, err := io.ReadAll(io.LimitReader(data, size))
	if err != nil {
		return "", err
	}
	errs := make(chan error, 2)
	for _, store := range []NamedStore{both.A, both.B} {
		go func() { errs <- putUntilDone(ctx, store, name, body) }()
	}
	err = errors.Join(<-errs, <-errs)
	return name, err
}

func putUntilDone(ctx context.Context, store NamedStore, name string, body []byte) error {
	wait := time.Second
	for {
		_, err := store.Put(ctx, name, bytes.NewReader(body), int64(len(body)))
		if err == nil {
			return nil
		}
		log.Printf("Storage: %s: %v; trying again in %v", name, err, wait)
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(wait):
		}
		wait = min(2*wait, retryUpTo)
	}
}

func (both *BothStores) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	data, err := both.A.Get(ctx, ref, offset, length)
	if err == nil {
		return data, nil
	}
	data, errB := both.B.Get(ctx, ref, offset, length)
	if errB == nil {
		return data, nil
	}
	return nil, errors.Join(err, errB)
}

func (both *BothStores) Delete(ctx context.Context, refs ...string) error {
	return errors.Join(both.A.Delete(ctx, refs...), both.B.Delete(ctx, refs...))
}

// List lists both at once and merges them by name, or lists the one that
// answers.
func (both *BothStores) List(ctx context.Context) ([]Object, error) {
	var b []Object
	var errB error
	listedB := make(chan struct{})
	go func() {
		defer close(listedB)
		b, errB = both.B.List(ctx)
	}()
	a, errA := both.A.List(ctx)
	<-listedB
	switch {
	case errA != nil && errB != nil:
		return nil, errors.Join(errA, errB)
	case errA != nil:
		return b, nil
	case errB != nil:
		return a, nil
	}
	seen := map[string]bool{}
	for _, object := range a {
		seen[object.Name] = true
	}
	for _, object := range b {
		if !seen[object.Name] {
			a = append(a, object)
		}
	}
	return a, nil
}

// Reachable says whether both Stores answer a List.
func (both *BothStores) Reachable(ctx context.Context) error {
	_, errA := both.A.List(ctx)
	_, errB := both.B.List(ctx)
	return errors.Join(errA, errB)
}

// Even copies to each Store what only the other holds, such as a Journal
// Record a Put cut short left on one.
func (both *BothStores) Even(ctx context.Context) error {
	return errors.Join(CopyMissing(ctx, both.A, both.B, nil), CopyMissing(ctx, both.B, both.A, nil))
}

const copiesAtOnce = 16

// CopyMissing copies each object in from that to has none of the same name
// of, several at once, reporting each one copied of those to copy.
func CopyMissing(ctx context.Context, from, to Store, report func(done, total int)) error {
	missing, err := missingFrom(ctx, from, to)
	if err != nil {
		return err
	}
	if report == nil {
		report = func(int, int) {}
	}
	report(0, len(missing))
	var mu sync.Mutex
	done := 0
	copies, ctx := errgroup.WithContext(ctx)
	copies.SetLimit(copiesAtOnce)
	for _, object := range missing {
		copies.Go(func() error {
			if err := copyObject(ctx, from, to, object); err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			done++
			report(done, len(missing))
			return nil
		})
	}
	return copies.Wait()
}

func missingFrom(ctx context.Context, from, to Store) ([]Object, error) {
	have, err := to.List(ctx)
	if err != nil {
		return nil, err
	}
	listed, err := from.List(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, object := range have {
		names[object.Name] = true
	}
	var missing []Object
	for _, object := range listed {
		if !names[object.Name] {
			missing = append(missing, object)
			names[object.Name] = true
		}
	}
	return missing, nil
}

func copyObject(ctx context.Context, from, to Store, object Object) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := from.Get(ctx, object.Ref, 0, object.Size)
	if err != nil {
		return err
	}
	_, err = to.Put(ctx, object.Name, bytes.NewReader(data), object.Size)
	return err
}
