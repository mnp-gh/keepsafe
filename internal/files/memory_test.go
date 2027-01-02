package files

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

// Moves share the memory: one that doesn't fit waits for those before it,
// and one larger than all of it goes alone (#613).
func TestMovesShareMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		memory := NewMemory()
		first, err := memory.hold(t.Context(), chunkMemory, chunkMemory/2)
		if err != nil {
			t.Fatal(err)
		}
		second, err := memory.hold(t.Context(), chunkMemory, chunkMemory/2)
		if err != nil {
			t.Fatal(err)
		}
		held := false
		go func() {
			free, err := memory.hold(t.Context(), chunkMemory, 2*chunkMemory)
			if err != nil {
				t.Error(err)
				return
			}
			held = true
			free()
		}()
		synctest.Wait()
		first()
		synctest.Wait()
		if held {
			t.Error("the largest move didn't wait for the second")
		}
		second()
		synctest.Wait()
		if !held {
			t.Error("the largest move still waits with nothing held")
		}
	})
}

func TestWaitingForMemoryStopsWhenContextEnds(t *testing.T) {
	memory := NewMemory()
	free, err := memory.hold(t.Context(), chunkMemory, chunkMemory)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := memory.hold(ctx, chunkMemory, 1); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

// Storing shares the moves' memory: a Chunk that is buffered as it is sent
// waits for room, and one that isn't goes at once (#648).
func TestStoringSharesMemoryWithMoves(t *testing.T) {
	f := newFiles(t)
	f.Memory = NewMemory()
	free, err := f.Memory.hold(t.Context(), chunkMemory, chunkMemory)
	if err != nil {
		t.Fatal(err)
	}
	f.newFile(t, "", "small.bin", "small")
	if err := f.store(t.Context(), f.staging.Versions()[0]); err != nil {
		t.Fatalf("a small file waited for memory: %v", err)
	}
	f.newFile(t, "", "big.bin", randomText(17<<20))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.store(ctx, f.staging.Versions()[0]); !errors.Is(err, context.Canceled) || f.staging.Versions()[0].Chunks[0].Stored() {
		t.Fatalf("a big file didn't wait for memory: %v", err)
	}
	free()
	if err := f.store(t.Context(), f.staging.Versions()[0]); err != nil {
		t.Fatal(err)
	}
	if !f.Memory.large.TryAcquire(chunkMemory) {
		t.Error("Storing kept its memory")
	}
}
