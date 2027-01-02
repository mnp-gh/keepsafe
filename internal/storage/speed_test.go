package storage_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

type slow struct {
	*storagetest.Named
	takes time.Duration
	fails bool
}

func (store slow) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	time.Sleep(store.takes)
	if store.fails {
		return "", errors.New("refused")
	}
	return store.Named.Put(ctx, name, data, size)
}

func (store slow) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	time.Sleep(store.takes)
	return store.Named.Get(ctx, ref, offset, length)
}

// Each way is measured apart over the last minute, a failed transfer isn't
// counted, and nothing shows once the account is idle (#615).
func TestSpeedOverTheLastMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		speed := &storage.Speed{}
		store := storage.StoreWithTimeouts(slow{&storagetest.Named{}, 2 * time.Second, false}, speed)
		if _, err := store.Put(t.Context(), "a", strings.NewReader(strings.Repeat("x", 4000)), 4000); err != nil {
			t.Fatal(err)
		}
		if got := speed.Rate(); got != (storage.Rate{Up: 2000}) {
			t.Errorf("after sending: %+v", got)
		}
		if _, err := store.Get(t.Context(), "a", 0, 1000); err != nil {
			t.Fatal(err)
		}
		if got := speed.Rate(); got != (storage.Rate{Up: 2000, Down: 500}) {
			t.Errorf("after reading too: %+v", got)
		}
		failing := storage.StoreWithTimeouts(slow{&storagetest.Named{}, time.Second, true}, speed)
		if _, err := failing.Put(t.Context(), "b", strings.NewReader("x"), 1); err == nil {
			t.Fatal("didn't fail")
		}
		if got := speed.Rate(); got.Up != 2000 {
			t.Errorf("a failed transfer counted: %+v", got)
		}
		time.Sleep(61 * time.Second)
		if got := speed.Rate(); got != (storage.Rate{}) {
			t.Errorf("idle: %+v", got)
		}
	})
}

// A transfer longer than the minute keeps the last speed showing while it
// runs, and counts only its share of the minute once done (#615).
func TestSpeedDuringALongTransfer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		speed := &storage.Speed{}
		send := func(takes time.Duration, size int) {
			store := storage.StoreWithTimeouts(slow{&storagetest.Named{}, takes, false}, speed)
			if _, err := store.Put(t.Context(), "a", strings.NewReader(strings.Repeat("x", size)), int64(size)); err != nil {
				t.Error(err)
			}
		}
		send(time.Second, 3000)
		speed.Rate()
		go send(110*time.Second, 110_000)
		time.Sleep(100 * time.Second)
		if got := speed.Rate(); got.Up != 3000 {
			t.Errorf("during: %+v", got)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := speed.Rate(); got.Up != 1000 {
			t.Errorf("after: %+v", got)
		}
	})
}

// A speed test measures both ways and leaves nothing behind (#615).
func TestASpeedTestLeavesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		named := &storagetest.Named{}
		rate, err := storage.TestSpeed(t.Context(), slow{named, 4 * time.Second, false})
		if want := int64(storage.SpeedTestSize / 4); err != nil || rate != (storage.Rate{Down: want, Up: want}) {
			t.Errorf("TestSpeed = %+v, %v", rate, err)
		}
		if left := named.Names(); len(left) != 0 {
			t.Errorf("left %v", left)
		}
		if _, err := storage.TestSpeed(t.Context(), slow{named, 0, true}); err == nil {
			t.Error("a refused test file is no error")
		}
	})
}
