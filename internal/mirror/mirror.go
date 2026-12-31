// Package mirror keeps the Mirror in step with the drive (ADR-0011). It keeps
// no state of its own: each pass lists the Mirror, copies what is missing and
// deletes what is no longer wanted.
package mirror

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"keepsafe/internal/content"
	"keepsafe/internal/storage"
)

// Object is one object the Mirror should hold, and where the Storage
// Backend keeps it.
type Object struct {
	Name, Ref string
	Size      int64
	// get, if set, reads it instead of from.Get at Ref: for a Chunk, from
	// wherever its Places are (#356).
	get func(context.Context) ([]byte, error)
}

func (object Object) read(ctx context.Context, from storage.Store) ([]byte, error) {
	if object.get != nil {
		return object.get(ctx)
	}
	return from.Get(ctx, object.Ref, 0, object.Size)
}

// Reconcile makes to hold exactly wanted, copying from from, and returns
// how many wanted objects are still missing from to. An object missing from
// from too (a damaged Version) is skipped and reported; any other failure
// stops the pass, and the next one picks up where it left off.
func Reconcile(ctx context.Context, from, to storage.Store, wanted []Object) (behind int, err error) {
	listed, err := to.List(ctx)
	if err != nil {
		return len(wanted), err
	}
	// An object counts as present only once, and only at the wanted size:
	// a torn copy or a duplicate is deleted after the copies.
	size := map[string]int64{}
	for _, object := range wanted {
		size[object.Name] = object.Size
	}
	present := map[string]bool{}
	var unwanted []string
	for _, object := range listed {
		if want, ok := size[object.Name]; ok && want == object.Size && !present[object.Name] {
			present[object.Name] = true
		} else {
			unwanted = append(unwanted, object.Ref)
		}
	}
	var missing []Object
	for _, object := range wanted {
		if !present[object.Name] {
			missing = append(missing, object)
			present[object.Name] = true
		}
	}
	var lost error
	for i, object := range missing {
		// shortcut: holds one object (a Chunk is at most 128 MB) in memory; stream it if memory gets tight.
		data, err := object.read(ctx, from)
		if errors.Is(err, storage.ErrNotFound) {
			behind, lost = behind+1, fmt.Errorf("mirror: %s is missing from the Storage Backend: %w", object.Name, err)
			continue
		}
		if err == nil {
			_, err = to.Put(ctx, object.Name, bytes.NewReader(data), object.Size)
		}
		if err != nil {
			return behind + len(missing) - i, err
		}
	}
	if err := to.Delete(ctx, unwanted...); err != nil {
		return behind, err
	}
	return behind, lost
}

// Chunks is what the Mirror's Content Store should hold for versions: each
// of their stored objects.
func Chunks(stores content.Stores, versions []content.Version) []Object {
	var objects []Object
	for _, version := range versions {
		for _, chunk := range version.Objects() {
			objects = append(objects, Object{chunk.ID, chunk.Ref, chunk.Size, func(ctx context.Context) ([]byte, error) {
				return stores.GetChunk(ctx, chunk, 0, chunk.Size)
			}})
		}
	}
	return objects
}

// All is what the Mirror's Journal Store should hold: everything in the
// drive's own.
func All(listed []storage.Object) []Object {
	var objects []Object
	for _, object := range listed {
		objects = append(objects, Object{Name: object.Name, Ref: object.Ref, Size: object.Size})
	}
	return objects
}
