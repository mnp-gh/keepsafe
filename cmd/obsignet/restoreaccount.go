package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/mirror"
	"obsignet/internal/storage"
)

const backendAccount = "telegram"

func restoreAccount(cfg config.Config, id string) error {
	newBackend, err := newStorage(cfg)
	if err != nil {
		return err
	}
	router, err := newSidecars(cfg, "obsignet", os.Getenv("RCLONE_RC_PASS"))
	if err != nil {
		return err
	}
	if router.Others == nil && len(router.ByType) == 0 {
		return errors.New("config lists no Storage Accounts to restore onto, or RCLONE_RC_PASS isn't set: see docs/setup.md")
	}
	key, err := askRecoveryPhrase(cfg)
	if err != nil {
		return err
	}
	backend, err := newBackend(key)
	if err != nil {
		return err
	}
	backend = storage.WithTimeouts(backend)
	runner := &accounts.Runner{Listed: cfg.Accounts, Secrets: accounts.Secrets{DataDir: cfg.DataDir}, Sidecar: router}

	ctx, cancel := context.WithCancel(context.Background())
	open := runner.Start(ctx, key)
	stopped := make(chan struct{})
	go func() {
		open.Run(ctx)
		close(stopped)
	}()
	defer func() {
		cancel()
		<-stopped
	}()
	ran := false
	var restoreErr error
	err = backend.Run(ctx, func(string, string) {
		ran = true
		restoreErr = restoreFromAccount(ctx, key, backend, open, id)
		cancel()
	})
	if !ran {
		return err
	}
	return restoreErr
}

func restoreFromAccount(ctx context.Context, key keys.MasterKeys, backend storage.Backend, open *accounts.Open, id string) error {
	open.Refresh(ctx)
	fromContent, fromJournal, err := mirrorStoresOn(ctx, backend, open, key, id)
	if err != nil {
		return err
	}
	fmt.Printf("Restoring from the Mirror on %s...\n", id)
	damaged, compartments, err := mirror.RestoreOnAccounts(ctx, key, fromContent, fromJournal, backend, open, id)
	if err != nil {
		return err
	}
	fmt.Printf("Restored. %d Versions outside Mirrored Folders are damaged; %d Mirrored Compartments are left for now. Start the Gateway and Unlock.\n", damaged, compartments)
	return nil
}

func mirrorStoresOn(ctx context.Context, backend storage.Backend, open *accounts.Open, key keys.MasterKeys, id string) (storage.Store, storage.Store, error) {
	if id == backendAccount {
		fromContent, err := backend.Store(ctx, key.MirrorContentStoreName())
		if err != nil {
			return nil, nil, err
		}
		fromJournal, err := backend.Store(ctx, key.MirrorJournalStoreName())
		return fromContent, fromJournal, err
	}
	fromContent, fromJournal := open.Stores(key.MirrorContentStoreName()).Store(id), open.Stores(key.MirrorJournalStoreName()).Store(id)
	if fromContent == nil || fromJournal == nil {
		return nil, nil, fmt.Errorf("the account %s isn't listed or didn't start", id)
	}
	return fromContent, fromJournal, nil
}
