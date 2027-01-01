package accounts

import (
	"context"
	"log"
	"strings"
	"time"

	"obsignet/internal/config"
	"obsignet/internal/storage"
)

// Refresh reads each started account's free room, and seals again any
// secret the sidecar now holds differently, such as a refreshed OAuth token.
// An account whose login was refused is skipped while it waits (#598).
func (open *Open) Refresh(ctx context.Context) {
	pool, started := open.running()
	for _, account := range started {
		open.refresh(ctx, pool, account)
	}
}

func (open *Open) refresh(ctx context.Context, pool Pool, account config.Account) {
	room, err := pool.Room(ctx, account.ID, account.SizeGB<<30, account.Journal)
	if err == nil {
		open.runner.signedIn(account.ID)
		var options map[string]string
		if options, err = pool.Options(ctx, account.ID); err == nil {
			err = open.runner.Secrets.Keep(account.ID, open.backendKeys(account.ID), options)
		}
	}
	if err != nil {
		log.Printf("Storage Account %s: %v", account.ID, err)
		open.leave(account.ID, err)
		return
	}
	open.set(account.ID, func(state *State) {
		state.Room, state.State, state.RetryAt, state.TooMany = room, "ok", time.Time{}, false
	})
}

// Run refreshes at once and then every RefreshEvery until ctx ends, then
// seals the latest tokens and drops the accounts from the sidecar. Each
// time, it first tries again each account whose wait after a refused login
// is over (#598).
func (open *Open) Run(ctx context.Context) {
	ticker := time.NewTicker(RefreshEvery)
	defer ticker.Stop()
	var touched time.Time
	for {
		open.retryDue(ctx)
		open.Refresh(ctx)
		if pool, _ := open.running(); pool != nil && time.Since(touched) >= TouchEvery {
			open.Touch(ctx)
			touched = time.Now()
		}
		select {
		case <-ctx.Done():
			open.close()
			return
		case <-ticker.C:
		}
	}
}

func (open *Open) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open.adding.Lock()
	defer open.adding.Unlock()
	pool, started := open.running()
	if pool == nil {
		return
	}
	for _, account := range started {
		if options, err := pool.Options(ctx, account.ID); err == nil {
			if err := open.runner.Secrets.Keep(account.ID, open.backendKeys(account.ID), options); err != nil {
				log.Printf("Storage Account %s: sealing its token at Lock: %v", account.ID, err)
			}
		}
	}
	if err := pool.Stop(ctx); err != nil {
		log.Printf("Storage Accounts: stopping at Lock: %v", err)
	}
}

// Touch writes a small object to each account that is ok, and deletes it.
func (open *Open) Touch(ctx context.Context) {
	pool, started := open.running()
	for _, account := range started {
		if state := open.state(account.ID); state.State != "ok" || state.Removed {
			continue
		}
		store := open.throttles.Watch(account.ID, storage.StoreWithTimeouts(pool.Store(account.ID, ActivityStore)))
		ref, err := store.Put(ctx, "touch", strings.NewReader("obsignet"), int64(len("obsignet")))
		if err == nil {
			err = store.Delete(ctx, ref)
		}
		if err != nil {
			log.Printf("Storage Account %s: the weekly activity write: %v", account.ID, err)
		}
	}
}
