package content

import (
	"context"
	"time"

	"github.com/mnp-gh/keepsafe/internal/storage"
)

// OrphanAge is how old a Chunk no Version refers to must be before Cleanup
// deletes it. Younger ones may belong to an upload whose Journal Record is
// still on its way, since Chunks are stored before the record that points
// to them.
const OrphanAge = 24 * time.Hour

// Cleanup runs after each rebuild. It deletes Chunks that none of versions
// refers to and that are older than OrphanAge, and returns the Versions with
// a Chunk missing as damaged, deleting nothing of theirs. It lists message
// IDs only; no Chunk is downloaded.
func Cleanup(ctx context.Context, channel storage.Channel, versions []Version, now time.Time) (damaged []Version, err error) {
	messages, err := channel.List(ctx, 0)
	if err != nil {
		return nil, err
	}
	stored := map[int]bool{}
	for _, message := range messages {
		stored[message.ID] = true
	}

	referenced := map[int]bool{}
	for _, version := range versions {
		isDamaged := false
		for _, chunk := range version.Chunks {
			referenced[chunk.MessageID] = true
			isDamaged = isDamaged || !stored[chunk.MessageID]
		}
		if isDamaged {
			damaged = append(damaged, version)
		}
	}

	var orphans []int
	for _, message := range messages {
		if !referenced[message.ID] && now.Sub(message.Sent) > OrphanAge {
			orphans = append(orphans, message.ID)
		}
	}
	return damaged, channel.Delete(ctx, orphans...)
}
