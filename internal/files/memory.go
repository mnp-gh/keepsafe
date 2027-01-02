package files

import (
	"context"

	"golang.org/x/sync/semaphore"
)

const chunkMemory = 192 << 20

// Memory is what moving and Storing Chunks may hold in memory at once,
// shared by the drive and every Compartment (#613, #648). What doesn't fit
// waits, first come first served. A nil one has no limit.
type Memory struct {
	held  *semaphore.Weighted
	bytes int64
}

// NewMemory is 192 MiB: as much as moving the largest Chunk coded 4+2
// takes. What takes more waits to go alone.
func NewMemory() *Memory {
	return &Memory{semaphore.NewWeighted(chunkMemory), chunkMemory}
}

func (memory *Memory) hold(ctx context.Context, bytes int64) (free func(), err error) {
	if memory == nil || bytes == 0 {
		return func() {}, nil
	}
	bytes = min(bytes, memory.bytes)
	if err := memory.held.Acquire(ctx, bytes); err != nil {
		return nil, err
	}
	return func() { memory.held.Release(bytes) }, nil
}
