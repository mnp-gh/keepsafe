// Package config loads the Gateway's settings from one JSON file.
//
// Secrets (the Telegram api_id and api_hash) come from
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
	// Auth says who the Owner is and which identity provider vouches for
	// each request.
	Auth Auth `json:"auth"`
	// Listen is where the Gateway serves plain HTTP for the reverse proxy in
	// front of it. It defaults to 127.0.0.1:8080.
	Listen string `json:"listen"`
	// Proxy is the SOCKS5 address all Telegram traffic must go through.
	Proxy string `json:"proxy"`
}

// Auth is the "auth" section: the Owner's email and exactly one identity
// provider's section, named after the provider, which only that provider's
// adapter reads. For example:
//
//	"auth": {"owner": "me@example.com", "cloudflare": {"team_domain": "...", "audience": "..."}}
type Auth struct {
	Owner     string
	providers map[string]json.RawMessage
}

func (a *Auth) UnmarshalJSON(raw []byte) error {
	if err := json.Unmarshal(raw, &a.providers); err != nil {
		return err
	}
	if owner, ok := a.providers["owner"]; ok {
		delete(a.providers, "owner")
		return json.Unmarshal(owner, &a.Owner)
	}
	return nil
}

// Provider is the identity provider's name and its section, as written.
// Load has checked there is exactly one.
func (a Auth) Provider() (name string, section json.RawMessage) {
	for name, section := range a.providers {
		return name, section
	}
	return "", nil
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
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8080"
	}
	return cfg, cfg.validate()
}

func (cfg Config) validate() error {
	switch {
	case cfg.DataDir == "":
		return errors.New("config: data_dir is required")
	case cfg.Auth.Owner == "":
		return errors.New("config: auth.owner is required")
	case len(cfg.Auth.providers) != 1:
		return fmt.Errorf("config: auth needs exactly one identity provider section, found %d", len(cfg.Auth.providers))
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

// UnlockKeyPath is where `keepsafe init` leaves the Unlock Key, unsealed
// (ADR-0008).
func (cfg Config) UnlockKeyPath() string { return filepath.Join(cfg.DataDir, "unlock-key") }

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
