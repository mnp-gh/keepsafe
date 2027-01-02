package files

import (
	"context"

	"golang.org/x/sync/semaphore"
)

const moveMemory = 192 << 20

// Memory is what moving Chunks may hold in memory at once, shared by the
// drive and every Compartment (#613). A nil one has no limit.
type Memory struct {
	held  *semaphore.Weighted
	bytes int64
}

// NewMemory is 192 MiB for moves: as much as the largest Chunk coded 4+2
// takes. A move that takes more waits to go alone.
func NewMemory() *Memory {
	return &Memory{semaphore.NewWeighted(moveMemory), moveMemory}
}

func (memory *Memory) hold(ctx context.Context, bytes int64) (free func(), err error) {
	if memory == nil {
		return func() {}, nil
	}
	bytes = min(bytes, memory.bytes)
	if err := memory.held.Acquire(ctx, bytes); err != nil {
		return nil, err
	}
	return func() { memory.held.Release(bytes) }, nil
}
