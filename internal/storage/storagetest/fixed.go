package storagetest

import "obsignet/internal/storage"

// Fixed are account Stores that don't change, by account ID. They are
// handed out as storage.Named, as a Storage Account's are, whatever they
// ref objects by.
type Fixed map[string]storage.Store

// Store is the account's Store, or nil if there is none.
func (fixed Fixed) Store(id string) storage.NamedStore {
	if fixed[id] == nil {
		return nil
	}
	return storage.Named(fixed[id])
}

// All are every account's Stores.
func (fixed Fixed) All() map[string]storage.NamedStore {
	all := map[string]storage.NamedStore{}
	for id := range fixed {
		all[id] = fixed.Store(id)
	}
	return all
}
