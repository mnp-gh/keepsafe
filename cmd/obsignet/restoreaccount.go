package main

import (
	"context"
	"fmt"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/mirror"
	"obsignet/internal/storage"
)

const backendAccount = "telegram"

func restoreAccount(cfg config.Config, id string) error {
	from := id
	if id == backendAccount {
		from = ""
	}
	return restoreOnto(cfg, mirror.Onto{From: from}, nil, func(ctx context.Context, open *accounts.Open, backend storage.Backend, contentName, journalName string) (storage.Store, storage.Store, error) {
		if id == backendAccount {
			return bothStores(ctx, backend, contentName, journalName)
		}
		fromContent, fromJournal := open.Stores(contentName).Store(id), open.Stores(journalName).Store(id)
		if fromContent == nil || fromJournal == nil {
			return nil, nil, fmt.Errorf("the account %s isn't listed or didn't start", id)
		}
		return fromContent, fromJournal, nil
	})
}
