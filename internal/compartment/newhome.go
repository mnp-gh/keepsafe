package compartment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/storage"
)

func newHome(ctx context.Context, sharing storage.Sharing, pieces string, to []string) (index.Home, error) {
	token := make([]byte, 4)
	rand.Read(token)
	home := index.Home{Name: pieces + "-" + hex.EncodeToString(token) + AccountsJournalSuffix}
	for _, id := range to {
		if id != "" {
			home.Accounts = append(home.Accounts, id)
		}
	}
	if !slices.Contains(to, "") {
		return home, nil
	}
	if sharing == nil {
		return index.Home{}, errors.New("compartment: no Telegram to keep a Journal on")
	}
	info, _, err := sharing.Create(ctx, home.Name)
	home.Store = info.ID
	return home, err
}

type newJournal struct {
	info   storage.StoreInfo
	store  storage.Store
	pieces content.AccountStores
	on     []string
	home   index.Home
}

func makeJournal(ctx context.Context, sharing storage.Sharing, local Local, title string) (newJournal, error) {
	if to := local.newJournalOn(); len(to) > 0 {
		home, err := newHome(ctx, sharing, title, to)
		if err != nil {
			return newJournal{}, err
		}
		store, err := homeStore(ctx, sharing, local.Accounts, home)
		return newJournal{storage.StoreInfo{Title: home.Name}, store, local.Accounts.Stores(title), on(home), home}, err
	}
	name := title + AccountsJournalSuffix
	if both := onJournalAccounts(local.Accounts, name); both != nil && both.Reachable(ctx) == nil {
		return newJournal{info: storage.StoreInfo{Title: name}, store: both, pieces: local.Accounts.Stores(title), on: journalAccountIDs(local.Accounts)}, nil
	}
	info, store, err := sharing.Create(ctx, title+JournalSuffix)
	return newJournal{info: info, store: store}, err
}
