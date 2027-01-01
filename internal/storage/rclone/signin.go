package rclone

import (
	"context"
	"errors"
	"regexp"

	"obsignet/internal/accounts"
)

const (
	obscured = "obscure"
	asSaved  = "noObscure"
)

var (
	tooMany = regexp.MustCompile(`\b429\b`)
	refused = regexp.MustCompile(`\b401\b`)
)

func (pool *Pool) create(ctx context.Context, account accounts.Account) error {
	name := accountPrefix + account.ID
	if err := pool.sidecar.call(ctx, "config/create", createRequest(name, account.Type, account.Options), nil); err != nil {
		return err
	}
	var held map[string]string
	if err := pool.sidecar.call(ctx, "config/get", map[string]string{"name": name}, &held); err != nil {
		return err
	}
	var passwords []string
	for option, value := range account.Options {
		if held[option] != value {
			passwords = append(passwords, option)
		}
	}
	pool.passwords[account.ID] = passwords
	if len(passwords) == 0 {
		return nil
	}
	first, second := obscured, asSaved
	if account.AsSaved {
		first, second = asSaved, obscured
	}
	if first != obscured {
		if err := pool.recreate(ctx, name, account, first); err != nil {
			return err
		}
	}
	err := pool.signIn(ctx, name, account, first)
	if err == nil || errors.Is(err, accounts.ErrTooManyTries) {
		return err
	}
	if err := pool.recreate(ctx, name, account, second); err != nil {
		return err
	}
	if err = pool.signIn(ctx, name, account, second); err == nil || errors.Is(err, accounts.ErrRefused) {
		return err
	}
	return pool.recreate(ctx, name, account, first)
}

func (pool *Pool) signIn(ctx context.Context, name string, account accounts.Account, reading string) error {
	err := pool.sidecar.call(ctx, "operations/about", map[string]string{"fs": name + ":"}, nil)
	if err == nil && account.SignedIn != nil {
		account.SignedIn(reading == asSaved)
	}
	return err
}

func (pool *Pool) recreate(ctx context.Context, name string, account accounts.Account, obscure string) error {
	request := createRequest(name, account.Type, account.Options)
	request["opt"] = map[string]bool{obscure: true, "nonInteractive": true}
	if err := pool.sidecar.call(ctx, "config/create", request, nil); err != nil {
		return err
	}
	return pool.sidecar.call(ctx, "fscache/clear", map[string]any{}, nil)
}

func createRequest(name, kind string, options map[string]string) map[string]any {
	if options == nil {
		options = map[string]string{}
	}
	return map[string]any{
		"name":       name,
		"type":       kind,
		"parameters": options,
		"opt":        map[string]bool{"obscure": true, "nonInteractive": true},
	}
}
