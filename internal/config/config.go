// Package config loads the Gateway's settings from one JSON file.
//
// Secrets (the Tailscale auth key, Telegram api_id and api_hash) come from
// environment variables, never from this file; each is read by the part of
// the Gateway that uses it.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Config is the Gateway's settings file.
type Config struct {
	// DataDir is the Gateway's only volume. It holds everything the Gateway
	// keeps on disk and must be private to the Gateway's user.
	DataDir string `json:"data_dir"`
	// OwnerLogin is the one tailnet login allowed to call the Gateway.
	OwnerLogin string `json:"owner_login"`
	// Hostname is the Gateway's name on the tailnet.
	Hostname string `json:"hostname"`
	// Proxy is the SOCKS5 address all Telegram traffic must go through.
	Proxy string `json:"proxy"`
}

// Load reads and validates the config file at path.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, cfg.validate()
}

func (cfg Config) validate() error {
	switch {
	case cfg.DataDir == "":
		return errors.New("config: data_dir is required")
	case cfg.OwnerLogin == "":
		return errors.New("config: owner_login is required")
	case cfg.Hostname == "":
		return errors.New("config: hostname is required")
	}
	return nil
}

// CheckProxy fails closed: without insecureDirect, a missing Proxy is an error
// rather than letting Telegram traffic go out directly.
func (cfg Config) CheckProxy(insecureDirect bool) error {
	if cfg.Proxy == "" && !insecureDirect {
		return errors.New("config: proxy is required (pass --insecure-direct for local development only)")
	}
	return nil
}

// KeyCheckPath is where `keepsafe init` leaves the sealed key check.
func (cfg Config) KeyCheckPath() string { return filepath.Join(cfg.DataDir, "key-check") }

// ControlSocketPath is the local socket `keepsafe lock` talks to.
func (cfg Config) ControlSocketPath() string { return filepath.Join(cfg.DataDir, "control.sock") }

// PrepareDataDir creates DataDir if it is missing and refuses to use one that
// other users can access.
func (cfg Config) PrepareDataDir() error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	info, err := os.Stat(cfg.DataDir)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("config: data_dir %s must not be accessible to other users (chmod 700)", cfg.DataDir)
	}
	return nil
}
