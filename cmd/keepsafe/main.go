// Command keepsafe runs the Keepsafe Gateway.
//
//	keepsafe init  <config.json>
//	keepsafe serve [--insecure-direct] <config.json>
//	keepsafe login [--insecure-direct] <config.json>
//	keepsafe lock  <config.json>
//	keepsafe fingerprint <config.json>
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"

	"github.com/mnp-gh/keepsafe/internal/access"
	"github.com/mnp-gh/keepsafe/internal/config"
	"github.com/mnp-gh/keepsafe/internal/gateway"
	"github.com/mnp-gh/keepsafe/internal/guard"
	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/storage"
	"github.com/mnp-gh/keepsafe/internal/telegram"
	"golang.org/x/term"
)

const usage = `usage:
  keepsafe init  <config.json>
  keepsafe serve [--insecure-direct] <config.json>
  keepsafe login [--insecure-direct] <config.json>
  keepsafe lock  <config.json>
  keepsafe fingerprint <config.json>`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	flags := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	insecureDirect := flags.Bool("insecure-direct", false, "development only: allow Telegram traffic without the SOCKS5 proxy")
	flags.Parse(os.Args[2:])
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

	switch os.Args[1] {
	case "init":
		err = initDrive(cfg)
	case "serve":
		err = serve(cfg, *insecureDirect)
	case "login":
		err = login(cfg, *insecureDirect)
	case "lock":
		err = lock(cfg)
	case "fingerprint":
		err = fingerprint(cfg)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// initDrive creates the drive's Master Key, shows its Recovery Phrase once and
// leaves only the sealed key check on disk.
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
	fmt.Printf("Your Recovery Phrase. Write it down; it is shown only once and cannot be recovered:\n\n%s\n\n", key.RecoveryPhrase())
	transport, err := key.TransportKey()
	if err != nil {
		return err
	}
	fmt.Printf("Gateway fingerprint (check it when a browser first connects; `keepsafe fingerprint` shows it again):\n\n%s\n\n", keys.Fingerprint(transport.PublicKey().Bytes()))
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
	drive := gateway.New(keyCheck, func(key keys.MasterKey) storage.Backend {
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
	verifier := access.NewVerifier(cfg.AccessTeamDomain, cfg.AccessAudience,
		access.FetchKeys("https://"+cfg.AccessTeamDomain+"/cdn-cgi/access/certs"))
	handler := access.RequireOwner(cfg.OwnerLogin, verifier.Email, access.ProtectCSRF(drive.Handler()))
	log.Printf("Gateway Locked, listening on %s for cloudflared", listener.Addr())
	return access.Serve(ctx, listener, handler)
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

// fingerprint shows the running Gateway's transport key fingerprint. It works
// only while Unlocked, because the key is derived from the Master Key.
func fingerprint(cfg config.Config) error {
	response, err := controlClient(cfg).Get("http://gateway/transport-key")
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusLocked {
		return errors.New("the Gateway is Locked; Unlock it first")
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("fingerprint failed: %s", response.Status)
	}
	publicKey, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	fmt.Println(keys.Fingerprint(publicKey))
	return nil
}
