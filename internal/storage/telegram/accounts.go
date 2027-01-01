package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"strings"
	"sync"

	"github.com/gotd/td/session"
	"github.com/gotd/td/tg"

	"obsignet/internal/accounts"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

const sessionSecret = "session"

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

// Accounts runs Telegram Storage Accounts (#544): each is its own Telegram
// login, whose session is among its secrets, and each of its Stores a
// private channel titled with the account's ID and the Store's name.
type Accounts struct {
	settings Settings
}

var _ accounts.Sidecar = Accounts{}

// ConfigureAccounts checks the "telegram" section of the accounts config
// and the app credentials, as Configure does.
func ConfigureAccounts(section json.RawMessage) (Accounts, error) {
	settings, err := Configure("", section)
	return Accounts{settings}, err
}

// ValidID implements accounts.Sidecar, with the rule every account ID
// follows.
func (Accounts) ValidID(id string) bool { return validID.MatchString(id) }

// Start implements accounts.Sidecar: it connects each account, leaving out
// those that can't.
func (sidecar Accounts) Start(ctx context.Context, listed []accounts.Account) (accounts.Pool, error) {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	pool := &accountPool{settings: sidecar.settings, ctx: runCtx, cancel: cancel, running: map[string]*running{}, left: map[string]error{}}
	for _, account := range listed {
		each, err := pool.start(ctx, account)
		if err != nil {
			pool.left[account.ID] = err
			continue
		}
		pool.running[account.ID] = each
	}
	if len(pool.running) == 0 {
		cancel()
		return nil, errors.Join(errorsOf(pool.left)...)
	}
	return pool, nil
}

// Check implements accounts.Sidecar: it connects the account on its own
// and disconnects it.
func (sidecar Accounts) Check(ctx context.Context, account accounts.Account) error {
	pool, err := sidecar.Start(ctx, []accounts.Account{account})
	if err != nil {
		return err
	}
	return pool.Stop(ctx)
}

func errorsOf(left map[string]error) []error {
	var all []error
	for id, err := range left {
		all = append(all, fmt.Errorf("%s: %w", id, err))
	}
	return all
}

type accountPool struct {
	settings Settings
	ctx      context.Context
	cancel   context.CancelFunc

	mu      sync.Mutex
	running map[string]*running
	left    map[string]error
}

type running struct {
	id       string
	backend  *Backend
	sessions *session.StorageMemory
	stop     context.CancelFunc
	done     chan struct{}

	mu     sync.Mutex
	failed error
	stores map[string]storage.Store
}

func (pool *accountPool) start(ctx context.Context, account accounts.Account) (*running, error) {
	if !validID.MatchString(account.ID) {
		return nil, fmt.Errorf("telegram: account ID %q: use 3 to 63 lowercase letters, digits and hyphens", account.ID)
	}
	sessions := &session.StorageMemory{}
	if saved := account.Options[sessionSecret]; saved != "" {
		if err := sessions.StoreSession(ctx, []byte(saved)); err != nil {
			return nil, err
		}
	}
	backend, err := pool.settings.backend(sessions)
	if err != nil {
		return nil, err
	}
	runCtx, stop := context.WithCancel(pool.ctx)
	each := &running{id: account.ID, backend: backend, sessions: sessions, stop: stop, done: make(chan struct{}), stores: map[string]storage.Store{}}
	ready := make(chan struct{})
	go func() {
		defer close(each.done)
		err := backend.Run(runCtx, func(string, string) { close(ready) })
		each.mu.Lock()
		each.failed = cmpError(err, errors.New("telegram: disconnected"))
		each.mu.Unlock()
	}()
	select {
	case <-ready:
		return each, nil
	case <-each.done:
		return nil, each.err()
	case <-ctx.Done():
		stop()
		<-each.done
		return nil, ctx.Err()
	}
}

func cmpError(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

func (each *running) err() error {
	each.mu.Lock()
	defer each.mu.Unlock()
	return each.failed
}

func (pool *accountPool) account(id string) (*running, error) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	each, ok := pool.running[id]
	if !ok {
		return nil, fmt.Errorf("telegram: account %s isn't started", id)
	}
	return each, nil
}

func channelTitle(id, name string) string { return id + "/" + name }

// Store is the channel titled with the account's ID and name, found or
// made when first used.
func (pool *accountPool) Store(id, name string) storage.Store {
	each, err := pool.account(id)
	if err != nil {
		return failedStore{err}
	}
	each.mu.Lock()
	defer each.mu.Unlock()
	if each.stores[name] == nil {
		each.stores[name] = storage.ByName(&lazyChannel{backend: each.backend, title: channelTitle(id, name)})
	}
	return each.stores[name]
}

func (pool *accountPool) Room(_ context.Context, id string, _ int64, _ bool) (int64, error) {
	each, err := pool.account(id)
	if err != nil {
		return 0, err
	}
	if err := each.err(); err != nil {
		return 0, err
	}
	return placement.Unlimited, nil
}

func (pool *accountPool) Options(_ context.Context, id string) (map[string]string, error) {
	each, err := pool.account(id)
	if err != nil {
		return nil, err
	}
	data, err := each.sessions.Bytes(nil)
	if err != nil {
		return nil, err
	}
	return map[string]string{sessionSecret: string(data)}, nil
}

func (pool *accountPool) Names(ctx context.Context, id string) ([]string, error) {
	each, err := pool.account(id)
	if err != nil {
		return nil, err
	}
	prefix := channelTitle(id, "")
	var names []string
	err = eachChannel(ctx, each.backend.client.API(), func(candidate *tg.Channel) {
		if name, ok := strings.CutPrefix(candidate.Title, prefix); ok && candidate.Creator && name != "" {
			names = append(names, name)
		}
	})
	return names, err
}

// DeleteAll deletes every channel the account made for its Stores, when
// it is removed (#545).
func (pool *accountPool) DeleteAll(ctx context.Context, id string) error {
	each, err := pool.account(id)
	if err != nil {
		return err
	}
	prefix := channelTitle(id, "")
	var channels []*tg.Channel
	err = eachChannel(ctx, each.backend.client.API(), func(candidate *tg.Channel) {
		if strings.HasPrefix(candidate.Title, prefix) && candidate.Creator {
			channels = append(channels, candidate)
		}
	})
	for _, channel := range channels {
		if err != nil {
			break
		}
		_, err = each.backend.client.API().ChannelsDeleteChannel(ctx, channel.AsInput())
	}
	return err
}

func (pool *accountPool) Note(context.Context, string, string, []byte) error {
	return errors.ErrUnsupported
}

func (pool *accountPool) Add(ctx context.Context, account accounts.Account) error {
	if _, err := pool.account(account.ID); err == nil {
		return fmt.Errorf("telegram: account ID %q is taken", account.ID)
	}
	each, err := pool.start(ctx, account)
	if err != nil {
		return err
	}
	pool.mu.Lock()
	defer pool.mu.Unlock()
	pool.running[account.ID] = each
	delete(pool.left, account.ID)
	return nil
}

// Renew implements accounts.Pool: a Telegram account has no password to
// change.
func (pool *accountPool) Renew(context.Context, accounts.Account) error {
	return errors.ErrUnsupported
}

func (pool *accountPool) Left() map[string]error {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	return maps.Clone(pool.left)
}

// Waits implements accounts.Throttled.
func (pool *accountPool) Waits() map[string]storage.Waits {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	waits := map[string]storage.Waits{}
	for id, each := range pool.running {
		if got := each.backend.Waits(); got.Count > 0 {
			waits[id] = got
		}
	}
	return waits
}

func (pool *accountPool) Stop(ctx context.Context) error {
	pool.cancel()
	pool.mu.Lock()
	defer pool.mu.Unlock()
	for _, each := range pool.running {
		select {
		case <-each.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

type lazyChannel struct {
	backend *Backend
	title   string

	mu      sync.Mutex
	channel storage.Store
}

func (lazy *lazyChannel) store(ctx context.Context) (storage.Store, error) {
	lazy.mu.Lock()
	defer lazy.mu.Unlock()
	if lazy.channel == nil {
		found, err := lazy.backend.Store(ctx, lazy.title)
		if err != nil {
			return nil, err
		}
		lazy.channel = found
	}
	return lazy.channel, nil
}

func (lazy *lazyChannel) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	store, err := lazy.store(ctx)
	if err != nil {
		return "", err
	}
	return store.Put(ctx, name, data, size)
}

func (lazy *lazyChannel) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	store, err := lazy.store(ctx)
	if err != nil {
		return nil, err
	}
	return store.Get(ctx, ref, offset, length)
}

func (lazy *lazyChannel) Delete(ctx context.Context, refs ...string) error {
	store, err := lazy.store(ctx)
	if err != nil {
		return err
	}
	return store.Delete(ctx, refs...)
}

func (lazy *lazyChannel) List(ctx context.Context) ([]storage.Object, error) {
	store, err := lazy.store(ctx)
	if err != nil {
		return nil, err
	}
	return store.List(ctx)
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
