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

	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/seal"
)

const addedFile = "accounts-added"

const addedKeys = "accounts-added"

var addedContext = seal.Context("accounts-added")

func (runner *Runner) addedPath() string { return filepath.Join(runner.Secrets.DataDir, addedFile) }

func (runner *Runner) readAdded(key keys.MasterKeys) ([]config.Account, error) {
	plain, err := seal.ReadFile(runner.addedPath(), key.BackendKeys(addedKeys), keys.Epoch, addedContext)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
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
	return seal.WriteFile(runner.addedPath(), key.BackendKeys(addedKeys), keys.Epoch, addedContext, plain)
}

// ErrTaken means an account ID is in use, or once was: an ID names the
// account's bucket and is recorded with every piece, so it is never reused.
var ErrTaken = errors.New("accounts: that ID is taken")

// ErrBadID means an account ID doesn't follow S3's bucket-name rules.
var ErrBadID = errors.New("accounts: use 3 to 63 lowercase letters, digits and hyphens, starting and ending with a letter or digit")

// Free says whether id can name a new account.
func (open *Open) Free(id string) error {
	if !open.runner.Sidecar.ValidID(id) {
		return ErrBadID
	}
	if _, ok := open.find(id); ok {
		return ErrTaken
	}
	return nil
}

// Check signs in to an account not yet added, with its secrets, and reads
// its free room (#555): nothing is saved.
func (open *Open) Check(ctx context.Context, account config.Account, secrets map[string]string) error {
	options := maps.Clone(account.Options)
	if options == nil {
		options = map[string]string{}
	}
	maps.Copy(options, secrets)
	return open.runner.Sidecar.Check(ctx, Account{ID: account.ID, Type: account.Type, Options: options})
}

// Add adds an account while Unlocked (#431): its secrets are sealed, it
// joins the accounts added in the browser, and the sidecar starts it at
// once. While fewer than two are, it is a Journal Account; the Journal moves
// to the pair at the next Unlock. An account that saved but couldn't start
// shows as failing, and is tried again at the next Unlock.
func (open *Open) Add(ctx context.Context, key keys.MasterKeys, account config.Account, secrets map[string]string) error {
	return open.add(ctx, key, account, secrets, true)
}

// AddWithoutJournal adds an account as Add does, but never as a Journal
// Account (#544).
func (open *Open) AddWithoutJournal(ctx context.Context, key keys.MasterKeys, account config.Account, secrets map[string]string) error {
	return open.add(ctx, key, account, secrets, false)
}

func (open *Open) add(ctx context.Context, key keys.MasterKeys, account config.Account, secrets map[string]string, journal bool) error {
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
	account.Journal = journal && journals < 2

	backendKeys := key.BackendKeys(BackendName(account.ID))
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
	starting := Account{ID: account.ID, Type: account.Type, Options: options}
	pool, _ := open.running()
	if pool == nil {
		pool, err = open.runner.Sidecar.Start(ctx, []Account{starting})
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

// Google are the started Google Drive accounts, those whose Gateway signs
// in (#431), by ID.
func (open *Open) Google() []string {
	_, started := open.running()
	var ids []string
	for _, account := range started {
		if account.Type == "drive" && slices.Contains(account.Secrets, "token") {
			ids = append(ids, account.ID)
		}
	}
	return ids
}
