package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"obsignet/internal/atomicfile"
	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/seal"
	"obsignet/internal/storage/rclone"
)

// addedFile is the accounts added in the browser (#431), sealed in the data
// directory beside their logins. It can't live in the Journal: the Journal
// is on the Journal Accounts, whose logins are needed to read it.
const addedFile = "accounts-added"

// addedKeys names the keys the list is sealed under: not an account's,
// since those are all "account/<id>".
const addedKeys = "accounts-added"

var addedContext = seal.Context("accounts-added")

func (runner *Runner) addedPath() string { return filepath.Join(runner.Secrets.DataDir, addedFile) }

func (runner *Runner) readAdded(key keys.MasterKeys) ([]config.Account, error) {
	sealed, err := os.ReadFile(runner.addedPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	plain, err := seal.OpenBytes(key.BackendKeys(addedKeys), addedContext, sealed)
	if err != nil {
		return nil, err
	}
	var added []config.Account
	return added, json.Unmarshal(plain, &added)
}

func (runner *Runner) writeAdded(key keys.MasterKeys, added []config.Account) error {
	plain, err := json.Marshal(added)
	if err != nil {
		return err
	}
	sealed, err := seal.Seal(key.BackendKeys(addedKeys), keys.Epoch, addedContext, plain)
	if err != nil {
		return err
	}
	return atomicfile.Write(runner.addedPath(), sealed)
}

// ErrTaken means an account ID is in use, or once was: an ID names the
// account's bucket and is recorded with every piece, so it is never reused.
var ErrTaken = errors.New("accounts: that ID is taken")

// ErrBadID means an account ID doesn't follow S3's bucket-name rules.
var ErrBadID = errors.New("accounts: use 3 to 63 lowercase letters, digits and hyphens, starting and ending with a letter or digit")

// Free says whether id can name a new account.
func (open *Open) Free(id string) error {
	if !rclone.ValidID(id) {
		return ErrBadID
	}
	if _, ok := open.find(id); ok {
		return ErrTaken
	}
	return nil
}

// Add adds an account while Unlocked (#431): its secrets are sealed, it
// joins the accounts added in the browser, and the sidecar starts it at
// once. While fewer than two are, it is a Journal Account; the Journal moves
// to the pair at the next Unlock. An account that saved but couldn't start
// shows as failing, and is tried again at the next Unlock.
func (open *Open) Add(ctx context.Context, key keys.MasterKeys, account config.Account, secrets map[string]string) error {
	open.adding.Lock()
	defer open.adding.Unlock()
	if err := open.Free(account.ID); err != nil {
		return err
	}
	open.mu.Lock()
	journals := 0
	for _, listed := range open.listed {
		if listed.Journal {
			journals++
		}
	}
	open.mu.Unlock()
	account.Journal = journals < 2

	backendKeys := key.BackendKeys(rclone.BackendName(account.ID))
	if err := open.runner.Secrets.Save(account.ID, backendKeys, secrets); err != nil {
		return err
	}
	added, err := open.runner.readAdded(key)
	if err != nil {
		return fmt.Errorf("the accounts added before: %w", err)
	}
	if err := open.runner.writeAdded(key, append(added, account)); err != nil {
		return err
	}

	options := maps.Clone(account.Options)
	if options == nil {
		options = map[string]string{}
	}
	maps.Copy(options, secrets)
	starting := rclone.Account{ID: account.ID, Type: account.Type, Options: options}
	pool, _ := open.running()
	if pool == nil {
		pool, err = open.runner.Sidecar.Start(ctx, []rclone.Account{starting})
	} else {
		err = pool.Add(ctx, starting)
	}

	open.mu.Lock()
	open.listed = append(open.listed, account)
	open.keys[account.ID] = backendKeys
	open.states[account.ID] = State{ID: account.ID, Journal: account.Journal, State: "starting"}
	if err == nil {
		open.pool, open.started = pool, append(slices.Clone(open.started), account)
	}
	open.mu.Unlock()
	if err != nil {
		open.set(account.ID, func(state *State) { state.State = "error: " + err.Error() })
		return fmt.Errorf("saved, but it couldn't start: %w", err)
	}
	open.Refresh(ctx)
	return nil
}
