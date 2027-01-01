package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"golang.org/x/term"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

func login(cfg config.Config, configure func(config.Config) (func(keys.MasterKeys) (storage.Backend, error), error)) error {
	newBackend, err := configure(cfg)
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
	interactive, ok := backend.(storage.Interactive)
	if !ok {
		return errors.New("this backend needs no login")
	}
	return interactive.Login(context.Background(), os.Stdin, os.Stdout, func() (string, error) {
		secret, err := readSecret()
		defer clear(secret)
		return string(secret), err
	})
}

func loginAccount(cfg config.Config, id string) error {
	account, ok := cfg.Account(id)
	if !ok {
		return fmt.Errorf("config: no account %q under accounts", id)
	}
	if len(account.Secrets) == 0 {
		return fmt.Errorf("config: account %s lists no secrets", id)
	}
	key, err := askRecoveryPhrase(cfg)
	if err != nil {
		return err
	}
	secrets := accounts.Secrets{DataDir: cfg.DataDir}
	err = secrets.Login(id, account.Secrets, key.BackendKeys(accounts.BackendName(id)), os.Stdout, func() (string, error) {
		secret, err := readSecret()
		defer clear(secret)
		return string(secret), err
	})
	if err == nil {
		fmt.Printf("Sealed the secrets for %s.\n", id)
	}
	return err
}

func readSecret() ([]byte, error) {
	return term.ReadPassword(int(os.Stdin.Fd()))
}
