// Package session keeps the Session Secret of each browser session while the
// Gateway is Unlocked (ADR-0006). All of them share one pinned memory page,
// so many tabs and Devices need no more locked memory than one.
package session

import (
	"crypto/hpke"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"obsignet/internal/guard"
	"obsignet/internal/transport"
)

const (
	// Capacity is how many sessions fit in the pinned pages.
	Capacity = 128
	// OwnerSlots of them are the Owner's alone; Guests share the rest
	// (#200). When a share is full, opening one more session ends that
	// share's least recently used.
	OwnerSlots = 8
	// PerIdentity is how many sessions one identity holds; opening one more
	// ends its own least recently used.
	PerIdentity = 8
	// OpensPerMinute is how many sessions one identity may open a minute.
	OpensPerMinute = 10
)

// ErrNoSession means the session is unknown, expired, evicted or ended, or
// belongs to another identity. The browser opens a new one.
var ErrNoSession = errors.New("session: no such session; open a new one")

// ErrNoSecure means the session holds no secure transport secret (#310):
// it never ran the exchange, or the secure Compartments closed since.
var ErrNoSecure = errors.New("session: no secure transport secret; run the secure handoff")

// TooMany means the identity opened OpensPerMinute sessions in the last
// minute, and must wait before opening another.
type TooMany struct{ Wait time.Duration }

func (err *TooMany) Error() string {
	return fmt.Sprintf("session: too many sessions opened; wait %s", err.Wait.Round(time.Second))
}

// Store holds the sessions of one Unlocked period.
type Store struct {
	now func() time.Time

	mu       sync.Mutex
	page     *guard.Secret // Capacity slots of slotSize bytes
	secure   *guard.Secret // Capacity slots of transport.SecureSecretSize bytes
	sessions map[string]*session
	opened   map[string][]time.Time // by identity, in the last minute
}

// slotSize fits a two-key Session Secret (#247); a single one fills half.
const slotSize = 2 * transport.SecretSize

type session struct {
	slot     int
	size     int  // the Session Secret's length
	secure   bool // its secure slot holds a secure transport secret
	identity string
	expires  time.Time
	used     time.Time
}

// New pins the page the Session Secrets will live in.
func New() (*Store, error) {
	page, err := guard.NewSecret(make([]byte, Capacity*slotSize))
	if err != nil {
		return nil, err
	}
	secure, err := guard.NewSecret(make([]byte, Capacity*transport.SecureSecretSize))
	if err != nil {
		page.Destroy()
		return nil, err
	}
	return &Store{now: time.Now, page: page, secure: secure, sessions: map[string]*session{}, opened: map[string][]time.Time{}}, nil
}

// Open unwraps a Session Secret the browser handed off to the transport key
// pairs for identity (one, or A then B), and keeps it until expires, the end of the Access session behind
// it. owner says identity is the Owner's. It returns the new session's ID,
// which is not secret, or TooMany.
func (store *Store) Open(transportKeys []hpke.PrivateKey, wrapped []byte, identity string, owner bool, expires time.Time) (string, error) {
	if err := store.count(identity); err != nil {
		return "", err
	}
	secret, err := transport.OpenHandoff(transportKeys, wrapped, identity)
	if err != nil {
		return "", err
	}
	defer clear(secret)

	store.mu.Lock()
	defer store.mu.Unlock()
	if store.page == nil {
		return "", ErrNoSession
	}
	id := rand.Text()
	opened := &session{slot: store.freeSlot(identity, owner), size: len(secret), identity: identity, expires: expires, used: store.now()}
	copy(store.slot(opened.slot), secret)
	store.sessions[id] = opened
	return id, nil
}

// count counts an attempt to open a session, or refuses it with TooMany.
func (store *Store) count(identity string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	now := store.now()
	recent := slices.DeleteFunc(store.opened[identity], func(at time.Time) bool { return !now.Before(at.Add(time.Minute)) })
	if len(recent) >= OpensPerMinute {
		store.opened[identity] = recent
		return &TooMany{Wait: recent[0].Add(time.Minute).Sub(now)}
	}
	store.opened[identity] = append(recent, now)
	return nil
}

// freeSlot returns an unused slot in the Owner's share or the Guests',
// ending expired sessions first. If identity holds PerIdentity sessions it
// ends its least recently used one; otherwise, if the share is full, the
// share's least recently used. Callers hold mu.
func (store *Store) freeSlot(identity string, owner bool) int {
	first, last := OwnerSlots, Capacity
	if owner {
		first, last = 0, OwnerSlots
	}
	taken := make([]bool, Capacity)
	var oldest, oldestOwn string
	held := 0
	for id, each := range store.sessions {
		if store.now().After(each.expires) {
			store.end(id)
			continue
		}
		taken[each.slot] = true
		if each.slot < first || each.slot >= last {
			continue
		}
		if oldest == "" || each.used.Before(store.sessions[oldest].used) {
			oldest = id
		}
		if each.identity == identity {
			held++
			if oldestOwn == "" || each.used.Before(store.sessions[oldestOwn].used) {
				oldestOwn = id
			}
		}
	}
	if held >= PerIdentity {
		oldest = oldestOwn
	} else if slot := slices.Index(taken[first:last], false); slot >= 0 {
		return first + slot
	}
	slot := store.sessions[oldest].slot
	store.end(oldest)
	return slot
}

// Secret returns a copy of the session's Session Secret, if it is still
// open and belongs to identity. Clear the copy when done with it.
func (store *Store) Secret(id, identity string) ([]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	held := store.sessions[id]
	if held == nil || held.identity != identity {
		return nil, ErrNoSession
	}
	if store.now().After(held.expires) {
		store.end(id)
		return nil, ErrNoSession
	}
	held.used = store.now()
	return append([]byte(nil), store.slot(held.slot)[:held.size]...), nil
}

// SetSecure keeps a secure transport secret for a session, until
// CloseSecure or the session ends.
func (store *Store) SetSecure(id, identity string, secret []byte) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	held := store.sessions[id]
	if held == nil || held.identity != identity || len(secret) != transport.SecureSecretSize {
		return ErrNoSession
	}
	copy(store.secureSlot(held.slot), secret)
	held.secure = true
	return nil
}

// SecureSecret returns a copy of the session's secure transport secret, or
// ErrNoSecure. Clear the copy when done with it.
func (store *Store) SecureSecret(id, identity string) ([]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	held := store.sessions[id]
	if held == nil || held.identity != identity || store.now().After(held.expires) {
		return nil, ErrNoSession
	}
	if !held.secure {
		return nil, ErrNoSecure
	}
	held.used = store.now()
	return append([]byte(nil), store.secureSlot(held.slot)...), nil
}

// CloseSecure wipes every secure transport secret, as the secure
// Compartments close.
func (store *Store) CloseSecure() {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.secure != nil {
		clear(store.secure.Bytes())
	}
	for _, held := range store.sessions {
		held.secure = false
	}
}

// End ends a session of identity's, as on logout. Ending an unknown one, or
// another identity's, does nothing (#201).
func (store *Store) End(id, identity string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if held := store.sessions[id]; held != nil && held.identity == identity {
		store.end(id)
	}
}

// end wipes a session's slot. Callers hold mu.
func (store *Store) end(id string) {
	if held := store.sessions[id]; held != nil {
		clear(store.slot(held.slot))
		if held.secure {
			clear(store.secureSlot(held.slot))
		}
		delete(store.sessions, id)
	}
}

func (store *Store) slot(number int) []byte {
	return store.page.Bytes()[number*slotSize : (number+1)*slotSize]
}

func (store *Store) secureSlot(number int) []byte {
	return store.secure.Bytes()[number*transport.SecureSecretSize : (number+1)*transport.SecureSecretSize]
}

// Destroy ends every session and releases the page, as on Lock.
func (store *Store) Destroy() {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.page != nil {
		store.page.Destroy()
		store.page = nil
	}
	if store.secure != nil {
		store.secure.Destroy()
		store.secure = nil
	}
	clear(store.sessions)
}
