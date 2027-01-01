package rclone

import (
	"context"
	"errors"
	"regexp"
	"sync"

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

type readings struct {
	mu      sync.Mutex
	asSaved map[string]bool
}

func (known *readings) first(account string) (string, string) {
	if known == nil {
		return obscured, asSaved
	}
	known.mu.Lock()
	defer known.mu.Unlock()
	if known.asSaved[account] {
		return asSaved, obscured
	}
	return obscured, asSaved
}

func (known *readings) worked(account, reading string) {
	if known == nil {
		return
	}
	known.mu.Lock()
	defer known.mu.Unlock()
	known.asSaved[account] = reading == asSaved
}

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
	first, second := pool.sidecar.readings.first(account.ID)
	if first != obscured {
		if err := pool.recreate(ctx, name, account, first); err != nil {
			return err
		}
	}
	err := pool.signIn(ctx, name, account.ID, first)
	if err == nil || errors.Is(err, accounts.ErrTooManyTries) {
		return err
	}
	if err := pool.recreate(ctx, name, account, second); err != nil {
		return err
	}
	if err = pool.signIn(ctx, name, account.ID, second); err == nil || errors.Is(err, accounts.ErrRefused) {
		return err
	}
	return pool.recreate(ctx, name, account, first)
}

func (pool *Pool) signIn(ctx context.Context, name, account, reading string) error {
	err := pool.sidecar.call(ctx, "operations/about", map[string]string{"fs": name + ":"}, nil)
	if err == nil {
		pool.sidecar.readings.worked(account, reading)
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
