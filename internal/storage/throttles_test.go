package storage_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

type limited struct{ storage.Store }

func (limited) Get(context.Context, string, int64, int64) ([]byte, error) {
	return nil, errors.New("googleapi: Error 403: User Rate Limit Exceeded, userRateLimitExceeded")
}

// A rate-limited answer is counted against its account; others aren't
// (#474).
func TestThrottlesCountRateLimitedAnswers(t *testing.T) {
	var throttles storage.Throttles
	slow := throttles.Watch("gdrive-3", limited{&storagetest.Store{}})
	fine := throttles.Watch("gdrive-1", &storagetest.Store{})
	slow.Get(t.Context(), "x", 0, 1)
	slow.Get(t.Context(), "x", 0, 1)
	fine.Get(t.Context(), "missing", 0, 1)
	all := throttles.All()
	if len(all) != 1 || all["gdrive-3"].Count != 2 || all["gdrive-3"].At.IsZero() {
		t.Errorf("waits %+v", all)
	}
	for text, want := range map[string]bool{
		"503 SlowDown: Please reduce your request rate": true,
		"429 Too Many Requests":                         true,
		"storage: object not found":                     false,
	} {
		if got := storage.RateLimited(errors.New(text)); got != want {
			t.Errorf("RateLimited(%q) = %v", text, got)
		}
	}
}

type stalled struct{ storagetest.Store }

func (*stalled) Put(ctx context.Context, _ string, _ io.Reader, _ int64) (string, error) {
	<-ctx.Done()
	return "", fmt.Errorf("put: %w", ctx.Err())
}

func (*stalled) Get(ctx context.Context, _ string, _, _ int64) ([]byte, error) {
	<-ctx.Done()
	return nil, fmt.Errorf("get: %w", ctx.Err())
}

type stalledBackend struct{ storage.Backend }

func (stalledBackend) Store(context.Context, string) (storage.Store, error) { return &stalled{}, nil }

// A Put or Get that runs out of its own time is counted apart from the
// slow-downs asked for; one its caller gave up on isn't (#639).
func TestThrottlesCountTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var throttles storage.Throttles
		backend := storage.WithTimeouts(stalledBackend{})
		own, err := backend.Store(t.Context(), "content")
		if err != nil {
			t.Fatal(err)
		}
		hurried, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		for _, store := range []storage.Store{throttles.Watch("a", storage.StoreWithTimeouts(&stalled{}, nil)), own} {
			store.Put(t.Context(), "x", strings.NewReader("x"), 1)
			store.Get(t.Context(), "x", 0, 1)
			store.Get(hurried, "x", 0, 1)
		}
		if got := throttles.All()["a"]; got.Timeouts != 2 || got.Count != 0 {
			t.Errorf("an account's waits %+v", got)
		}
		if got := backend.(storage.Throttled).Waits(); got.Timeouts != 2 || got.Count != 0 {
			t.Errorf("the Backend's waits %+v", got)
		}
	})
}
