package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
)

const (
	journalChoiceFile = "journal-accounts"
	journalNote       = "journal-accounts"
	noteWithin        = time.Minute
)

var (
	journalChoiceContext = seal.Context("journal-accounts")
	journalNoteContext   = seal.Context("journal-accounts-note")
)

// JournalChoice is which accounts keep the drive's Journal, as the Owner
// chose in the app (#554), Telegram as "". It is sealed on the Gateway's
// disk, where it goes before config.json, and as a note on every account.
type JournalChoice struct {
	// Serial is one more at each change: of several notes, the highest
	// counts.
	Serial uint64 `json:"serial"`
	// Accounts hold the Journal, and every save waits for them all.
	Accounts []string `json:"accounts"`
	// Wanted are those the Owner has marked: one not yet among Accounts is
	// still to get its copy.
	Wanted []string `json:"wanted"`
}

func (choice JournalChoice) clone() JournalChoice {
	return JournalChoice{choice.Serial, slices.Clone(choice.Accounts), slices.Clone(choice.Wanted)}
}

func (runner *Runner) journalChoicePath() string {
	return filepath.Join(runner.Secrets.DataDir, journalChoiceFile)
}

func (open *Open) readJournalChoice() {
	plain, err := seal.ReadFile(open.runner.journalChoicePath(), open.journalKeys, keys.Epoch, journalChoiceContext)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	choice := &JournalChoice{}
	if err == nil {
		err = json.Unmarshal(plain, choice)
	}
	if err != nil {
		open.journalErr = fmt.Errorf("which accounts keep the drive's Journal: %w", err)
		return
	}
	open.journalChoice = choice
}

// JournalChoice is the Owner's choice of accounts for the drive's Journal,
// and false if none was made: then config.json and the accounts added first
// say it. The error is why the choice can't be read.
func (open *Open) JournalChoice() (JournalChoice, bool, error) {
	open.mu.Lock()
	defer open.mu.Unlock()
	if open.journalChoice == nil {
		return JournalChoice{}, false, open.journalErr
	}
	return open.journalChoice.clone(), true, nil
}

// ChooseJournal changes the choice and seals it on the Gateway's disk,
// unless change refuses. Callers don't run at once.
func (open *Open) ChooseJournal(change func(*JournalChoice) error) error {
	choice, _, err := open.JournalChoice()
	if err != nil {
		return err
	}
	if err := change(&choice); err != nil {
		return err
	}
	choice.Serial++
	return open.keepJournalChoice(choice)
}

func (open *Open) keepJournalChoice(choice JournalChoice) error {
	plain, err := json.Marshal(choice)
	if err != nil {
		return err
	}
	if err := seal.WriteFile(open.runner.journalChoicePath(), open.journalKeys, keys.Epoch, journalChoiceContext, plain); err != nil {
		return err
	}
	open.mu.Lock()
	defer open.mu.Unlock()
	open.journalChoice = &choice
	return nil
}

func (open *Open) keepsJournal(account config.Account) bool {
	if open.journalChoice == nil {
		return account.Journal
	}
	return slices.Contains(open.journalChoice.Accounts, account.ID)
}

func (open *Open) reservesForJournal(account config.Account) bool {
	open.mu.Lock()
	defer open.mu.Unlock()
	return account.Journal || open.keepsJournal(account)
}

// FindJournalChoice looks for the choice in the accounts' notes if the
// Gateway's disk has none, as after the Gateway was lost (#554), and says
// whether it took it from there: for this Unlocked period only, until
// KeepJournalChoice. telegram is the Store Telegram's note is in, or nil.
func (open *Open) FindJournalChoice(ctx context.Context, telegram storage.Store) (found bool, err error) {
	if _, chosen, err := open.JournalChoice(); chosen || err != nil {
		return false, err
	}
	var mu sync.Mutex
	var newest *JournalChoice
	err = open.onNotes(ctx, telegram, func(ctx context.Context, store storage.Store) error {
		choice, _, err := open.readNote(ctx, store)
		mu.Lock()
		defer mu.Unlock()
		if choice != nil && (newest == nil || choice.Serial > newest.Serial) {
			newest = choice
		}
		return err
	})
	if err != nil {
		log.Printf("Storage Accounts: reading which keep the drive's Journal: %v", err)
	}
	if newest == nil {
		return false, nil
	}
	open.mu.Lock()
	defer open.mu.Unlock()
	open.journalChoice = newest
	return true, nil
}

// KeepJournalChoice seals a choice FindJournalChoice found on the Gateway's
// disk, once the Journal is known to be whole there.
func (open *Open) KeepJournalChoice() error {
	choice, chosen, err := open.JournalChoice()
	if !chosen || err != nil {
		return err
	}
	return open.keepJournalChoice(choice)
}

// NoteJournalChoice puts the choice as a sealed note on every started
// account that hasn't got it yet.
func (open *Open) NoteJournalChoice(ctx context.Context, telegram storage.Store) error {
	choice, chosen, err := open.JournalChoice()
	if !chosen || err != nil {
		return err
	}
	plain, err := json.Marshal(choice)
	if err != nil {
		return err
	}
	return open.onNotes(ctx, telegram, func(ctx context.Context, store storage.Store) error {
		there, old, err := open.readNote(ctx, store)
		if err != nil || there != nil && there.Serial >= choice.Serial {
			return err
		}
		sealed, err := seal.Seal(open.journalKeys, keys.Epoch, journalNoteContext, plain)
		if err != nil {
			return err
		}
		ref, err := store.Put(ctx, journalNote, bytes.NewReader(sealed), int64(len(sealed)))
		if err != nil {
			return err
		}
		old = slices.DeleteFunc(old, func(each string) bool { return each == ref })
		if len(old) == 0 {
			return nil
		}
		return store.Delete(ctx, old...)
	})
}

func (open *Open) readNote(ctx context.Context, store storage.Store) (newest *JournalChoice, refs []string, err error) {
	objects, err := store.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, object := range objects {
		if object.Name != journalNote {
			continue
		}
		refs = append(refs, object.Ref)
		sealed, err := store.Get(ctx, object.Ref, 0, object.Size)
		if err != nil {
			return nil, nil, err
		}
		plain, err := seal.OpenBytes(open.journalKeys, journalNoteContext, sealed)
		if err != nil {
			continue
		}
		choice := &JournalChoice{}
		if json.Unmarshal(plain, choice) == nil && (newest == nil || choice.Serial > newest.Serial) {
			newest = choice
		}
	}
	return newest, refs, nil
}

func (open *Open) onNotes(ctx context.Context, telegram storage.Store, do func(context.Context, storage.Store) error) error {
	stores := map[string]storage.Store{}
	for id, store := range open.Stores(ActivityStore).All() {
		stores[id] = store
	}
	if telegram != nil {
		stores["Telegram"] = telegram
	}
	ids := slices.Sorted(maps.Keys(stores))
	failed := make([]error, len(ids))
	var asking sync.WaitGroup
	for i, id := range ids {
		asking.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, noteWithin)
			defer cancel()
			if err := do(ctx, stores[id]); err != nil {
				failed[i] = fmt.Errorf("%s: %w", id, err)
			}
		})
	}
	asking.Wait()
	return errors.Join(failed...)
}

// LiveStore is account's Store called name as it is at each call: it fails
// while the account isn't started, and works once it is.
func (open *Open) LiveStore(account, name string) storage.NamedStore {
	return storage.Named(liveStore{open.Stores(name), account})
}

type liveStore struct {
	stores interface {
		Store(id string) storage.NamedStore
	}
	account string
}

func (live liveStore) store() (storage.Store, error) {
	if store := live.stores.Store(live.account); store != nil {
		return store, nil
	}
	return nil, fmt.Errorf("%s hasn't started", live.account)
}

func (live liveStore) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	store, err := live.store()
	if err != nil {
		return "", err
	}
	return store.Put(ctx, name, data, size)
}

func (live liveStore) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	store, err := live.store()
	if err != nil {
		return nil, err
	}
	return store.Get(ctx, ref, offset, length)
}

func (live liveStore) Delete(ctx context.Context, refs ...string) error {
	store, err := live.store()
	if err != nil {
		return err
	}
	return store.Delete(ctx, refs...)
}

func (live liveStore) List(ctx context.Context) ([]storage.Object, error) {
	store, err := live.store()
	if err != nil {
		return nil, err
	}
	return store.List(ctx)
}

// DriveJournalStores are the Stores called name on the started accounts
// that keep the drive's Journal, by account ID: those the Owner chose
// (#554), without Telegram, or else the Journal Accounts.
func (open *Open) DriveJournalStores(name string) map[string]storage.NamedStore {
	choice, chosen, _ := open.JournalChoice()
	if !chosen {
		return open.JournalStores(name)
	}
	stores := map[string]storage.NamedStore{}
	for _, id := range choice.Accounts {
		if id == placement.Overflow {
			continue
		}
		if store := open.Stores(name).Store(id); store != nil {
			stores[id] = store
		}
	}
	return stores
}

// JournalFlagged says whether config.json, or being among the first two
// accounts added, makes account one of the pair where Compartments that use
// every account keep their Journals from before the Owner chose (#554).
func (open *Open) JournalFlagged(account string) bool {
	listed, ok := open.find(account)
	return ok && listed.Journal
}

// HoldsStore says whether any Store on account whose name fits still holds
// something.
func (open *Open) HoldsStore(ctx context.Context, account string, fits func(name string) bool) (bool, error) {
	pool, _ := open.running()
	if pool == nil {
		return false, errors.New("accounts: not started")
	}
	names, err := pool.Names(ctx, account)
	if err != nil {
		return false, err
	}
	for _, name := range names {
		if !fits(name) {
			continue
		}
		objects, err := open.LiveStore(account, name).List(ctx)
		if err != nil || len(objects) > 0 {
			return true, err
		}
	}
	return false, nil
}
