package storage_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// Objects are copied 16 at once, each reported as it lands (#612).
func TestCopyMissingCopiesSeveralAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		from, to := &storagetest.Named{}, &storagetest.Named{}
		for i := range 32 {
			if _, err := from.Put(t.Context(), fmt.Sprint(i), strings.NewReader("x"), 1); err != nil {
				t.Fatal(err)
			}
		}
		began := time.Now()
		var reports []int
		err := storage.CopyMissing(t.Context(), from, slow{to, time.Second, false}, func(done, total int) {
			if total != 32 {
				t.Errorf("total %d", total)
			}
			reports = append(reports, done)
		})
		if err != nil || len(to.Names()) != 32 {
			t.Fatalf("copied %d, %v", len(to.Names()), err)
		}
		if took := time.Since(began); took != 2*time.Second {
			t.Errorf("took %v, want 2s", took)
		}
		if len(reports) != 33 || reports[0] != 0 || reports[32] != 32 {
			t.Errorf("reported %v", reports)
		}
	})
}

// A failure stops the rest and is returned.
func TestCopyMissingStopsAtAFailure(t *testing.T) {
	from := &storagetest.Named{}
	if _, err := from.Put(t.Context(), "a", strings.NewReader("x"), 1); err != nil {
		t.Fatal(err)
	}
	if err := storage.CopyMissing(context.Background(), from, slow{&storagetest.Named{}, 0, true}, nil); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("CopyMissing = %v", err)
	}
}
