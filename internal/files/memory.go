package files

import (
	"context"

	"golang.org/x/sync/semaphore"

	"obsignet/internal/placement"
)

const (
	chunkMemory = 192 << 20
	smallMemory = 8 << 20
)

// Memory is what moving and Storing Chunks may hold in memory at once,
// shared by the drive and every Compartment (#613, #648). What doesn't fit
// waits, first come first served. Chunks under placement.SmallFile have some
// of their own, so they never wait for a large one (#652). A nil one has no
// limit.
type Memory struct {
	large, small *semaphore.Weighted
}

// NewMemory is 192 MiB, as much as moving the largest Chunk coded 4+2 takes,
// and 8 MiB for small ones. What takes more waits to go alone.
func NewMemory() *Memory {
	return &Memory{semaphore.NewWeighted(chunkMemory), semaphore.NewWeighted(smallMemory)}
}

func (memory *Memory) hold(ctx context.Context, size, bytes int64) (free func(), err error) {
	if memory == nil || bytes == 0 {
		return func() {}, nil
	}
	from, most := memory.large, int64(chunkMemory)
	if size < placement.SmallFile {
		from, most = memory.small, smallMemory
	}
	bytes = min(bytes, most)
	if err := from.Acquire(ctx, bytes); err != nil {
		return nil, err
	}
	return func() { from.Release(bytes) }, nil
}
