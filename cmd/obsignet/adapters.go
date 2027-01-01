package main

import (
	"context"
	"errors"
	"fmt"

	"obsignet/internal/accounts"
	"obsignet/internal/auth"
	"obsignet/internal/auth/cloudflare"
	"obsignet/internal/auth/local"
	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/r2"
	"obsignet/internal/storage/rclone"
	"obsignet/internal/storage/telegram"
)

func newIdentity(cfg config.Auth) (auth.Identity, error) {
	name, section := cfg.Only()
	switch name {
	case "cloudflare":
		verifier, err := cloudflare.New(section)
		if err != nil {
			return nil, err
		}
		return verifier.Login, nil
	case "local":
		return local.New(cfg.Owner), nil
	}
	return nil, fmt.Errorf("config: unknown identity provider %q", name)
}

func newStorage(cfg config.Config) (func(keys.MasterKeys) (storage.Backend, error), error) {
	name, section := cfg.Storage.Only()
	switch name {
	case "":
		return nil, errors.New("config: no storage section")
	case "telegram":
		settings, err := telegram.Configure(cfg.DataDir, section)
		if err != nil {
			return nil, err
		}
		return func(key keys.MasterKeys) (storage.Backend, error) { return settings.New(key.BackendKeys(name)) }, nil
	}
	return nil, fmt.Errorf("config: unknown Storage Backend %q", name)
}

func backendRemoval(cfg config.Config) (removed func() bool, remove func() error) {
	if len(cfg.Storage) == 0 {
		return func() bool { return true }, nil
	}
	return func() bool { return telegram.Removed(cfg.DataDir) }, func() error { return telegram.Remove(cfg.DataDir) }
}

func newSidecars(cfg config.Config, user, password string) (accounts.Router, error) {
	router := accounts.Router{ByType: map[string]accounts.Sidecar{}}
	for name, section := range cfg.Sidecar {
		switch name {
		case "rclone":
		case "telegram":
			sidecar, err := telegram.ConfigureAccounts(section)
			if err != nil {
				return router, err
			}
			router.ByType[name] = sidecar
		default:
			return router, fmt.Errorf("config: unknown sidecar %q", name)
		}
	}
	if password == "" {
		return router, nil
	}
	sidecar, err := rclone.Configure(cfg.Sidecar["rclone"], user, password)
	if err != nil {
		return router, err
	}
	router.Others = sidecar
	return router, nil
}

func newMirror(cfg config.Config) (func(keys.MasterKeys) (storage.Backend, error), error) {
	name, section := cfg.Mirror.Only()
	switch name {
	case "":
		return nil, errors.New("config: no mirror section")
	case "r2":
		settings, err := r2.Configure(cfg.DataDir, section)
		if err != nil {
			return nil, err
		}
		return func(key keys.MasterKeys) (storage.Backend, error) { return settings.New(key.BackendKeys(name)) }, nil
	}
	return nil, fmt.Errorf("config: unknown Mirror backend %q", name)
}

type failedBackend struct{ err error }

func (backend failedBackend) Run(context.Context, func(string, string)) error { return backend.err }
func (backend failedBackend) Store(context.Context, string) (storage.Store, error) {
	return nil, backend.err
}
