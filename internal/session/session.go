// Package session keeps the Session Secret of each browser session while the
// Gateway is Unlocked (ADR-0006). All of them share one pinned memory page,
// so many tabs and Devices need no more locked memory than one.
package session

import (
	"crypto/hpke"
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"keepsafe/internal/guard"
	"keepsafe/internal/transport"
)

// Capacity is how many sessions fit in the pinned page. Opening one more
// ends the least recently used.
const Capacity = 128

// ErrNoSession means the session is unknown, expired, evicted or ended, or
// belongs to another identity. The browser opens a new one.
var ErrNoSession = errors.New("session: no such session; open a new one")

// Store holds the sessions of one Unlocked period.
type Store struct {
	now func() time.Time

	mu       sync.Mutex
	page     *guard.Secret // Capacity slots of transport.SecretSize bytes
	sessions map[string]*session
}

type session struct {
	slot     int
	identity string
	expires  time.Time
	used     time.Time
}

// New pins the page the Session Secrets will live in.
func New() (*Store, error) {
	page, err := guard.NewSecret(make([]byte, Capacity*transport.SecretSize))
	if err != nil {
		return nil, err
	}
	return &Store{now: time.Now, page: page, sessions: map[string]*session{}}, nil
}

// Open unwraps a Session Secret the browser wrapped to the transport key for
// identity, and keeps it until expires, the end of the Access session behind
// it. It returns the new session's ID, which is not secret.
func (store *Store) Open(transportKey hpke.PrivateKey, wrapped []byte, identity string, expires time.Time) (string, error) {
	secret, err := transport.Unwrap(transportKey, wrapped, identity)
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
	opened := &session{slot: store.freeSlot(), identity: identity, expires: expires, used: store.now()}
	copy(store.slot(opened.slot), secret)
	store.sessions[id] = opened
	return id, nil
}

// freeSlot returns an unused slot, ending expired sessions first and then
// the least recently used one if every slot is taken. Callers hold mu.
func (store *Store) freeSlot() int {
	taken := make([]bool, Capacity)
	var oldestID string
	for id, held := range store.sessions {
		if store.now().After(held.expires) {
			store.end(id)
			continue
		}
		taken[held.slot] = true
		if oldestID == "" || held.used.Before(store.sessions[oldestID].used) {
			oldestID = id
		}
	}
	for slot, isTaken := range taken {
		if !isTaken {
			return slot
		}
	}
	slot := store.sessions[oldestID].slot
	store.end(oldestID)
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
	return append([]byte(nil), store.slot(held.slot)...), nil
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
		delete(store.sessions, id)
	}
}

func (store *Store) slot(number int) []byte {
	return store.page.Bytes()[number*transport.SecretSize : (number+1)*transport.SecretSize]
}

// Destroy ends every session and releases the page, as on Lock.
func (store *Store) Destroy() {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.page != nil {
		store.page.Destroy()
		store.page = nil
	}
	clear(store.sessions)
}
