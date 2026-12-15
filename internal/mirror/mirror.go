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
	present := map[string]bool{}
	for _, object := range listed {
		present[object.Name] = true
	}
	var missing []Object
	keep := map[string]bool{}
	for _, object := range wanted {
		if !present[object.Name] && !keep[object.Name] {
			missing = append(missing, object)
		}
		keep[object.Name] = true
	}
	var lost error
	for i, object := range missing {
		// shortcut: holds one object (a Chunk is at most 128 MB) in memory; stream it if memory gets tight.
		data, err := from.Get(ctx, object.Ref, 0, object.Size)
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
	var unwanted []string
	for _, object := range listed {
		if !keep[object.Name] {
			unwanted = append(unwanted, object.Ref)
		}
	}
	if err := to.Delete(ctx, unwanted...); err != nil {
		return behind, err
	}
	return behind, lost
}

// Chunks is what the Mirror's Content Store should hold for versions: each
// of their stored objects.
func Chunks(versions []content.Version) []Object {
	var objects []Object
	for _, version := range versions {
		for _, chunk := range version.Objects() {
			objects = append(objects, Object{chunk.ID, chunk.Ref, chunk.Size})
		}
	}
	return objects
}

// All is what the Mirror's Journal Store should hold: everything in the
// drive's own.
func All(listed []storage.Object) []Object {
	var objects []Object
	for _, object := range listed {
		objects = append(objects, Object{object.Name, object.Ref, object.Size})
	}
	return objects
}
