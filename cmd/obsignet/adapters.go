package main

import (
	"context"
	"errors"
	"fmt"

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
	case "telegram":
		settings, err := telegram.Configure(cfg.DataDir, section)
		if err != nil {
			return nil, err
		}
		return func(key keys.MasterKeys) (storage.Backend, error) { return settings.New(key.BackendKeys(name)) }, nil
	}
	return nil, fmt.Errorf("config: unknown Storage Backend %q", name)
}

func newSidecar(cfg config.Config, user, password string) (rclone.Sidecar, error) {
	name, section := cfg.Sidecar.Only()
	switch name {
	case "", "rclone":
		return rclone.Configure(section, user, password)
	}
	return rclone.Sidecar{}, fmt.Errorf("config: unknown sidecar %q", name)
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

func (backend failedBackend) Run(context.Context, func(string)) error { return backend.err }
func (backend failedBackend) Store(context.Context, string) (storage.Store, error) {
	return nil, backend.err
}
