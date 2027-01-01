package storagetest

import "obsignet/internal/storage"

// Fixed are account Stores that don't change, by account ID.
type Fixed map[string]storage.Store

// Store is the account's Store.
func (fixed Fixed) Store(id string) storage.Store { return fixed[id] }

// All are every account's Stores.
func (fixed Fixed) All() map[string]storage.Store { return fixed }
