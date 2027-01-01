package vault

import (
	"obsignet/internal/cache"
	"obsignet/internal/content"
)

func (vault *Vault) cached(store cacheIDs, version content.Version) float64 {
	var size, held int64
	for _, chunk := range version.Chunks {
		size += chunk.Size
		if vault.cache != nil {
			var chunkHeld int64
			for _, key := range store.keys(chunk) {
				chunkHeld += vault.cache.Cached(key)
			}
			held += min(chunkHeld, chunk.Size)
		}
	}
	if size == 0 {
		return 1
	}
	return float64(held) / float64(size)
}

func (vault *Vault) cacheStore(session opened) string {
	if session.store != "" {
		return session.store
	}
	vault.mu.Lock()
	masterKey := vault.masterKey()
	vault.mu.Unlock()
	defer masterKey.Clear()
	return masterKey.ContentStoreName()
}

type cacheIDs struct{ store, accounts string }

func (ids cacheIDs) keys(chunk content.Chunk) []string {
	return content.CacheKeys(chunk, ids.store, ids.accounts, cache.Key)
}

func (vault *Vault) cacheIDs(session opened) cacheIDs {
	store := vault.cacheStore(session)
	if session.pieces != "" {
		return cacheIDs{store, session.pieces}
	}
	return cacheIDs{store, store}
}
