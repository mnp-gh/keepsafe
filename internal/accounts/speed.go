package accounts

import (
	"context"
	"errors"

	"obsignet/internal/storage"
)

func (open *Open) watched(pool Pool, account, name string) storage.Store {
	return open.throttles.Watch(account, storage.StoreWithTimeouts(pool.Store(account, name), open.speeds.Of(account)))
}

// Speeds are the accounts transferring now, by ID, and how fast (#615).
func (open *Open) Speeds() map[string]storage.Rate { return open.speeds.Rates() }

// TestSpeed sends a test file to account, reads it back and deletes it
// (#615).
func (open *Open) TestSpeed(ctx context.Context, account string) (storage.Rate, error) {
	pool, _ := open.running()
	switch state := open.state(account); {
	case pool == nil || state.State != "ok" || state.Removed:
		return storage.Rate{}, errors.New("the account isn't connected")
	case state.Room < storage.SpeedTestSize:
		return storage.Rate{}, errors.New("no room for the 16 MB test file")
	}
	return storage.TestSpeed(ctx, open.watched(pool, account, ActivityStore))
}
