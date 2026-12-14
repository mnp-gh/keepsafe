// Command keepsafe runs the Keepsafe Gateway.
//
//	keepsafe init  <config.json>
//	keepsafe serve [--insecure-direct] <config.json>
//	keepsafe login [--insecure-direct] <config.json>
//	keepsafe unlock <config.json>
//	keepsafe lock  <config.json>
//	keepsafe fingerprint <config.json>
//	keepsafe unlock-key rotate <config.json>
package main

import (
	"bytes"
	"context"
	"crypto/hpke"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"

	"golang.org/x/term"

	"keepsafe/internal/auth"
	"keepsafe/internal/auth/cloudflare"
	"keepsafe/internal/config"
	"keepsafe/internal/gateway"
	"keepsafe/internal/guard"
	"keepsafe/internal/keys"
	"keepsafe/internal/storage"
	"keepsafe/internal/telegram"
)

const usage = `usage:
  keepsafe init  <config.json>
  keepsafe serve [--insecure-direct] <config.json>
  keepsafe login [--insecure-direct] <config.json>
  keepsafe unlock <config.json>
  keepsafe lock  <config.json>
  keepsafe fingerprint <config.json>
  keepsafe unlock-key rotate <config.json>`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	command, args := os.Args[1], os.Args[2:]
	if command == "unlock-key" && len(args) > 0 && args[0] == "rotate" {
		command, args = "unlock-key rotate", args[1:]
	}
	flags := flag.NewFlagSet(command, flag.ExitOnError)
	insecureDirect := flags.Bool("insecure-direct", false, "development only: allow Telegram traffic without the SOCKS5 proxy")
	flags.Parse(args)
	if flags.NArg() != 1 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := guard.DisableDumps(); err != nil {
		log.Fatal(err)
	}
	cfg, err := config.Load(flags.Arg(0))
	if err != nil {
		log.Fatal(err)
	}

	switch command {
	case "init":
		err = initDrive(cfg)
	case "serve":
		err = serve(cfg, *insecureDirect)
	case "login":
		err = login(cfg, *insecureDirect)
	case "unlock":
		err = unlock(cfg)
	case "lock":
		err = lock(cfg)
	case "fingerprint":
		err = fingerprint(cfg)
	case "unlock-key rotate":
		err = rotateUnlockKey(cfg)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// initDrive creates the drive's Master Key, shows its Recovery Phrase once and
// leaves only the sealed key check and the Unlock Key on disk.
func initDrive(cfg config.Config) error {
	if err := cfg.PrepareDataDir(); err != nil {
		return err
	}
	key := keys.NewMasterKey()
	keyCheck, err := keys.SealKeyCheck(key)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(cfg.KeyCheckPath(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return errors.New("this drive is already initialised")
	}
	if err != nil {
		return err
	}
	if _, err := file.Write(keyCheck); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	unlockFingerprint, err := writeUnlockKey(cfg)
	if err != nil {
		return err
	}
	fmt.Printf("Your Recovery Phrase. Write it down; it is shown only once and cannot be recovered:\n\n%s\n\n", key.RecoveryPhrase())
	transport, err := key.TransportKey()
	if err != nil {
		return err
	}
	fmt.Printf("Gateway fingerprints (check both when a browser first connects; `keepsafe fingerprint` shows them again):\n\n")
	fmt.Printf("Unlock Key:    %s\nTransport key: %s\n\n", unlockFingerprint, keys.Fingerprint(transport.PublicKey().Bytes()))
	return nil
}

// writeUnlockKey makes a new Unlock Key and puts it in place of any old one
// in a single rename, so a running Gateway never reads half a key. It
// returns the new key's fingerprint.
func writeUnlockKey(cfg config.Config) (string, error) {
	key, err := keys.NewUnlockKey()
	if err != nil {
		return "", err
	}
	stored, err := key.Bytes()
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(cfg.DataDir, "unlock-key-*") // created 0600
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name()) // fails harmlessly once renamed
	if _, err := file.Write(stored); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(file.Name(), cfg.UnlockKeyPath()); err != nil {
		return "", err
	}
	return keys.Fingerprint(key.PublicKey().Bytes()), nil
}

// readUnlockKey reads the Unlock Key `keepsafe init` left in the data directory.
func readUnlockKey(cfg config.Config) (hpke.PrivateKey, error) {
	stored, err := os.ReadFile(cfg.UnlockKeyPath())
	if err != nil {
		return nil, err
	}
	return keys.ParseUnlockKey(stored)
}

// rotateUnlockKey replaces the Unlock Key, for example after a suspected
// disk leak. The running Gateway uses the new one at once, and every browser
// must re-pin it (ADR-0008).
func rotateUnlockKey(cfg config.Config) error {
	if _, err := os.Stat(cfg.KeyCheckPath()); err != nil {
		return fmt.Errorf("run `keepsafe init` first: %w", err)
	}
	fingerprint, err := writeUnlockKey(cfg)
	if err != nil {
		return err
	}
	fmt.Printf("New Unlock Key fingerprint:\n\n%s\n\nEvery browser must re-pin it; until then they refuse to Unlock.\n", fingerprint)
	return nil
}

func serve(cfg config.Config, insecureDirect bool) error {
	if err := cfg.CheckProxy(insecureDirect); err != nil {
		return err
	}
	if err := cfg.PrepareDataDir(); err != nil {
		return err
	}
	keyCheck, err := os.ReadFile(cfg.KeyCheckPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	unlockKey := func() (hpke.PrivateKey, error) { return readUnlockKey(cfg) }
	drive := gateway.New(keyCheck, unlockKey, func(key keys.MasterKey) storage.Backend {
		backend, err := telegram.New(cfg.DataDir, cfg.Proxy, key.SessionKey())
		if err != nil {
			return failedBackend{err}
		}
		return backend
	})

	os.Remove(cfg.ControlSocketPath())
	control, err := net.Listen("unix", cfg.ControlSocketPath())
	if err != nil {
		return err
	}
	if err := os.Chmod(cfg.ControlSocketPath(), 0o600); err != nil {
		return err
	}
	go http.Serve(control, drive.ControlHandler())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	identity, err := newIdentity(cfg.Auth)
	if err != nil {
		return err
	}
	handler := auth.RequireOwner(cfg.Auth.Owner, identity, auth.ProtectCSRF(drive.Handler()))
	log.Printf("Gateway Locked, listening on %s", listener.Addr())
	return gateway.Serve(ctx, listener, handler)
}

// newIdentity sets up the identity provider config.json names. It is the
// only place that knows which providers exist.
func newIdentity(cfg config.Auth) (auth.Identity, error) {
	name, section := cfg.Provider()
	switch name {
	case "cloudflare":
		verifier, err := cloudflare.New(section)
		if err != nil {
			return nil, err
		}
		return verifier.Login, nil
	}
	return nil, fmt.Errorf("config: unknown identity provider %q", name)
}

// failedBackend reports why a Storage Backend could not be set up.
type failedBackend struct{ err error }

func (backend failedBackend) Run(context.Context, func(storage.Identity)) error { return backend.err }
func (backend failedBackend) Channel(context.Context, string) (storage.Channel, error) {
	return nil, backend.err
}

// login does the one-time Storage Account login. It asks for the Recovery
// Phrase itself, so the session can be sealed without the Gateway running.
func login(cfg config.Config, insecureDirect bool) error {
	if err := cfg.CheckProxy(insecureDirect); err != nil {
		return err
	}
	keyCheck, err := os.ReadFile(cfg.KeyCheckPath())
	if err != nil {
		return fmt.Errorf("run `keepsafe init` first: %w", err)
	}
	readSecret := func() (string, error) {
		secret, err := term.ReadPassword(int(os.Stdin.Fd()))
		return string(secret), err
	}
	fmt.Print("Recovery Phrase: ")
	phrase, err := readSecret()
	fmt.Println()
	if err != nil {
		return err
	}
	key, err := keys.ParseRecoveryPhrase(phrase)
	if err == nil {
		err = keys.VerifyKeyCheck(key, keyCheck)
	}
	if err != nil {
		return err
	}
	backend, err := telegram.New(cfg.DataDir, cfg.Proxy, key.SessionKey())
	if err != nil {
		return err
	}
	return backend.Login(context.Background(), os.Stdin, os.Stdout, readSecret)
}

// controlClient talks to the running Gateway over its local control socket.
func controlClient(cfg config.Config) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", cfg.ControlSocketPath())
		},
	}}
}

// unlock Unlocks the running Gateway over its control socket, with the
// Recovery Phrase typed at this terminal, so it never passes through
// Cloudflare.
func unlock(cfg config.Config) error {
	fmt.Print("Recovery Phrase: ")
	phrase, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return err
	}
	response, err := controlClient(cfg).Post("http://gateway/unlock", "text/plain", bytes.NewReader(phrase))
	clear(phrase)
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		reason, _ := io.ReadAll(response.Body)
		return fmt.Errorf("unlock failed: %s: %s", response.Status, strings.TrimSpace(string(reason)))
	}
	fmt.Println("Unlocked")
	return nil
}

// lock asks the running Gateway to Lock.
func lock(cfg config.Config) error {
	response, err := controlClient(cfg).Post("http://gateway/lock", "", nil)
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("lock failed: %s", response.Status)
	}
	fmt.Println("Locked")
	return nil
}

// fingerprint shows the Unlock Key's fingerprint, read from disk, and the
// transport key's, which only an Unlocked Gateway has, because it is derived
// from the Master Key.
func fingerprint(cfg config.Config) error {
	unlockKey, err := readUnlockKey(cfg)
	if err != nil {
		return fmt.Errorf("run `keepsafe init` first: %w", err)
	}
	fmt.Printf("Unlock Key:    %s\n", keys.Fingerprint(unlockKey.PublicKey().Bytes()))
	transport, err := runningTransportKey(cfg)
	if err != nil {
		fmt.Printf("Transport key: unavailable: %v\n", err)
		return nil
	}
	fmt.Printf("Transport key: %s\n", keys.Fingerprint(transport))
	return nil
}

// runningTransportKey asks the running Gateway for its transport public key.
func runningTransportKey(cfg config.Config) ([]byte, error) {
	response, err := controlClient(cfg).Get("http://gateway/transport-key")
	if err != nil {
		return nil, fmt.Errorf("is the Gateway running? %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusLocked {
		return nil, errors.New("the Gateway is Locked; Unlock it first")
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fingerprint failed: %s", response.Status)
	}
	return io.ReadAll(response.Body)
}
