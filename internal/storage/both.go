package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"time"
)

// Both is a Store kept on two Stores at once, as the Journal is on the two
// Journal Accounts (#360). An object counts as stored once both hold it: if
// one can't be reached, Put retries it until it can or ctx ends, rather than
// let the two differ. Reads use either. Both Stores must name objects by
// the name given to Put, as rclone's do, so that a ref fits either.
func Both(a, b Store) *BothStores { return &BothStores{a, b} }

// BothStores is the Store Both gives.
type BothStores struct{ A, B Store }

// retryUpTo is the longest wait between attempts at a Put that failed.
var retryUpTo = 30 * time.Second

func (both *BothStores) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	body, err := io.ReadAll(io.LimitReader(data, size))
	if err != nil {
		return "", err
	}
	errs := make(chan error, 2)
	for _, store := range []Store{both.A, both.B} {
		go func() { errs <- putUntilDone(ctx, store, name, body) }()
	}
	err = errors.Join(<-errs, <-errs)
	return name, err
}

// putUntilDone puts body, trying again after each failure until it goes in
// or ctx ends.
func putUntilDone(ctx context.Context, store Store, name string, body []byte) error {
	wait := time.Second
	for {
		ref, err := store.Put(ctx, name, bytes.NewReader(body), int64(len(body)))
		if err == nil && ref != name {
			return errors.New("storage: a Journal Account's Store names objects by something other than their name")
		}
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

// List lists both and merges them by name, or lists the one that answers.
func (both *BothStores) List(ctx context.Context) ([]Object, error) {
	a, errA := both.A.List(ctx)
	b, errB := both.B.List(ctx)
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

// CopyMissing copies each object in from that to has none of the same name
// of, reporting each one copied of those to copy.
func CopyMissing(ctx context.Context, from, to Store, report func(done, total int)) error {
	have, err := to.List(ctx)
	if err != nil {
		return err
	}
	listed, err := from.List(ctx)
	if err != nil {
		return err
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
	for i, object := range missing {
		if report != nil {
			report(i, len(missing))
		}
		data, err := from.Get(ctx, object.Ref, 0, object.Size)
		if err != nil {
			return err
		}
		if _, err := to.Put(ctx, object.Name, bytes.NewReader(data), object.Size); err != nil {
			return err
		}
	}
	if report != nil {
		report(len(missing), len(missing))
	}
	return nil
}
