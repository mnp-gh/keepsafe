package storage

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"time"
)

// Throttles counts, by account, the answers that asked to slow down
// (#474): what reaches the Gateway once the account's own retries, such
// as the rclone sidecar's, have given up.
type Throttles struct {
	mu    sync.Mutex
	waits map[string]Waits
}

// Note counts one slow-down of account, asking for wait (0 when it
// didn't say).
func (throttles *Throttles) Note(account string, wait time.Duration) {
	throttles.mu.Lock()
	defer throttles.mu.Unlock()
	if throttles.waits == nil {
		throttles.waits = map[string]Waits{}
	}
	waits := throttles.waits[account]
	waits.Count++
	waits.Last, waits.At = wait, time.Now()
	throttles.waits[account] = waits
}

// TimedOut counts one Put or Get on account that ran out of time.
func (throttles *Throttles) TimedOut(account string) {
	throttles.mu.Lock()
	defer throttles.mu.Unlock()
	if throttles.waits == nil {
		throttles.waits = map[string]Waits{}
	}
	waits := throttles.waits[account]
	waits.Timeouts++
	throttles.waits[account] = waits
}

func timedOut(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil
}

// All are the slow-downs so far, by account.
func (throttles *Throttles) All() map[string]Waits {
	throttles.mu.Lock()
	defer throttles.mu.Unlock()
	all := make(map[string]Waits, len(throttles.waits))
	for account, waits := range throttles.waits {
		all[account] = waits
	}
	return all
}

// Watch wraps store so each rate-limited answer, and each Put or Get that
// runs out of time, is noted against account.
func (throttles *Throttles) Watch(account string, store Store) Store {
	watched := watchedStore{store, func(err error) error {
		if RateLimited(err) {
			log.Printf("Storage Account %s: asked to slow down: %v", account, err)
			throttles.Note(account, 0)
		}
		return err
	}, func(ctx context.Context, err error) {
		if timedOut(ctx, err) {
			throttles.TimedOut(account)
		}
	}}
	if hashing, ok := store.(Hashing); ok {
		return watchedHashing{watched, hashing}
	}
	return watched
}

// RateLimited says whether err is a storage provider asking to slow down:
// Google's rateLimitExceeded or 429, or S3's SlowDown.
func RateLimited(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	for _, sign := range []string{"ratelimitexceeded", "rate limit exceeded", "too many requests", "toomanyrequests", "slowdown", "slow down"} {
		if strings.Contains(text, sign) {
			return true
		}
	}
	return false
}

type watchedStore struct {
	Store
	noted func(error) error
	late  func(context.Context, error)
}

func (store watchedStore) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	ref, err := store.Store.Put(ctx, name, data, size)
	store.late(ctx, err)
	return ref, store.noted(err)
}

func (store watchedStore) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	data, err := store.Store.Get(ctx, ref, offset, length)
	store.late(ctx, err)
	return data, store.noted(err)
}

func (store watchedStore) Delete(ctx context.Context, refs ...string) error {
	return store.noted(store.Store.Delete(ctx, refs...))
}

func (store watchedStore) List(ctx context.Context) ([]Object, error) {
	objects, err := store.Store.List(ctx)
	return objects, store.noted(err)
}

type watchedHashing struct {
	watchedStore
	hashing Hashing
}

func (store watchedHashing) PutHashed(ctx context.Context, name string, data io.Reader, size int64, sha256 string) (string, error) {
	ref, err := store.hashing.PutHashed(ctx, name, data, size, sha256)
	store.late(ctx, err)
	return ref, store.noted(err)
}

func (store watchedHashing) Hash(ctx context.Context, ref string) (string, error) {
	sum, err := store.hashing.Hash(ctx, ref)
	return sum, store.noted(err)
}
