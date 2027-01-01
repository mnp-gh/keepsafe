// Package config loads the Gateway's settings from one JSON file.
//
// Secrets come from environment variables, never from this file; each is
// read by the part of the Gateway that uses it.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
)

// Config is the Gateway's settings file.
type Config struct {
	// DataDir is the Gateway's only volume. It holds everything the Gateway
	// keeps on disk and must be private to the Gateway's user.
	DataDir string `json:"data_dir"`
	// Auth says who the Owner is and which identity provider vouches for
	// each request.
	Auth Auth `json:"auth"`
	// Storage optionally says which Storage Backend holds the drive: a
	// drive without one keeps everything on the Storage Accounts (#545).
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
	// Accounts are the Storage Accounts, reached through the sidecar
	// (ADR-0017).
	Accounts []Account `json:"accounts"`
	// Sidecar optionally holds a section for each sidecar, which only its
	// adapter reads, for example "sidecar": {"rclone": {"rc": "..."},
	// "telegram": {"proxy": "127.0.0.1:1080"}} (#544).
	Sidecar Providers `json:"sidecar"`
}

// Account is one Storage Account. For example:
//
//	{"id": "gdrive-main", "type": "drive", "options": {"scope": "drive.file"},
//	 "secrets": ["token"], "journal": true}
type Account struct {
	// ID names the account for good: it is the account's bucket in the
	// sidecar and is recorded with every piece put there, so it is never
	// changed or reused. 3 to 63 lowercase letters, digits and hyphens.
	ID string `json:"id"`
	// Type is the Storage Account's backend type in the sidecar, such as
	// drive or b2.
	Type string `json:"type"`
	// Options are the backend's options that aren't secret.
	Options map[string]string `json:"options"`
	// Secrets name the backend's secret options, which `obsignet login
	// account <id>` asks for and seals on disk.
	Secrets []string `json:"secrets"`
	// Journal marks one of the two accounts that hold the Journal, as well
	// as file pieces.
	Journal bool `json:"journal"`
	// Draining takes no new pieces, and has the repair pass move what it
	// holds to other accounts while it still answers, so it can be removed
	// with nothing less protected (#363).
	Draining bool `json:"draining,omitempty"`
	// SizeGB is a bucket's free-tier size, for a service that doesn't
	// report free room; the Gateway counts what it has stored there.
	SizeGB int64 `json:"size_gb"`
}

var accountID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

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
	if err := cfg.moveOldSidecar(raw); err != nil {
		return Config{}, err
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

func (cfg *Config) moveOldSidecar(raw []byte) error {
	const oldSection = "rclone"
	var old map[string]json.RawMessage
	if err := json.Unmarshal(raw, &old); err != nil {
		return err
	}
	section, ok := old[oldSection]
	if !ok {
		return nil
	}
	if _, given := cfg.Sidecar[oldSection]; given {
		log.Printf("config: the sidecar section has %q, so the old top-level one is ignored", oldSection)
		return nil
	}
	if cfg.Sidecar == nil {
		cfg.Sidecar = Providers{}
	}
	cfg.Sidecar[oldSection] = section
	return nil
}

func (cfg Config) validate() error {
	switch {
	case cfg.DataDir == "":
		return errors.New("config: data_dir is required")
	case cfg.Auth.Owner == "":
		return errors.New("config: auth.owner is required")
	case len(cfg.Auth.Providers) != 1:
		return fmt.Errorf("config: auth needs exactly one identity provider section, found %d", len(cfg.Auth.Providers))
	case len(cfg.Storage) > 1:
		return fmt.Errorf("config: storage holds at most one Storage Backend section, found %d", len(cfg.Storage))
	case len(cfg.Mirror) > 1:
		return fmt.Errorf("config: mirror holds at most one backend section, found %d", len(cfg.Mirror))
	case cfg.StagingCapGB < 0:
		return errors.New("config: staging_cap_gb must be positive")
	case cfg.CacheGB < 0:
		return errors.New("config: cache_gb must be positive")
	}
	return validateAccounts(cfg.Accounts)
}

func validateAccounts(accounts []Account) error {
	seen, journals := map[string]bool{}, 0
	for _, account := range accounts {
		switch {
		case !accountID.MatchString(account.ID):
			return fmt.Errorf("config: account ID %q: use 3 to 63 lowercase letters, digits and hyphens", account.ID)
		case seen[account.ID]:
			return fmt.Errorf("config: account ID %q is listed twice", account.ID)
		case account.Type == "":
			return fmt.Errorf("config: account %s needs a type", account.ID)
		case account.SizeGB < 0:
			return fmt.Errorf("config: account %s: size_gb must be positive", account.ID)
		}
		for _, name := range account.Secrets {
			if _, ok := account.Options[name]; ok {
				return fmt.Errorf("config: account %s: %s is a secret, so it belongs in `obsignet login account %s`, not options", account.ID, name, account.ID)
			}
		}
		seen[account.ID] = true
		if account.Journal {
			journals++
		}
	}
	if len(accounts) > 0 && journals != 2 {
		return fmt.Errorf("config: mark exactly two accounts \"journal\", found %d", journals)
	}
	return nil
}

// Account is the listed account with this ID.
func (cfg Config) Account(id string) (Account, bool) {
	for _, account := range cfg.Accounts {
		if account.ID == id {
			return account, true
		}
	}
	return Account{}, false
}

// KeyCheckPath is where a drive not yet on two roots keeps its key check.
func (cfg Config) KeyCheckPath() string { return filepath.Join(cfg.DataDir, "key-check") }

// KeyCheckAPath and KeyCheckBPath are where `obsignet init` leaves the key
// checks for Master Keys A and B (#246).
func (cfg Config) KeyCheckAPath() string { return filepath.Join(cfg.DataDir, "key-check-a") }
func (cfg Config) KeyCheckBPath() string { return filepath.Join(cfg.DataDir, "key-check-b") }

// KeyCheckCPath is where the key check for Master Key C is left when the
// drive gets its first secure Compartment (#299).
func (cfg Config) KeyCheckCPath() string { return filepath.Join(cfg.DataDir, "key-check-c") }

// UnlockKeyPath is where `obsignet init` leaves the Unlock Key, unsealed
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

// JournalStagingDir holds the drive's Journal Records until they are in its
// Journal Store (ADR-0018).
func (cfg Config) JournalStagingDir() string { return filepath.Join(cfg.DataDir, "journal") }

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

// ControlSocketPath is the local socket `obsignet lock` talks to.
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
