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

func restore(cfg config.Config) error {
	newMirrorBackend, err := newMirror(cfg)
	if err != nil {
		return err
	}
	return restoreOnto(cfg, mirror.Onto{Bucket: true}, newMirrorBackend, func(ctx context.Context, _ *accounts.Open, mirrored storage.Backend, contentName, journalName string) (storage.Store, storage.Store, error) {
		return bothStores(ctx, mirrored, contentName, journalName)
	})
}

type mirrorStores func(ctx context.Context, open *accounts.Open, mirrored storage.Backend, contentName, journalName string) (storage.Store, storage.Store, error)

func restoreOnto(cfg config.Config, onto mirror.Onto, newMirrorBackend func(keys.MasterKeys) (storage.Backend, error), stores mirrorStores) error {
	var newBackend func(keys.MasterKeys) (storage.Backend, error)
	if removed, _ := backendRemoval(cfg); !removed() {
		var err error
		if newBackend, err = newStorage(cfg); err != nil {
			return err
		}
	}
	router, err := newSidecars(cfg, "obsignet", os.Getenv("RCLONE_RC_PASS"))
	if err != nil {
		return err
	}
	if router.Others == nil && len(cfg.Accounts) > 0 {
		return errors.New("config lists accounts, but RCLONE_RC_PASS isn't set: see docs/setup.md")
	}
	key, err := askRecoveryPhrase(cfg)
	if err != nil {
		return err
	}
	onto.NeedsC = func(key keys.MasterKeys) (keys.MasterKeys, error) { return askPhraseC(cfg, key) }
	var backends []storage.Backend
	var mirrored storage.Backend
	for _, each := range []struct {
		make func(keys.MasterKeys) (storage.Backend, error)
		into *storage.Backend
	}{{newBackend, &onto.Backend}, {newMirrorBackend, &mirrored}} {
		if each.make == nil {
			continue
		}
		made, err := each.make(key)
		if err != nil {
			return err
		}
		*each.into = storage.WithTimeouts(made)
		backends = append(backends, *each.into)
	}
	if mirrored == nil {
		mirrored = onto.Backend
	}
	ctx, cancel := context.WithCancel(context.Background())
	onto.Accounts = (&accounts.Runner{Listed: cfg.Accounts, Secrets: accounts.Secrets{DataDir: cfg.DataDir}, Sidecar: router}).Start(ctx, key)
	onto.Stores = func(ctx context.Context, contentName, journalName string) (storage.Store, storage.Store, error) {
		return stores(ctx, onto.Accounts, mirrored, contentName, journalName)
	}
	stopped := make(chan struct{})
	go func() {
		onto.Accounts.Run(ctx)
		close(stopped)
	}()
	defer func() {
		cancel()
		<-stopped
	}()
	return whileConnected(ctx, backends, func() error {
		onto.Accounts.Refresh(ctx)
		if err := findJournal(ctx, onto, key); err != nil {
			return err
		}
		fmt.Println("Restoring from the Mirror...")
		restored, err := onto.Restore(ctx, key)
		if err != nil {
			return err
		}
		fmt.Printf("Restored, with %d Mirrored Compartments. %d Versions outside Mirrored Folders are damaged; start the Gateway and Unlock.\n", restored.Compartments, restored.Damaged)
		return nil
	})
}

func findJournal(ctx context.Context, onto mirror.Onto, key keys.MasterKeys) error {
	var notes storage.Store
	if onto.Backend != nil {
		var err error
		if notes, err = onto.Backend.Store(ctx, key.JournalStoreName()); err != nil {
			return err
		}
	}
	_, err := onto.Accounts.FindJournalChoice(ctx, notes)
	return err
}

func whileConnected(ctx context.Context, backends []storage.Backend, do func() error) error {
	if len(backends) == 0 {
		return do()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ran := false
	var doErr error
	err := backends[0].Run(ctx, func(string, string) {
		ran = true
		doErr = whileConnected(ctx, backends[1:], do)
		cancel()
	})
	if !ran {
		return err
	}
	return doErr
}

func bothStores(ctx context.Context, backend storage.Backend, contentName, journalName string) (storage.Store, storage.Store, error) {
	if backend == nil {
		return nil, nil, errors.New("config has no Storage Backend section")
	}
	fromContent, err := backend.Store(ctx, contentName)
	if err != nil {
		return nil, nil, err
	}
	fromJournal, err := backend.Store(ctx, journalName)
	return fromContent, fromJournal, err
}

func askPhraseC(cfg config.Config, key keys.MasterKeys) (keys.MasterKeys, error) {
	fmt.Println("A Mirrored Compartment is secure.")
	phrase, err := typeSecrets("Recovery Phrase C1", "Recovery Phrase C2")
	if err != nil {
		return key, err
	}
	defer clear(phrase)
	c, err := keys.ParseRecoveryPhraseC(phrase)
	if err != nil {
		return key, err
	}
	checks, err := readKeyChecks(cfg)
	if err == nil {
		err = keys.VerifyKeyCheckC(c, checks.C)
	}
	return key.WithC(c), err
}
