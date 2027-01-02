package vault

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/compartment"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/progress"
	"obsignet/internal/storage"
)

const fewestJournals = 2

var errUnmarked = errors.New("vault: no longer wanted there")

type driveJournal struct {
	open           *accounts.Open
	backend        storage.Backend
	name, copyName string
	original       storage.Store
	copies         *storage.Copies
	place          chan struct{}
	mu             sync.Mutex
	adding         string
	stopAdding     context.CancelFunc
	moving         *Movement
	uneven         bool
}

func newDriveJournal(ctx context.Context, open *accounts.Open, backend storage.Backend, key keys.MasterKeys, without bool) *driveJournal {
	kept := &driveJournal{open: open, name: key.JournalStoreName(), copyName: key.JournalCopyStoreName(), place: make(chan struct{}, 1)}
	if without {
		return kept
	}
	kept.backend = backend
	original, err := backend.Store(ctx, kept.name)
	if err != nil {
		log.Printf("Storage Backend: the Journal Store: %v", err)
		return kept
	}
	kept.original = original
	return kept
}

func (kept *driveJournal) store(ctx context.Context, id string) (storage.NamedStore, error) {
	if id != placement.Overflow {
		return kept.open.LiveStore(id, kept.name), nil
	}
	if kept.backend == nil {
		return nil, errors.New("vault: Telegram was removed")
	}
	store, err := kept.backend.Store(ctx, kept.copyName)
	if err != nil {
		return nil, err
	}
	return storage.ByName(store), nil
}

func (kept *driveJournal) home(ctx context.Context) (storage.Store, error) {
	found, err := kept.open.FindJournalChoice(ctx, kept.original)
	if err != nil {
		return nil, err
	}
	choice, chosen, err := kept.open.JournalChoice()
	if !chosen || err != nil {
		return nil, err
	}
	stores := map[string]storage.NamedStore{}
	var missing []string
	for _, id := range choice.Accounts {
		store, err := kept.store(ctx, id)
		if err != nil {
			return nil, err
		}
		stores[id] = store
		if id != placement.Overflow && kept.open.Stores(kept.name).Store(id) == nil {
			missing = append(missing, id)
		}
	}
	if len(missing) == len(stores) || found && len(missing) > 0 {
		return nil, fmt.Errorf("the drive's Journal is on accounts that haven't started: %s", strings.Join(missing, ", "))
	}
	if found {
		if err := kept.open.KeepJournalChoice(); err != nil {
			return nil, err
		}
	}
	copies := storage.CopiesOn(stores)
	if err := copies.Even(ctx); err != nil {
		log.Printf("Journal: %v", err)
		kept.uneven = true
	}
	return copies, nil
}

func (kept *driveJournal) on() []string {
	choice, _, _ := kept.open.JournalChoice()
	return choice.Accounts
}

func (vault *Vault) chosenJournal(ctx context.Context, backend storage.Backend, key keys.MasterKeys, without bool) (*driveJournal, storage.Store, error) {
	vault.mu.Lock()
	open := vault.current().accounts
	vault.mu.Unlock()
	if open == nil {
		return nil, nil, nil
	}
	kept := newDriveJournal(ctx, open, backend, key, without)
	home, err := kept.home(ctx)
	return kept, home, err
}

func (vault *Vault) startJournalAccounts(ctx context.Context, j *journal.Journal) {
	vault.mu.Lock()
	kept := vault.current().driveJournal
	vault.mu.Unlock()
	if kept != nil && kept.copies != nil {
		go vault.keepJournalAccounts(ctx, kept, j)
	}
}

func (vault *Vault) keepJournalAccounts(ctx context.Context, kept *driveJournal, j *journal.Journal) {
	failed := 0
	for {
		changed := kept.open.Changed()
		err := vault.placeDriveJournal(ctx, kept, j)
		if ctx.Err() != nil {
			return
		}
		var retry <-chan time.Time
		if err == nil {
			failed, changed = 0, nil
		} else {
			log.Printf("Journal: on its chosen accounts: %v", err)
			retry = time.After(vault.stuckWait(failed))
			failed++
		}
		select {
		case <-ctx.Done():
			return
		case <-kept.place:
			failed = 0
		case <-changed:
		case <-retry:
		}
	}
}

func (vault *Vault) placeDriveJournal(ctx context.Context, kept *driveJournal, j *journal.Journal) error {
	var failed []error
	if kept.uneven {
		if err := kept.copies.Even(ctx); err != nil {
			failed = append(failed, err)
		} else {
			kept.uneven = false
		}
	}
	choice, chosen, err := kept.open.JournalChoice()
	if !chosen || err != nil {
		return errors.Join(append(failed, err)...)
	}
	for _, id := range choice.Wanted {
		if !slices.Contains(choice.Accounts, id) {
			if err := vault.addJournalCopy(ctx, kept, j, id, choice.Accounts); err != nil && !errors.Is(err, errUnmarked) {
				failed = append(failed, err)
			}
		}
	}
	failed = append(failed, kept.open.NoteJournalChoice(ctx, kept.original), kept.deleteUnmarked(ctx))
	return errors.Join(failed...)
}

func (vault *Vault) addJournalCopy(ctx context.Context, kept *driveJournal, j *journal.Journal, id string, from []string) error {
	adding, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if !kept.startAdding(id, func() { stop(errUnmarked) }, Movement{Kind: journalMove, From: from, To: []string{id}, Working: true}) {
		return errUnmarked
	}
	err := vault.unlessStalled(adding, kept.copied, func(ctx context.Context) error {
		to, err := kept.store(ctx, id)
		if err != nil {
			return err
		}
		if err := deleteObjects(ctx, to); err != nil {
			return err
		}
		return j.Move(ctx, to, journal.Moving{
			Joins:    true,
			NewState: func() journal.State { return index.New() },
			Alive:    func() { progress.Step(ctx, "moving", 0, 0) },
			Switch:   func(context.Context) error { return vault.joinJournal(kept, id, to) },
		})
	})
	if errors.Is(context.Cause(adding), errUnmarked) {
		err = errUnmarked
	}
	kept.stopped(err)
	return err
}

func (kept *driveJournal) startAdding(id string, stop func(), moving Movement) bool {
	kept.mu.Lock()
	defer kept.mu.Unlock()
	choice, _, _ := kept.open.JournalChoice()
	if !slices.Contains(choice.Wanted, id) {
		return false
	}
	kept.adding, kept.stopAdding, kept.moving = id, stop, &moving
	return true
}

func (kept *driveJournal) copied(done, total int) {
	kept.mu.Lock()
	defer kept.mu.Unlock()
	if kept.moving != nil {
		kept.moving.copied(done, total)
	}
}

func (kept *driveJournal) stopped(err error) {
	kept.mu.Lock()
	defer kept.mu.Unlock()
	kept.adding, kept.stopAdding = "", nil
	if err == nil || errors.Is(err, errUnmarked) {
		kept.moving = nil
		return
	}
	stuck := *kept.moving
	stuck.Working, stuck.Stuck = false, err.Error()
	kept.moving = &stuck
}

func (vault *Vault) joinJournal(kept *driveJournal, id string, store storage.NamedStore) error {
	if err := kept.join(id, store); err != nil {
		return err
	}
	vault.setJournalOn(kept.open)
	return nil
}

func (kept *driveJournal) join(id string, store storage.NamedStore) error {
	kept.mu.Lock()
	defer kept.mu.Unlock()
	if err := kept.open.ChooseJournal(func(choice *accounts.JournalChoice) error {
		if !slices.Contains(choice.Wanted, id) {
			return errUnmarked
		}
		choice.Accounts = append(choice.Accounts, id)
		return nil
	}); err != nil {
		return err
	}
	kept.copies.Join(id, store)
	return nil
}

func (vault *Vault) setJournalOn(open *accounts.Open) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	choice, _, _ := open.JournalChoice()
	vault.current().journalOn = choice.Accounts
}

func (kept *driveJournal) deleteUnmarked(ctx context.Context) error {
	choice, _, _ := kept.open.JournalChoice()
	var failed []error
	for id, store := range kept.open.Stores(kept.name).All() {
		if slices.Contains(choice.Accounts, id) || slices.Contains(choice.Wanted, id) {
			continue
		}
		if err := deleteObjects(ctx, store); err != nil {
			failed = append(failed, fmt.Errorf("deleting the copy left on %s: %w", id, err))
		}
	}
	sharing, ok := kept.backend.(storage.Sharing)
	if !ok || slices.Contains(choice.Accounts, placement.Overflow) || slices.Contains(choice.Wanted, placement.Overflow) {
		return errors.Join(failed...)
	}
	return errors.Join(append(failed, emptyTitled(ctx, sharing, kept.copyName))...)
}

func emptyTitled(ctx context.Context, sharing storage.Sharing, title string) error {
	infos, err := sharing.Stores(ctx)
	if err != nil {
		return err
	}
	for _, info := range infos {
		if info.Title != title {
			continue
		}
		store, err := sharing.Open(ctx, info.ID)
		if err != nil {
			return err
		}
		if err := deleteObjects(ctx, store); err != nil {
			return err
		}
	}
	return nil
}

func deleteObjects(ctx context.Context, store storage.Store) error {
	objects, err := store.List(ctx)
	if err != nil || len(objects) == 0 {
		return err
	}
	refs := make([]string, 0, len(objects))
	for _, object := range objects {
		refs = append(refs, object.Ref)
	}
	return store.Delete(ctx, refs...)
}

// SetJournal keeps the drive's Journal on a Storage Account too, "" for
// Telegram, or no longer, for the Owner, from the drive (#554). Marked, it
// gets a copy in the background, and saves wait for it once that is
// complete and checked. Unmarked, which needs two others that hold the
// Journal, saves stop waiting for it at once and its copy is deleted.
func (vault *Vault) SetJournal(request Request, account string) ([]byte, error) {
	var body struct {
		Journal bool `json:"journal"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		u := vault.current()
		kept, on, without := u.driveJournal, slices.Clone(u.journalOn), u.withoutBackend
		vault.mu.Unlock()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case kept == nil || account == placement.Overflow && without || account != placement.Overflow && !kept.open.Listed(account):
			return nil, ErrNotFound
		case kept.copies == nil || body.Journal && kept.open.Draining(account):
			return nil, ErrRefused
		}
		if err := kept.choose(account, body.Journal, on); err != nil {
			return nil, err
		}
		vault.setJournalOn(kept.open)
		select {
		case kept.place <- struct{}{}:
		default:
		}
		return nil, nil
	})
}

func (kept *driveJournal) choose(account string, wanted bool, on []string) error {
	kept.mu.Lock()
	defer kept.mu.Unlock()
	is := func(id string) bool { return id == account }
	err := kept.open.ChooseJournal(func(choice *accounts.JournalChoice) error {
		if choice.Serial == 0 {
			choice.Accounts, choice.Wanted = slices.Clone(on), slices.Clone(on)
		}
		choice.Wanted = slices.DeleteFunc(choice.Wanted, is)
		if wanted {
			choice.Wanted = append(choice.Wanted, account)
			return nil
		}
		held := len(choice.Accounts)
		choice.Accounts = slices.DeleteFunc(choice.Accounts, is)
		if len(choice.Accounts) < held && len(choice.Accounts) < fewestJournals {
			return ErrRefused
		}
		return nil
	})
	if err != nil || wanted {
		return err
	}
	kept.copies.Drop(account)
	if kept.adding == account && kept.stopAdding != nil {
		kept.stopAdding()
	}
	if kept.moving != nil && slices.Contains(kept.moving.To, account) {
		kept.moving = nil
	}
	return nil
}

func (kept *driveJournal) movement() (moving Movement, ok bool) {
	kept.mu.Lock()
	defer kept.mu.Unlock()
	if kept.moving == nil {
		return Movement{}, false
	}
	return *kept.moving, true
}

func (u *unlocked) newJournalHome() []string {
	if u.accounts == nil {
		return nil
	}
	choice, chosen, _ := u.accounts.JournalChoice()
	if !chosen {
		return nil
	}
	to, err := journalTarget(u.accounts.Rooms(), choice.Accounts, nil)
	if err != nil {
		log.Printf("Compartments: no two of the drive's Journal Accounts for a new one's Journal: %v", err)
	}
	return to
}

func (u *unlocked) setHome(ctx context.Context, id string, home index.Home) error {
	return u.files.SetHome(ctx, id, home)
}

func (u *unlocked) compartmentJournalsOn() map[string]bool {
	on := map[string]bool{}
	for _, each := range u.compartments {
		for _, account := range each.JournalOn() {
			on[account] = true
		}
	}
	return on
}

func (u *unlocked) compartmentJournalOn(account string) error {
	for _, each := range u.compartments {
		if slices.Contains(each.JournalOn(), account) {
			return fmt.Errorf("%w: %s's Journal is still there", ErrAccountHeld, each.Name())
		}
	}
	return nil
}

func journalsGone(ctx context.Context, open *accounts.Open, account string) error {
	if !open.JournalFlagged(account) {
		return nil
	}
	held, err := open.HoldsStore(ctx, account, func(name string) bool { return strings.HasSuffix(name, compartment.AccountsJournalSuffix) })
	if err != nil {
		return fmt.Errorf("%w: it can't say whether a Compartment's Journal is still there: %v", ErrAccountHeld, err)
	}
	if held {
		return fmt.Errorf("%w: a Compartment's Journal is still there", ErrAccountHeld)
	}
	return nil
}

func (u *unlocked) journalWanted() []string {
	if u.accounts == nil {
		return nil
	}
	choice, _, _ := u.accounts.JournalChoice()
	return choice.Wanted
}
