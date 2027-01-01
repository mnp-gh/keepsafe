package storage_test

import (
	"context"
	"errors"
	"testing"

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
	fine.Get(t.Context(), "missing", 0, 1) // not found, not slowed down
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
