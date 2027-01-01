package main

import (
	"context"
	"crypto/hpke"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"obsignet/internal/accounts"
	"obsignet/internal/atomicfile"
	"obsignet/internal/auth"
	"obsignet/internal/cache"
	"obsignet/internal/config"
	"obsignet/internal/gateway"
	"obsignet/internal/keys"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
	"obsignet/internal/vault"
	"obsignet/web"
)

func serve(cfg config.Config) error {
	var newBackend func(keys.MasterKeys) (storage.Backend, error)
	if len(cfg.Storage) > 0 {
		var err error
		if newBackend, err = newStorage(cfg); err != nil {
			return err
		}
	}
	var newMirrorBackend func(keys.MasterKeys) storage.Backend
	if len(cfg.Mirror) > 0 {
		newMirror, err := newMirror(cfg)
		if err != nil {
			return err
		}
		newMirrorBackend = func(key keys.MasterKeys) storage.Backend {
			backend, err := newMirror(key)
			if err != nil {
				return failedBackend{err}
			}
			return storage.WithTimeouts(backend)
		}
	}
	if err := cfg.PrepareDataDir(); err != nil {
		return err
	}
	keyChecks, err := readKeyChecks(cfg)
	if err != nil {
		return err
	}
	readCache, err := cache.Open(cfg.CacheDir(), cfg.CacheBytes())
	if err != nil {
		return err
	}
	var storageAccounts *accounts.Runner
	router, err := newSidecars(cfg, "obsignet", os.Getenv("RCLONE_RC_PASS"))
	if err != nil {
		return err
	}
	if router.Others == nil && len(cfg.Accounts) > 0 {
		return errors.New("config lists accounts, but RCLONE_RC_PASS isn't set: see docs/setup.md")
	}
	if router.Others != nil || len(router.ByType) > 0 {
		storageAccounts = &accounts.Runner{
			Listed:  cfg.Accounts,
			Secrets: accounts.Secrets{DataDir: cfg.DataDir},
			Sidecar: router,
		}
	}
	var google *vault.GoogleClient
	if id, secret := os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET"); id != "" && secret != "" {
		google = &vault.GoogleClient{ID: id, Secret: secret}
	}
	settings := vaultConfig(cfg, keyChecks, newBackend, newMirrorBackend, readCache, storageAccounts, google)
	settings.Telegram, _ = router.ByType["telegram"].(vault.TelegramSignIns)
	settings.BackendRemoved, settings.RemoveBackend = backendRemoval(cfg)
	keeper := vault.New(settings)
	if err := serveControl(cfg, keeper); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	identity, err := newIdentity(cfg.Auth)
	if err != nil {
		return err
	}
	handler := gateway.WithHeaders(auth.RequireLogin(cfg.Auth.Owner, identity, auth.ProtectCSRF(gateway.Handler(keeper, web.App))))
	log.Printf("Gateway Locked, listening on %s", listener.Addr())
	err = gateway.Serve(ctx, listener, handler)
	keeper.Lock()
	return err
}

func vaultConfig(cfg config.Config, keyChecks keys.KeyChecks, newBackend func(keys.MasterKeys) (storage.Backend, error), newMirrorBackend func(keys.MasterKeys) storage.Backend, readCache *cache.Cache, storageAccounts *accounts.Runner, google *vault.GoogleClient) vault.Config {
	return vault.Config{
		KeyChecks:   keyChecks,
		UnlockKeys:  func() ([]hpke.PrivateKey, error) { return readUnlockKeys(cfg) },
		TwoRootKeys: func(roots keys.MasterKeys) ([]byte, error) { return twoRootKeys(cfg, roots) },
		NewBackend: func(key keys.MasterKeys) storage.Backend {
			backend, err := newBackend(key)
			if err != nil {
				return failedBackend{err}
			}
			return storage.WithTimeouts(backend)
		},
		NewStaging: func(key keys.MasterKeys, compartment string) (*staging.Staging, error) {
			dir := cfg.StagingDir()
			if compartment != "" {
				dir = cfg.CompartmentStagingDir(compartment)
			}
			return staging.Open(dir, cfg.StagingCap(), key)
		},
		CompartmentsDir:   cfg.CompartmentsDir(),
		JournalStagingDir: cfg.JournalStagingDir(),
		UnlockPasskeyPath: cfg.UnlockPasskeyPath(),
		NewMirror:         newMirrorBackend,
		Cache:             readCache,
		Accounts:          storageAccounts,
		Google:            google,
		WriteKeyChecks: func(checks keys.KeyChecks) error {
			if err := atomicfile.Write(cfg.KeyCheckAPath(), checks.A); err != nil {
				return err
			}
			return atomicfile.Write(cfg.KeyCheckBPath(), checks.B)
		},
		WriteKeyCheckC: func(check []byte) error { return atomicfile.Write(cfg.KeyCheckCPath(), check) },
	}
}

func serveControl(cfg config.Config, keeper *vault.Vault) error {
	os.Remove(cfg.ControlSocketPath())
	umask := syscall.Umask(0o077)
	control, err := net.Listen("unix", cfg.ControlSocketPath())
	syscall.Umask(umask)
	if err != nil {
		return err
	}
	if err := os.Chmod(cfg.ControlSocketPath(), 0o600); err != nil {
		return err
	}
	go func() {
		log.Printf("control socket: %v", http.Serve(control, gateway.ControlHandler(keeper)))
	}()
	return nil
}
