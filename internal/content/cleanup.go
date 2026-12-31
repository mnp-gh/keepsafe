package content

import (
	"context"
	"log"
	"time"
)

// OrphanAge is how old a Chunk no Version refers to must be before Cleanup
// deletes it. Younger ones may belong to an upload whose Journal Record is
// still on its way, since Chunks are stored before the record that points
// to them.
const OrphanAge = 24 * time.Hour

// Cleanup runs after each rebuild. It deletes Chunks that none of versions
// refers to and that are older than OrphanAge, and returns the Versions with
// a Chunk missing as damaged, deleting nothing of theirs. It only lists the
// Store; no Chunk is downloaded.
func Cleanup(ctx context.Context, store Stores, versions []Version, now time.Time) (damaged []Version, err error) {
	listed, err := store.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	stored, unlisted := map[Place]bool{}, map[string]bool{}
	for _, each := range listed {
		if each.Err != nil {
			log.Printf("Cleanup: %v; its pieces count as present until it can be listed", each.Err)
			unlisted[each.Account] = true
		}
		for _, object := range each.Objects {
			stored[Place{Account: each.Account, Ref: object.Ref}] = true
		}
	}

	referenced := map[Place]bool{}
	for _, version := range versions {
		isDamaged := false
		for _, chunk := range version.Chunks {
			for _, place := range chunk.Locations() {
				referenced[place] = true
			}
			isDamaged = isDamaged || missing(chunk, stored, unlisted)
		}
		if version.Thumbnail != nil {
			for _, place := range version.Thumbnail.Locations() {
				referenced[place] = true // a lost thumbnail doesn't damage the Version
			}
		}
		if isDamaged {
			damaged = append(damaged, version)
		}
	}

	var orphans []Place
	for _, each := range listed {
		for _, object := range each.Objects {
			if place := (Place{Account: each.Account, Ref: object.Ref}); !referenced[place] && now.Sub(object.Created) > OrphanAge {
				orphans = append(orphans, place)
			}
		}
	}
	return damaged, store.DeleteAt(ctx, orphans...)
}

// missing says whether too few of a Chunk's objects are listed to read it:
// none of its copies, more pieces than it has parity, or a whole Chunk's
// only object. An object on an account that couldn't be listed isn't
// counted lost: a failing account doesn't damage Versions.
func missing(chunk Chunk, stored map[Place]bool, unlisted map[string]bool) bool {
	lost := 0
	for _, place := range chunk.Locations() {
		if !stored[place] && !unlisted[place.Account] {
			lost++
		}
	}
	switch {
	case !chunk.Placed():
		return chunk.Ref == "" || lost > 0 // no Ref: lost before a restore
	case chunk.Scheme.Copies > 0:
		return lost == len(chunk.Places)
	}
	return lost > chunk.Scheme.Parity
}
