package content

import (
	"context"
	"time"

	"keepsafe/internal/storage"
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
func Cleanup(ctx context.Context, store storage.Store, versions []Version, now time.Time) (damaged []Version, err error) {
	objects, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	stored := map[string]bool{}
	for _, object := range objects {
		stored[object.Ref] = true
	}

	referenced := map[string]bool{}
	for _, version := range versions {
		isDamaged := false
		for _, chunk := range version.Chunks {
			referenced[chunk.Ref] = true
			isDamaged = isDamaged || !stored[chunk.Ref]
		}
		if version.Thumbnail != nil {
			referenced[version.Thumbnail.Ref] = true // a lost thumbnail doesn't damage the Version
		}
		if isDamaged {
			damaged = append(damaged, version)
		}
	}

	var orphans []string
	for _, object := range objects {
		if !referenced[object.Ref] && now.Sub(object.Created) > OrphanAge {
			orphans = append(orphans, object.Ref)
		}
	}
	return damaged, store.Delete(ctx, orphans...)
}
