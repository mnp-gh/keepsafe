package accounts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"

	"obsignet/internal/storage"
)

// Router is a Sidecar that starts each account on the Sidecar for its
// Type, and every other account on Others (#544). Either may be missing.
type Router struct {
	ByType map[string]Sidecar
	Others Sidecar
}

// Throttled is a Pool that waits out its accounts' slow-downs itself, and
// says which it has waited out, by account ID (#474).
type Throttled interface {
	Waits() map[string]storage.Waits
}

// ValidID implements Sidecar: an ID every Sidecar accepts, as any of them
// may start the account later.
func (router Router) ValidID(id string) bool {
	for _, sidecar := range router.sidecars() {
		if !sidecar.ValidID(id) {
			return false
		}
	}
	return len(router.sidecars()) > 0
}

func (router Router) sidecars() []Sidecar {
	sidecars := slices.Collect(maps.Values(router.ByType))
	if router.Others != nil {
		sidecars = append(sidecars, router.Others)
	}
	return sidecars
}

func (router Router) sidecar(kind string) Sidecar {
	if sidecar, ok := router.ByType[kind]; ok {
		return sidecar
	}
	return router.Others
}

func (router Router) kind(kind string) string {
	if _, ok := router.ByType[kind]; ok {
		return kind
	}
	return ""
}

// Start implements Sidecar. A Sidecar that fails leaves its accounts out,
// with why; Start fails only when every one does.
func (router Router) Start(ctx context.Context, accounts []Account) (Pool, error) {
	pool := &routedPool{router: router, pools: map[string]Pool{}, owners: map[string]Pool{}, left: map[string]error{}}
	groups := map[string][]Account{}
	for _, account := range accounts {
		if router.sidecar(account.Type) == nil {
			pool.left[account.ID] = fmt.Errorf("accounts: nothing runs accounts of type %q", account.Type)
			continue
		}
		groups[router.kind(account.Type)] = append(groups[router.kind(account.Type)], account)
	}
	for kind, group := range groups {
		started, err := router.sidecar(group[0].Type).Start(ctx, group)
		for _, account := range group {
			switch {
			case err != nil:
				pool.left[account.ID] = leftFor(err, account.ID)
			case started.Left()[account.ID] != nil:
				pool.left[account.ID] = started.Left()[account.ID]
			default:
				pool.owners[account.ID] = started
			}
		}
		if err == nil {
			pool.pools[kind] = started
		}
	}
	if len(pool.pools) == 0 && len(pool.left) > 0 {
		return nil, LeftOut(pool.left)
	}
	return pool, nil
}

// Check implements Sidecar on the Sidecar for the account's Type.
func (router Router) Check(ctx context.Context, account Account) error {
	sidecar := router.sidecar(account.Type)
	if sidecar == nil {
		return fmt.Errorf("accounts: nothing runs accounts of type %q", account.Type)
	}
	return sidecar.Check(ctx, account)
}

type routedPool struct {
	router Router

	mu     sync.Mutex
	pools  map[string]Pool
	owners map[string]Pool
	left   map[string]error
}

func (pool *routedPool) owner(account string) (Pool, error) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	owner, ok := pool.owners[account]
	if !ok {
		return nil, fmt.Errorf("accounts: account %s isn't started", account)
	}
	return owner, nil
}

func (pool *routedPool) Store(account, name string) storage.Store {
	owner, err := pool.owner(account)
	if err != nil {
		return failedStore{err}
	}
	return owner.Store(account, name)
}

func (pool *routedPool) Room(ctx context.Context, account string, size int64, journal bool) (int64, error) {
	owner, err := pool.owner(account)
	if err != nil {
		return 0, err
	}
	return owner.Room(ctx, account, size, journal)
}

func (pool *routedPool) Options(ctx context.Context, account string) (map[string]string, error) {
	owner, err := pool.owner(account)
	if err != nil {
		return nil, err
	}
	return owner.Options(ctx, account)
}

func (pool *routedPool) Names(ctx context.Context, account string) ([]string, error) {
	owner, err := pool.owner(account)
	if err != nil {
		return nil, err
	}
	return owner.Names(ctx, account)
}

func (pool *routedPool) Note(ctx context.Context, account, name string, text []byte) error {
	owner, err := pool.owner(account)
	if err != nil {
		return err
	}
	return owner.Note(ctx, account, name, text)
}

func (pool *routedPool) DeleteAll(ctx context.Context, account string) error {
	owner, err := pool.owner(account)
	if err != nil {
		return err
	}
	return owner.DeleteAll(ctx, account)
}

func (pool *routedPool) Renew(ctx context.Context, account Account) error {
	owner, err := pool.owner(account.ID)
	if err != nil {
		return err
	}
	return owner.Renew(ctx, account)
}

func (pool *routedPool) Add(ctx context.Context, account Account) error {
	sidecar := pool.router.sidecar(account.Type)
	if sidecar == nil {
		return fmt.Errorf("accounts: nothing runs accounts of type %q", account.Type)
	}
	kind := pool.router.kind(account.Type)
	pool.mu.Lock()
	defer pool.mu.Unlock()
	owner, ok := pool.pools[kind]
	if ok {
		if err := owner.Add(ctx, account); err != nil {
			return err
		}
	} else {
		started, err := sidecar.Start(ctx, []Account{account})
		if err != nil {
			return err
		}
		if err := started.Left()[account.ID]; err != nil {
			return err
		}
		owner, pool.pools[kind] = started, started
	}
	pool.owners[account.ID] = owner
	delete(pool.left, account.ID)
	return nil
}

func (pool *routedPool) Left() map[string]error {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	return maps.Clone(pool.left)
}

func (pool *routedPool) Waits() map[string]storage.Waits {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	waits := map[string]storage.Waits{}
	for _, each := range pool.pools {
		if throttled, ok := each.(Throttled); ok {
			maps.Copy(waits, throttled.Waits())
		}
	}
	return waits
}

func (pool *routedPool) Stop(ctx context.Context) error {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	var failed []error
	for _, each := range pool.pools {
		failed = append(failed, each.Stop(ctx))
	}
	return errors.Join(failed...)
}

// Waits are the slow-downs each account answered with this Unlocked
// period, or waited out itself, by account ID (#474).
func (open *Open) Waits() map[string]storage.Waits {
	waits := open.throttles.All()
	pool, _ := open.running()
	if throttled, ok := pool.(Throttled); ok {
		for id, each := range throttled.Waits() {
			each.Timeouts += waits[id].Timeouts
			waits[id] = each
		}
	}
	return waits
}

type failedStore struct{ err error }

func (store failedStore) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", store.err
}

func (store failedStore) Get(context.Context, string, int64, int64) ([]byte, error) {
	return nil, store.err
}

func (store failedStore) Delete(context.Context, ...string) error { return store.err }

func (store failedStore) List(context.Context) ([]storage.Object, error) { return nil, store.err }
