package main

import (
	"context"
	"fmt"

	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/mirror"
	"obsignet/internal/storage"
)

func restore(cfg config.Config) error {
	newBackend, err := newStorage(cfg)
	if err != nil {
		return err
	}
	newMirrorBackend, err := newMirror(cfg)
	if err != nil {
		return err
	}
	key, err := askRecoveryPhrase(cfg)
	if err != nil {
		return err
	}
	backend, err := newBackend(key)
	if err != nil {
		return err
	}
	mirrored, err := newMirrorBackend(key)
	if err != nil {
		return err
	}
	backend, mirrored = storage.WithTimeouts(backend), storage.WithTimeouts(mirrored)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ran := false
	var restoreErr error
	err = backend.Run(ctx, func(string, string) {
		err := mirrored.Run(ctx, func(string, string) {
			ran = true
			restoreErr = restoreStores(ctx, key, backend, mirrored)
			cancel()
		})
		if !ran {
			restoreErr = fmt.Errorf("the Mirror: %w", err)
			cancel()
		}
	})
	if !ran && restoreErr == nil {
		return err
	}
	return restoreErr
}

func restoreStores(ctx context.Context, key keys.MasterKeys, backend, mirrored storage.Backend) error {
	var stores [4]storage.Store
	for i, open := range []struct {
		backend storage.Backend
		name    string
	}{{mirrored, key.ContentStoreName()}, {mirrored, key.JournalStoreName()}, {backend, key.ContentStoreName()}, {backend, key.JournalStoreName()}} {
		var err error
		if stores[i], err = open.backend.Store(ctx, open.name); err != nil {
			return err
		}
	}
	fmt.Println("Restoring from the Mirror...")
	damaged, err := mirror.Restore(ctx, key, stores[0], stores[1], mirror.Whole(stores[2]), stores[3])
	if err != nil {
		return err
	}
	fmt.Printf("Restored. %d Versions outside Mirrored Folders are damaged; start the Gateway and Unlock.\n", damaged)
	return nil
}
