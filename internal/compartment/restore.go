package compartment

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

// NewState makes an empty Index for a Compartment and the State that
// replays its Journal into it, Guests included (#546).
func NewState() (*index.Index, journal.State) {
	built := index.New()
	return built, &state{index: built}
}

// MirroredSecure says whether the Compartment whose Mirror's Journal Store
// is store is secure, so restoring it needs Master Key C (#546).
func MirroredSecure(ctx context.Context, store storage.Store, key keys.MasterKeys) (bool, error) {
	h, _, ok, err := readHeader(ctx, store, key)
	if err == nil && !ok {
		err = errors.New("compartment: the Mirror holds no header")
	}
	return h.Secure, err
}

// Remade are a restored Compartment's new Stores (#546): its Content Store
// on Telegram, its Journal Store, and, when that is on the Journal
// Accounts, its Stores on every account.
type Remade struct {
	Content, Journal storage.Store
	Pieces           content.AccountStores
}

// Remake makes new Stores for Compartment id as Create does, on the
// Journal Accounts when both have started, and puts its header there with
// the name the Mirror's Journal Store from holds, sealed as it was.
func Remake(ctx context.Context, sharing storage.Sharing, key keys.MasterKeys, accounts Accounts, id string, from storage.Store) (Remade, error) {
	old, _, ok, err := readHeader(ctx, from, key)
	if err != nil || !ok {
		return Remade{}, errors.Join(errors.New("compartment: the Mirror holds no header"), err)
	}
	sealedName, err := newestName(ctx, from)
	if err != nil {
		return Remade{}, err
	}
	token := make([]byte, 8)
	rand.Read(token)
	title := hex.EncodeToString(token)
	contentInfo, contentStore, err := sharing.Create(ctx, title)
	if err != nil {
		return Remade{}, err
	}
	h := header{ID: id, Content: contentInfo.ID, Secure: old.Secure}
	remade := Remade{Content: contentStore}
	if both := onJournalAccounts(accounts, title+AccountsJournalSuffix); both != nil && both.Reachable(ctx) == nil {
		h.Pieces, remade.Journal, remade.Pieces = title, both, accounts.Stores(title)
	} else if _, remade.Journal, err = sharing.Create(ctx, title+JournalSuffix); err != nil {
		return Remade{}, err
	}
	plaintext, err := json.Marshal(h)
	if err != nil {
		return Remade{}, err
	}
	if sealedName != nil {
		if _, err := remade.Journal.Put(ctx, nameName, bytes.NewReader(sealedName), int64(len(sealedName))); err != nil {
			return Remade{}, err
		}
	}
	return remade, put(ctx, remade.Journal, key.CompartmentHeaderKeys(), headerName, headerContext, plaintext)
}

func newestName(ctx context.Context, store storage.Store) ([]byte, error) {
	objects, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	var newest *storage.Object
	for i, object := range objects {
		if object.Name == nameName && (newest == nil || object.Created.After(newest.Created)) {
			newest = &objects[i]
		}
	}
	if newest == nil {
		return nil, nil
	}
	return store.Get(ctx, newest.Ref, 0, newest.Size)
}
