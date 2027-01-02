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
		first, err := memory.hold(t.Context(), moveMemory/2)
		if err != nil {
			t.Fatal(err)
		}
		second, err := memory.hold(t.Context(), moveMemory/2)
		if err != nil {
			t.Fatal(err)
		}
		held := false
		go func() {
			free, err := memory.hold(t.Context(), 2*moveMemory)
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
	free, err := memory.hold(t.Context(), moveMemory)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := memory.hold(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}
