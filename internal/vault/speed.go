package vault

import (
	"context"
	"maps"

	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

// SpeedTest is an account's last speed test this Unlocked period (#615).
type SpeedTest struct {
	Running bool
	Rate    storage.Rate
	// Err, if set, is why it failed.
	Err string
}

func (u *unlocked) speeds() map[string]storage.Rate {
	rates := map[string]storage.Rate{}
	if u.accounts != nil {
		rates = u.accounts.Speeds()
	}
	if measured, ok := u.backend.(storage.Measured); ok {
		if rate := measured.Speed().Rate(); rate != (storage.Rate{}) {
			rates[placement.Overflow] = rate
		}
	}
	return rates
}

// TestSpeed starts a speed test of a Storage Account, "" for the Storage
// Backend, for the Owner, from the drive (#615). It answers at once; Status
// has the result. One already running goes on.
func (vault *Vault) TestSpeed(request Request, account string) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		vault.mu.Lock()
		defer vault.mu.Unlock()
		u := vault.current()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case u.accounts == nil || account != placement.Overflow && !u.accounts.Listed(account) || account == placement.Overflow && (u.backend == nil || u.withoutBackend):
			return nil, ErrNotFound
		case u.speedTests[account].Running:
			return nil, nil
		}
		if u.speedTests == nil {
			u.speedTests = map[string]SpeedTest{}
		}
		u.speedTests[account] = SpeedTest{Running: true}
		key := vault.masterKey()
		defer key.Clear()
		go u.testSpeed(u.period, vault, account, key.ContentStoreName())
		return nil, nil
	})
}

func (u *unlocked) testSpeed(ctx context.Context, vault *Vault, account, contentStore string) {
	var rate storage.Rate
	var err error
	if account != placement.Overflow {
		rate, err = u.accounts.TestSpeed(ctx, account)
	} else if store, openErr := u.backend.Store(ctx, contentStore); openErr != nil {
		err = openErr
	} else {
		rate, err = storage.TestSpeed(ctx, store)
	}
	test := SpeedTest{Rate: rate}
	if err != nil {
		test = SpeedTest{Err: err.Error()}
	}
	vault.mu.Lock()
	defer vault.mu.Unlock()
	u.speedTests[account] = test
}

func (u *unlocked) speedTested() map[string]SpeedTest { return maps.Clone(u.speedTests) }
