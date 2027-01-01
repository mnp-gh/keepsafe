package content

import "obsignet/internal/storage"

// AccountCacheID is the read cache's ID for the Store called name on
// account (#463), for keying its objects there.
func AccountCacheID(account, name string) string { return "account:" + account + "/" + name }

// CachedAccounts reads the Stores called name on the accounts through a
// read cache, as cache wraps a Store with its ID (#463).
func CachedAccounts(accounts AccountStores, name string, cache func(store storage.Store, id string) storage.Store) AccountStores {
	return cachedAccounts{accounts, name, cache}
}

type cachedAccounts struct {
	accounts AccountStores
	name     string
	cache    func(store storage.Store, id string) storage.Store
}

func (cached cachedAccounts) Store(id string) storage.NamedStore {
	store := cached.accounts.Store(id)
	if store == nil {
		return nil
	}
	return cached.wrap(id, store)
}

func (cached cachedAccounts) All() map[string]storage.NamedStore {
	all := map[string]storage.NamedStore{}
	for id, store := range cached.accounts.All() {
		all[id] = cached.wrap(id, store)
	}
	return all
}

func (cached cachedAccounts) wrap(id string, store storage.NamedStore) storage.NamedStore {
	return storage.Named(cached.cache(store, AccountCacheID(id, cached.name)))
}

// CacheKeys are the read cache's keys for chunk's objects, given its
// Content Store's cache ID and the name of its Stores on the accounts.
func CacheKeys(chunk Chunk, store, accountsName string, key func(store, ref string) string) []string {
	if !chunk.Placed() {
		return []string{key(store, chunk.Ref)}
	}
	var keys []string
	for _, place := range chunk.Places {
		if place.Account == "" {
			keys = append(keys, key(store, place.Ref))
		} else {
			keys = append(keys, key(AccountCacheID(place.Account, accountsName), place.Ref))
		}
	}
	return keys
}
