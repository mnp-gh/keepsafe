// Package config loads the Gateway's settings from one JSON file.
//
// Secrets come from environment variables, never from this file; each is
// read by the part of the Gateway that uses it.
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
	// Storage says which Storage Backend holds the drive.
	Storage Providers `json:"storage"`
	// Mirror optionally names the backend holding the Mirror (ADR-0011),
	// the same way, for example "mirror": {"r2": {...}}.
	Mirror Providers `json:"mirror"`
	// Listen is where the Gateway serves plain HTTP for the reverse proxy in
	// front of it. It defaults to 127.0.0.1:8080.
	Listen string `json:"listen"`
	// StagingCapGB is the most Staging holds on disk, in GB, before saves
	// are refused until the Gateway catches up. It defaults to 50.
	StagingCapGB int64 `json:"staging_cap_gb"`
	// CacheGB is the most the read cache keeps on disk, in GB. It defaults
	// to 20.
	CacheGB int64 `json:"cache_gb"`
}

// Providers is a section holding exactly one provider's own section, named
// after the provider, which only that provider's adapter reads. For example:
//
//	"storage": {"telegram": {"proxy": "127.0.0.1:1080"}}
type Providers map[string]json.RawMessage

// Only is the provider's name and its section, as written. Load has checked
// there is exactly one.
func (providers Providers) Only() (name string, section json.RawMessage) {
	for name, section := range providers {
		return name, section
	}
	return "", nil
}

// Auth is the "auth" section: the Owner's email and the identity provider
// that vouches for each request. For example:
//
//	"auth": {"owner": "me@example.com", "cloudflare": {"team_domain": "...", "audience": "..."}}
type Auth struct {
	Owner string
	Providers
}

func (a *Auth) UnmarshalJSON(raw []byte) error {
	if err := json.Unmarshal(raw, &a.Providers); err != nil {
		return err
	}
	if owner, ok := a.Providers["owner"]; ok {
		delete(a.Providers, "owner")
		return json.Unmarshal(owner, &a.Owner)
	}
	return nil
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
	if cfg.StagingCapGB == 0 {
		cfg.StagingCapGB = 50
	}
	if cfg.CacheGB == 0 {
		cfg.CacheGB = 20
	}
	return cfg, cfg.validate()
}

func (cfg Config) validate() error {
	switch {
	case cfg.DataDir == "":
		return errors.New("config: data_dir is required")
	case cfg.Auth.Owner == "":
		return errors.New("config: auth.owner is required")
	case len(cfg.Auth.Providers) != 1:
		return fmt.Errorf("config: auth needs exactly one identity provider section, found %d", len(cfg.Auth.Providers))
	case len(cfg.Storage) != 1:
		return fmt.Errorf("config: storage needs exactly one Storage Backend section, found %d", len(cfg.Storage))
	case len(cfg.Mirror) > 1:
		return fmt.Errorf("config: mirror holds at most one backend section, found %d", len(cfg.Mirror))
	case cfg.StagingCapGB < 0:
		return errors.New("config: staging_cap_gb must be positive")
	case cfg.CacheGB < 0:
		return errors.New("config: cache_gb must be positive")
	}
	return nil
}

// KeyCheckPath is where a drive not yet on two roots keeps its key check.
func (cfg Config) KeyCheckPath() string { return filepath.Join(cfg.DataDir, "key-check") }

// KeyCheckAPath and KeyCheckBPath are where `keepsafe init` leaves the key
// checks for Master Keys A and B (#246).
func (cfg Config) KeyCheckAPath() string { return filepath.Join(cfg.DataDir, "key-check-a") }
func (cfg Config) KeyCheckBPath() string { return filepath.Join(cfg.DataDir, "key-check-b") }

// KeyCheckCPath is where the key check for Master Key C is left when the
// drive gets its first secure Compartment (#299).
func (cfg Config) KeyCheckCPath() string { return filepath.Join(cfg.DataDir, "key-check-c") }

// UnlockKeyPath is where `keepsafe init` leaves the Unlock Key, unsealed
// (ADR-0008).
func (cfg Config) UnlockKeyPath() string { return filepath.Join(cfg.DataDir, "unlock-key") }

// UnlockKeyBPath is a two-root drive's Unlock Key B, unsealed like A, and
// TransportAPath and TransportBPath its transport key pairs' seeds, each
// sealed with one cipher under its own Master Key (#247).
func (cfg Config) UnlockKeyBPath() string { return filepath.Join(cfg.DataDir, "unlock-key-b") }
func (cfg Config) TransportAPath() string { return filepath.Join(cfg.DataDir, "transport-a") }
func (cfg Config) TransportBPath() string { return filepath.Join(cfg.DataDir, "transport-b") }

// UnlockPasskeyPath is where the Recovery Phrase sealed under a passkey's
// PRF secret is kept (ADR-0013).
func (cfg Config) UnlockPasskeyPath() string { return filepath.Join(cfg.DataDir, "unlock-passkey") }

// StagingDir holds Staged Versions until they are Stored.
func (cfg Config) StagingDir() string { return filepath.Join(cfg.DataDir, "staging") }

// CompartmentsDir holds a directory per Compartment, outside StagingDir,
// whose Staging deletes whatever it doesn't know.
func (cfg Config) CompartmentsDir() string { return filepath.Join(cfg.DataDir, "compartments") }

// CompartmentStagingDir is where a Compartment's Staging lives.
func (cfg Config) CompartmentStagingDir(id string) string {
	return filepath.Join(cfg.CompartmentsDir(), id, "staging")
}

// StagingCap is StagingCapGB in bytes.
func (cfg Config) StagingCap() int64 { return cfg.StagingCapGB << 30 }

// CacheDir holds the read cache.
func (cfg Config) CacheDir() string { return filepath.Join(cfg.DataDir, "cache") }

// CacheBytes is CacheGB in bytes.
func (cfg Config) CacheBytes() int64 { return cfg.CacheGB << 30 }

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
