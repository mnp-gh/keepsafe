package storage

import (
	"bytes"
	"context"
	"sync"

	"golang.org/x/sync/errgroup"
)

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
