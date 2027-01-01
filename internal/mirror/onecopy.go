package mirror

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
)

// OneCopy puts each Chunk whole on the highest account in rooms with room
// for it, recorded as One copy (#546); repair codes it as its folder wants
// after the next Unlock. stores are the accounts' Content Stores, by ID.
func OneCopy(rooms []placement.Account, stores func(id string) storage.Store) Target {
	return &oneCopy{rooms: slices.Clone(rooms), stores: stores}
}

type oneCopy struct {
	rooms  []placement.Account
	stores func(id string) storage.Store
}

func (to *oneCopy) Have(ctx context.Context) (map[string]content.Chunk, error) {
	have := map[string]content.Chunk{}
	for _, account := range to.rooms {
		store := to.stores(account.ID)
		if store == nil {
			continue
		}
		listed, err := store.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, object := range listed {
			if _, ok := have[object.Name]; !ok {
				have[object.Name] = copyOn(content.Chunk{ID: object.Name}, content.Place{Account: account.ID, Ref: object.Ref})
			}
		}
	}
	return have, nil
}

func (to *oneCopy) Put(ctx context.Context, chunk content.Chunk, sealed []byte) (content.Chunk, error) {
	plan, err := placement.OneCopyOn([]int64{chunk.Size}, to.rooms, nil, false, nil)
	if err != nil {
		return chunk, err
	}
	id := plan.Accounts[0]
	store := to.stores(id)
	if store == nil {
		return chunk, fmt.Errorf("mirror: the account %s isn't started", id)
	}
	ref, err := store.Put(ctx, chunk.ID, bytes.NewReader(sealed), chunk.Size)
	if err != nil {
		return chunk, err
	}
	for i := range to.rooms {
		if to.rooms[i].ID == id {
			to.rooms[i].Room -= chunk.Size
		}
	}
	hash := sha256.Sum256(sealed)
	return copyOn(chunk, content.Place{Account: id, Ref: ref, SHA256: hex.EncodeToString(hash[:])}), nil
}

func copyOn(chunk content.Chunk, place content.Place) content.Chunk {
	chunk.Ref, chunk.Scheme, chunk.Places = "", &content.Scheme{Copies: 1}, []content.Place{place}
	return chunk
}

// KeptOn is target, taking the Chunks whole on account's store, as the
// archive account keeps Archive folders' files (#547), as already there:
// they stay where they are.
func KeptOn(target Target, account string, store storage.Store) Target {
	return keptOn{target, account, store}
}

type keptOn struct {
	Target
	account string
	store   storage.Store
}

func (to keptOn) Have(ctx context.Context) (map[string]content.Chunk, error) {
	have, err := to.Target.Have(ctx)
	if err != nil {
		return nil, err
	}
	listed, err := to.store.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, object := range listed {
		have[object.Name] = copyOn(content.Chunk{ID: object.Name}, content.Place{Account: to.account, Ref: object.Ref})
	}
	return have, nil
}
