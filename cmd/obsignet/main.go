// Command obsignet runs the Obsignet Gateway.
//
//	obsignet init  <config.json>
//	obsignet serve <config.json>
//	obsignet login <config.json>
//	obsignet login mirror <config.json>
//	obsignet restore <config.json>
//	obsignet unlock <config.json>
//	obsignet lock  <config.json>
//	obsignet fingerprint <config.json>
//	obsignet unlock-key rotate <config.json>
//	obsignet health <config.json>
package main

import (
	"bytes"
	"context"
	"crypto/hpke"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/term"

	"obsignet/internal/accounts"
	"obsignet/internal/atomicfile"
	"obsignet/internal/auth"
	"obsignet/internal/auth/cloudflare"
	"obsignet/internal/auth/local"
	"obsignet/internal/cache"
	"obsignet/internal/config"
	"obsignet/internal/gateway"
	"obsignet/internal/guard"
	"obsignet/internal/keys"
	"obsignet/internal/mirror"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
	"obsignet/internal/storage/r2"
	"obsignet/internal/storage/rclone"
	"obsignet/internal/storage/telegram"
	"obsignet/internal/transport"
	"obsignet/internal/vault"
	"obsignet/web"
)

const usage = `usage:
  obsignet init  <config.json>
  obsignet serve <config.json>
  obsignet login <config.json>
  obsignet login mirror <config.json>
  obsignet login account <id> <config.json>
  obsignet restore <config.json>
  obsignet unlock <config.json>
  obsignet lock  <config.json>
  obsignet migrate <config.json>
  obsignet key-c <config.json>
  obsignet open-secure <config.json>
  obsignet close-secure <config.json>
  obsignet fingerprint <config.json>
  obsignet unlock-key rotate <config.json>
  obsignet health <config.json>`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	command, args := os.Args[1], os.Args[2:]
	if command == "unlock-key" && len(args) > 0 && args[0] == "rotate" {
		command, args = "unlock-key rotate", args[1:]
	}
	if command == "login" && len(args) > 0 && args[0] == "mirror" {
		command, args = "login mirror", args[1:]
	}
	var accountID string
	if command == "login" && len(args) > 1 && args[0] == "account" {
		command, accountID, args = "login account", args[1], args[2:]
	}
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := guard.DisableDumps(); err != nil {
		log.Fatal(err)
	}
	cfg, err := config.Load(args[0])
	if err != nil {
		log.Fatal(err)
	}

	switch command {
	case "init":
		err = initDrive(cfg)
	case "serve":
		err = serve(cfg)
	case "login":
		err = login(cfg, newStorage)
	case "login mirror":
		err = login(cfg, newMirror)
	case "login account":
		err = loginAccount(cfg, accountID)
	case "restore":
		err = restore(cfg)
	case "unlock":
		err = unlock(cfg)
	case "lock":
		err = lock(cfg)
	case "migrate":
		err = migrate(cfg)
	case "key-c":
		err = keyC(cfg)
	case "open-secure":
		err = openSecure(cfg)
	case "close-secure":
		err = post(cfg, "/secure/close", nil, "Secure Compartments closed")
	case "fingerprint":
		err = fingerprint(cfg)
	case "unlock-key rotate":
		err = rotateUnlockKey(cfg)
	case "health":
		err = health(cfg.Listen)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// initDrive creates the drive's Master Keys A and B, shows their Recovery
// Phrases once and leaves only the key checks, the Unlock Keys and the
// sealed transport key pairs on disk.
func initDrive(cfg config.Config) error {
	if err := cfg.PrepareDataDir(); err != nil {
		return err
	}
	if checks, err := readKeyChecks(cfg); err != nil || !checks.Empty() {
		return errors.Join(errors.New("this drive is already initialised"), err)
	}
	roots := keys.NewMasterKeys()
	checks := keys.SealKeyChecks(roots)
	if err := writeNew(cfg.KeyCheckAPath(), checks.A); err != nil {
		return err
	}
	if err := writeNew(cfg.KeyCheckBPath(), checks.B); err != nil {
		return err
	}
	if err := writeUnlockKey(cfg.UnlockKeyPath()); err != nil {
		return err
	}
	if err := writeUnlockKey(cfg.UnlockKeyBPath()); err != nil {
		return err
	}
	seeds, err := twoRootKeys(cfg, roots)
	if err != nil {
		return err
	}
	defer clear(seeds)
	unlockKeys, err := readUnlockKeys(cfg)
	if err != nil {
		return err
	}
	fmt.Printf("Your two Recovery Phrases. Write both down, labelled A and B; they are shown only once and cannot be recovered. Unlocking takes both.\n\n")
	fmt.Printf("Recovery Phrase A:\n%s\n\nRecovery Phrase B:\n%s\n\n", roots.A.RecoveryPhrase(), roots.B.RecoveryPhrase())
	var transportPairs []hpke.PrivateKey
	for _, seed := range [][]byte{seeds[:32], seeds[32:]} {
		pair, err := keys.TransportKeyFrom(seed)
		if err != nil {
			return err
		}
		transportPairs = append(transportPairs, pair)
	}
	fmt.Printf("Gateway fingerprints (check both when a browser first connects; `obsignet fingerprint` shows them again):\n\n")
	fmt.Printf("Unlock Keys:    %s\nTransport keys: %s\n\n", keys.Fingerprint(transport.PublicKeys(unlockKeys)), keys.Fingerprint(transport.PublicKeys(transportPairs)))
	return nil
}

// writeNew writes data to a file that must not exist yet.
func writeNew(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// readKeyChecks reads whichever key checks the drive has; none before
// `obsignet init`.
func readKeyChecks(cfg config.Config) (keys.KeyChecks, error) {
	var checks keys.KeyChecks
	for _, each := range []struct {
		path  string
		check *[]byte
	}{{cfg.KeyCheckPath(), &checks.V1}, {cfg.KeyCheckAPath(), &checks.A}, {cfg.KeyCheckBPath(), &checks.B}, {cfg.KeyCheckCPath(), &checks.C}} {
		read, err := os.ReadFile(each.path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return keys.KeyChecks{}, err
		}
		*each.check = read
	}
	return checks, nil
}

// writeUnlockKey makes a new Unlock Key and puts it in place of any old one
// in a single rename, so a running Gateway never reads half a key. It
// returns the new key's fingerprint.
func writeUnlockKey(path string) error {
	key, err := keys.NewUnlockKey()
	if err != nil {
		return err
	}
	stored, err := key.Bytes()
	if err != nil {
		return err
	}
	return atomicfile.Write(path, stored)
}

// readUnlockKeys reads the Unlock Keys left in the data directory: A, and
// B once a two-root drive has one (#247).
func readUnlockKeys(cfg config.Config) ([]hpke.PrivateKey, error) {
	var unlockKeys []hpke.PrivateKey
	for _, path := range []string{cfg.UnlockKeyPath(), cfg.UnlockKeyBPath()} {
		stored, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) && len(unlockKeys) == 1 {
			break
		}
		if err != nil {
			return nil, err
		}
		key, err := keys.ParseUnlockKey(stored)
		if err != nil {
			return nil, err
		}
		unlockKeys = append(unlockKeys, key)
	}
	return unlockKeys, nil
}

// twoRootKeys makes a two-root drive's transport key pairs and Unlock Key B
// if they are missing, as at `obsignet init` or the first Unlock after phrase
// B was added, and returns the pairs' seeds, A's then B's (#247).
func twoRootKeys(cfg config.Config, roots keys.MasterKeys) ([]byte, error) {
	if _, err := os.Stat(cfg.UnlockKeyBPath()); errors.Is(err, os.ErrNotExist) {
		if err := writeUnlockKey(cfg.UnlockKeyBPath()); err != nil {
			return nil, err
		}
	}
	sealedA, errA := os.ReadFile(cfg.TransportAPath())
	sealedB, errB := os.ReadFile(cfg.TransportBPath())
	if errors.Is(errA, os.ErrNotExist) || errors.Is(errB, os.ErrNotExist) {
		a, b := keys.NewTransportSeeds()
		sealedA, sealedB = keys.SealTransportSeeds(roots, a, b)
		clear(a)
		clear(b)
		if err := atomicfile.Write(cfg.TransportAPath(), sealedA); err != nil {
			return nil, err
		}
		if err := atomicfile.Write(cfg.TransportBPath(), sealedB); err != nil {
			return nil, err
		}
	} else if err := errors.Join(errA, errB); err != nil {
		return nil, err
	}
	return keys.OpenTransportSeeds(roots, sealedA, sealedB)
}

// rotateUnlockKey replaces the Unlock Keys, both together on a two-root
// drive, for example after a suspected disk leak. The running Gateway uses
// the new ones at once, and every browser must re-pin them (ADR-0008).
func rotateUnlockKey(cfg config.Config) error {
	if checks, err := readKeyChecks(cfg); err != nil || checks.Empty() {
		return errors.Join(errors.New("run `obsignet init` first"), err)
	}
	previous, err := readUnlockKeys(cfg)
	if err != nil {
		return err
	}
	for _, path := range []string{cfg.UnlockKeyPath(), cfg.UnlockKeyBPath()}[:len(previous)] {
		if err := writeUnlockKey(path); err != nil {
			return err
		}
	}
	unlockKeys, err := readUnlockKeys(cfg)
	if err != nil {
		return err
	}
	fmt.Printf("New Unlock Key fingerprint:\n\n%s\n\nEvery browser must re-pin it; until then they refuse to Unlock.\n", keys.Fingerprint(transport.PublicKeys(unlockKeys)))
	return nil
}

func serve(cfg config.Config) error {
	newBackend, err := newStorage(cfg)
	if err != nil {
		return err
	}
	var newMirrorBackend func(keys.MasterKeys) storage.Backend // nil for no Mirror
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
	// The sidecar runs whenever its password is set, so accounts can be
	// added in the browser even before any is listed (#431).
	var storageAccounts *accounts.Runner // nil without the sidecar
	if password := os.Getenv("RCLONE_RC_PASS"); password != "" {
		storageAccounts = &accounts.Runner{
			Listed:  cfg.Accounts,
			Secrets: accounts.Secrets{DataDir: cfg.DataDir},
			Sidecar: rclone.Sidecar{RC: cfg.Rclone.RC, S3: cfg.Rclone.S3, User: "obsignet", Password: password},
		}
	} else if len(cfg.Accounts) > 0 {
		return errors.New("config lists accounts, but RCLONE_RC_PASS isn't set: see docs/setup.md")
	}
	var google *vault.GoogleClient // nil without an OAuth client
	if id, secret := os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET"); id != "" && secret != "" {
		google = &vault.GoogleClient{ID: id, Secret: secret}
	}
	keeper := vault.New(vault.Config{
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
		UnlockPasskeyPath: cfg.UnlockPasskeyPath(),
		NewMirror:         newMirrorBackend,
		Cache:             readCache,
		Accounts:          storageAccounts,
		Google:            google,
		WriteKeyChecks: func(checks keys.KeyChecks) error {
			if err := atomicfile.Write(cfg.KeyCheckAPath(), checks.A); err != nil {
				return err
			}
			return atomicfile.Write(cfg.KeyCheckBPath(), checks.B) // the drive is two-root from here
		},
		WriteKeyCheckC: func(check []byte) error { return atomicfile.Write(cfg.KeyCheckCPath(), check) },
	})

	os.Remove(cfg.ControlSocketPath())
	// data_dir is 0700 already; the umask also keeps the socket private
	// between Listen and Chmod (#207).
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
		// Serve only returns on failure; then `obsignet unlock` and `lock` stop working.
		log.Printf("control socket: %v", http.Serve(control, gateway.ControlHandler(keeper)))
	}()

	// docker stop sends SIGTERM: finish what's in flight, then Lock.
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

// newIdentity sets up the identity provider config.json names. It and
// newStorage are the only places that know which providers exist.
func newIdentity(cfg config.Auth) (auth.Identity, error) {
	name, section := cfg.Only()
	switch name {
	case "cloudflare":
		verifier, err := cloudflare.New(section)
		if err != nil {
			return nil, err
		}
		return verifier.Login, nil
	case "local":
		return local.New(cfg.Owner), nil
	}
	return nil, fmt.Errorf("config: unknown identity provider %q", name)
}

// newStorage checks the Storage Backend's config section when the Gateway
// starts, and returns what connects to it on each Unlock, with its
// credentials sealed under a key of its own.
func newStorage(cfg config.Config) (func(keys.MasterKeys) (storage.Backend, error), error) {
	name, section := cfg.Storage.Only()
	switch name {
	case "telegram":
		settings, err := telegram.Configure(cfg.DataDir, section)
		if err != nil {
			return nil, err
		}
		return func(key keys.MasterKeys) (storage.Backend, error) { return settings.New(key.BackendKeys(name)) }, nil
	}
	return nil, fmt.Errorf("config: unknown Storage Backend %q", name)
}

// newMirror is newStorage for the Mirror's backend (ADR-0011).
func newMirror(cfg config.Config) (func(keys.MasterKeys) (storage.Backend, error), error) {
	name, section := cfg.Mirror.Only()
	switch name {
	case "":
		return nil, errors.New("config: no mirror section")
	case "r2":
		settings, err := r2.Configure(cfg.DataDir, section)
		if err != nil {
			return nil, err
		}
		return func(key keys.MasterKeys) (storage.Backend, error) { return settings.New(key.BackendKeys(name)) }, nil
	}
	return nil, fmt.Errorf("config: unknown Mirror backend %q", name)
}

// failedBackend reports why a Storage Backend could not be set up.
type failedBackend struct{ err error }

func (backend failedBackend) Run(context.Context, func(string)) error { return backend.err }
func (backend failedBackend) Store(context.Context, string) (storage.Store, error) {
	return nil, backend.err
}

// login does the one-time login for the Storage Backend, or the Mirror's,
// when it needs one. It asks for the Recovery Phrase itself, so the
// credentials can be sealed without the Gateway running.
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
	// The login flow takes the 2FA password as a string, so it can't be cleared.
	return interactive.Login(context.Background(), os.Stdin, os.Stdout, func() (string, error) {
		secret, err := readSecret()
		defer clear(secret)
		return string(secret), err
	})
}

// loginAccount asks for a Storage Account's secrets, as its config entry
// names them, and seals them under that account's backend keys (#358). It
// doesn't try them: the sidecar serves one set of accounts at a time, the
// running Gateway's, so the next Unlock is what shows a wrong one.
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

// askRecoveryPhrase reads the Recovery Phrases at the terminal and checks
// them against the drive's key checks.
func askRecoveryPhrase(cfg config.Config) (keys.MasterKeys, error) {
	checks, err := readKeyChecks(cfg)
	if err != nil || checks.Empty() {
		return keys.MasterKeys{}, errors.Join(errors.New("run `obsignet init` first"), err)
	}
	phrases, err := typePhrases(checks.Phrases())
	if err != nil {
		return keys.MasterKeys{}, err
	}
	roots, err := keys.ParseRecoveryPhrases(phrases)
	clear(phrases)
	if err == nil {
		err = checks.Verify(roots)
	}
	return roots, err
}

// typePhrases reads count Recovery Phrases at the terminal, hidden, and
// returns them one per line: A, then B.
func typePhrases(count int) ([]byte, error) {
	if count == 2 {
		return typeSecrets("Recovery Phrase A", "Recovery Phrase B")
	}
	return typeSecrets("Recovery Phrase")
}

// typeSecrets asks for each of names, hidden, one per line.
func typeSecrets(names ...string) ([]byte, error) {
	phrases := make([]byte, 0, 4096) // room enough that append never leaves a copy behind
	for _, name := range names {
		fmt.Printf("%s: ", name)
		phrase, err := readSecret()
		fmt.Println()
		phrases = append(append(phrases, phrase...), '\n')
		clear(phrase)
		if err != nil {
			clear(phrases)
			return nil, err
		}
	}
	return phrases, nil
}

// restore moves the drive from the Mirror into the Storage Backend, a new
// Storage Account logged in with `obsignet login` (ADR-0011). Run it with
// the Gateway stopped.
func restore(cfg config.Config) error {
	newBackend, err := newStorage(cfg)
	if err != nil {
		return err
	}
	newMirrorBackend, err := newMirror(cfg)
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
	mirrored, err := newMirrorBackend(key)
	if err != nil {
		return err
	}
	backend, mirrored = storage.WithTimeouts(backend), storage.WithTimeouts(mirrored)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ran := false
	var restoreErr error
	err = backend.Run(ctx, func(string) {
		err := mirrored.Run(ctx, func(string) {
			ran = true
			restoreErr = restoreStores(ctx, key, backend, mirrored)
			cancel()
		})
		if !ran {
			restoreErr = fmt.Errorf("the Mirror: %w", err)
			cancel()
		}
	})
	if !ran && restoreErr == nil {
		return err
	}
	return restoreErr
}

func restoreStores(ctx context.Context, key keys.MasterKeys, backend, mirrored storage.Backend) error {
	var stores [4]storage.Store
	for i, open := range []struct {
		backend storage.Backend
		name    string
	}{{mirrored, key.ContentStoreName()}, {mirrored, key.JournalStoreName()}, {backend, key.ContentStoreName()}, {backend, key.JournalStoreName()}} {
		var err error
		if stores[i], err = open.backend.Store(ctx, open.name); err != nil {
			return err
		}
	}
	fmt.Println("Restoring from the Mirror...")
	damaged, err := mirror.Restore(ctx, key, stores[0], stores[1], stores[2], stores[3])
	if err != nil {
		return err
	}
	fmt.Printf("Restored. %d Versions outside Mirrored Folders are damaged; start the Gateway and Unlock.\n", damaged)
	return nil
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
// Recovery Phrases typed at this terminal, so they never pass through
// Cloudflare.
func unlock(cfg config.Config) error {
	checks, err := readKeyChecks(cfg)
	if err != nil {
		return err
	}
	phrase, err := typePhrases(checks.Phrases())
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

// migrate gives an Unlocked drive not yet migrated its Master Key B (#265),
// over the control socket, so phrase B never passes through Cloudflare. The
// Owner types a few of its words back before it takes effect.
func migrate(cfg config.Config) error {
	client := controlClient(cfg)
	response, err := client.Post("http://gateway/key-b", "", nil)
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	phrase, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("migrate failed: %s: %s", response.Status, strings.TrimSpace(string(phrase)))
	}
	fmt.Printf("Your new Recovery Phrase B. Write it down, labelled B, next to phrase A; it is shown only once. Unlocking will take both.\n\nRecovery Phrase B:\n%s\n\n", phrase)
	words := map[int]string{}
	for _, position := range slices.Sorted(slices.Values(rand.Perm(24)[:3])) {
		fmt.Printf("Word %d of phrase B: ", position+1)
		word, err := readLine()
		if err != nil {
			return err
		}
		words[position+1] = word
	}
	body, _ := json.Marshal(words)
	response, err = client.Post("http://gateway/key-b/confirm", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	reason, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("phrase B not added: %s: %s", response.Status, strings.TrimSpace(string(reason)))
	}
	fmt.Println("Phrase B added. From now on, Unlocking takes both phrases.")
	if _, err := os.Stat(cfg.UnlockPasskeyPath()); err == nil {
		fmt.Println("Passkey Unlock holds phrase A only, so it no longer Unlocks: set it up again in More.")
	}
	return nil
}

// keyC gives an Unlocked two-root drive its Master Key C (#299) over the
// control socket, so phrase C never passes through Cloudflare. The Owner
// types three of its words back before it takes effect; the secure
// Compartments are then open.
func keyC(cfg config.Config) error {
	client := controlClient(cfg)
	response, err := client.Post("http://gateway/key-c", "", nil)
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	phrase, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("key-c failed: %s: %s", response.Status, strings.TrimSpace(string(phrase)))
	}
	halves := strings.SplitN(string(phrase), "\n", 2)
	clear(phrase)
	if len(halves) != 2 {
		return errors.New("key-c failed: the Gateway did not answer two phrases")
	}
	fmt.Printf("Your new Recovery Phrase C, in two halves. Write both down, labelled C1 and C2, and keep them apart from phrases A and B; they are shown only once. Opening secure Compartments will take both.\n\nRecovery Phrase C1:\n%s\n\nRecovery Phrase C2:\n%s\n\n", halves[0], halves[1])
	words := map[int]string{}
	for _, position := range slices.Sorted(slices.Values(rand.Perm(48)[:3])) {
		fmt.Printf("Word %d of phrase C%d: ", position%24+1, position/24+1)
		word, err := readLine()
		if err != nil {
			return err
		}
		words[position+1] = word
	}
	body, _ := json.Marshal(words)
	return post(cfg, "/key-c/confirm", body, "Phrase C added. The secure Compartments are open until the drive Locks or you run `obsignet close-secure`.")
}

// openSecure opens the secure Compartments with phrase C, typed hidden on
// the Gateway host.
func openSecure(cfg config.Config) error {
	phrase, err := typeSecrets("Recovery Phrase C1", "Recovery Phrase C2")
	if err != nil {
		return err
	}
	defer clear(phrase)
	return post(cfg, "/secure/open", phrase, "Secure Compartments open")
}

// post sends body to path on the control socket and prints done if the
// Gateway answers 204.
func post(cfg config.Config, path string, body []byte, done string) error {
	response, err := controlClient(cfg).Post("http://gateway"+path, "application/octet-stream", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		reason, _ := io.ReadAll(response.Body)
		return fmt.Errorf("%s failed: %s: %s", strings.TrimPrefix(path, "/"), response.Status, strings.TrimSpace(string(reason)))
	}
	fmt.Println(done)
	return nil
}

// readLine reads one line typed at the terminal.
func readLine() (string, error) {
	var line []byte
	for buffer := make([]byte, 1); ; {
		if _, err := os.Stdin.Read(buffer); err != nil {
			return "", err
		}
		if buffer[0] == '\n' {
			return strings.TrimSpace(string(line)), nil
		}
		line = append(line, buffer[0])
	}
}

// fingerprint shows the Unlock Key's fingerprint, read from disk, and the
// transport key's, which only an Unlocked Gateway has, because it is derived
// from the Master Key.
func fingerprint(cfg config.Config) error {
	unlockKeys, err := readUnlockKeys(cfg)
	if err != nil {
		return fmt.Errorf("run `obsignet init` first: %w", err)
	}
	fmt.Printf("Unlock Key:    %s\n", keys.Fingerprint(transport.PublicKeys(unlockKeys)))
	transportKeys, err := runningTransportKey(cfg)
	if err != nil {
		fmt.Printf("Transport key: unavailable: %v\n", err)
		return nil
	}
	fmt.Printf("Transport key: %s\n", keys.Fingerprint(transportKeys))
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
