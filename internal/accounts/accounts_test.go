package accounts

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

type fakeSidecar struct {
	fail     error
	left     map[string]error
	started  []Account
	checked  []Account
	checkErr error
	pool     *fakePool
}

func (*fakeSidecar) ValidID(id string) bool { return id == strings.ToLower(id) }

func (sidecar *fakeSidecar) Check(_ context.Context, account Account) error {
	sidecar.checked = append(sidecar.checked, account)
	return sidecar.checkErr
}

func (sidecar *fakeSidecar) Start(_ context.Context, accounts []Account) (Pool, error) {
	if sidecar.fail != nil {
		return nil, sidecar.fail
	}
	sidecar.started = accounts
	sidecar.pool = &fakePool{stores: map[string]*storagetest.Store{}, room: map[string]int64{}, options: map[string]map[string]string{}, left: sidecar.left}
	return sidecar.pool, nil
}

type fakePool struct {
	mu      sync.Mutex
	touched map[string]int
	added   []Account
	renewed []Account
	addErr  error
	left    map[string]error
	stores  map[string]*storagetest.Store
	room    map[string]int64
	roomErr error
	options map[string]map[string]string
	stopped bool
	deleted []string
}

func (pool *fakePool) Store(account, name string) storage.Store {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.stores[account] == nil {
		pool.stores[account] = &storagetest.Store{}
	}
	if name == ActivityStore {
		return touching{pool.stores[account], func() {
			pool.mu.Lock()
			defer pool.mu.Unlock()
			if pool.touched == nil {
				pool.touched = map[string]int{}
			}
			pool.touched[account]++
		}}
	}
	return pool.stores[account]
}

type touching struct {
	*storagetest.Store
	put func()
}

func (store touching) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	store.put()
	return store.Store.Put(ctx, name, data, size)
}

func (pool *fakePool) Names(context.Context, string) ([]string, error) { return nil, nil }
func (pool *fakePool) Left() map[string]error                          { return pool.left }
func (pool *fakePool) Note(context.Context, string, string, []byte) error {
	return nil
}

func (pool *fakePool) DeleteAll(_ context.Context, account string) error {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	pool.deleted = append(pool.deleted, account)
	return nil
}

func (pool *fakePool) Add(_ context.Context, account Account) error {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	pool.added = append(pool.added, account)
	return pool.addErr
}

func (pool *fakePool) Renew(_ context.Context, account Account) error {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	pool.renewed = append(pool.renewed, account)
	return nil
}

func (pool *fakePool) Room(_ context.Context, account string, size int64, journal bool) (int64, error) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	room := pool.room[account]
	if size > 0 {
		room = size
	}
	if journal {
		room -= 1 << 30
	}
	return room, pool.roomErr
}

func (pool *fakePool) Options(_ context.Context, account string) (map[string]string, error) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	return pool.options[account], nil
}

func (pool *fakePool) Stop(context.Context) error {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	pool.stopped = true
	return nil
}

func answers(values ...string) func() (string, error) {
	return func() (string, error) {
		value := values[0]
		values = values[1:]
		return value, nil
	}
}

func runner(t *testing.T, key keys.MasterKeys) (*Runner, *fakeSidecar) {
	t.Helper()
	sidecar := &fakeSidecar{}
	runner := &Runner{
		Listed: []config.Account{
			{ID: "gdrive", Type: "drive", Options: map[string]string{"scope": "drive.file"}, Secrets: []string{"token"}, Journal: true},
			{ID: "b2-free", Type: "b2", Secrets: []string{"account", "key"}, SizeGB: 10},
			{ID: "never-logged-in", Type: "b2", Secrets: []string{"key"}, Journal: true},
		},
		Secrets: Secrets{DataDir: t.TempDir()},
		Sidecar: sidecar,
	}
	login := func(id string, names []string, values ...string) {
		if err := runner.Secrets.Login(id, names, key.BackendKeys(BackendName(id)), io.Discard, answers(values...)); err != nil {
			t.Fatal(err)
		}
	}
	login("gdrive", []string{"token"}, `{"access_token":"old"}`)
	login("b2-free", []string{"account", "key"}, "acc", "k")
	return runner, sidecar
}

func TestStartRefreshAndLock(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	open := runner.Start(t.Context(), key)

	if len(sidecar.started) != 2 || sidecar.started[0].Options["scope"] != "drive.file" || sidecar.started[0].Options["token"] != `{"access_token":"old"}` || sidecar.started[1].Options["key"] != "k" {
		t.Fatalf("sidecar got %+v", sidecar.started)
	}
	states := open.States()
	if len(states) != 3 || states[0].State != "starting" || !strings.Contains(states[2].State, "login account never-logged-in") {
		t.Errorf("states %+v", states)
	}
	if stores := open.Stores("content").All(); len(stores) != 2 || stores["gdrive"] == nil || stores["never-logged-in"] != nil {
		t.Errorf("Stores %v", stores)
	}

	pool := sidecar.pool
	pool.room["gdrive"] = 5 << 30
	pool.options["gdrive"] = map[string]string{"scope": "drive.file", "token": `{"access_token":"new"}`}
	open.Refresh(t.Context())
	states = open.States()
	if states[0].State != "ok" || states[0].Room != 4<<30 || states[1].Room != 10<<30 {
		t.Errorf("after Refresh: %+v", states)
	}
	if rooms := open.Rooms(); len(rooms) != 3 || rooms[0].ID != "b2-free" || rooms[1].ID != "gdrive" || rooms[2].ID != placement.Overflow {
		t.Errorf("Rooms, most room first and Telegram last: %+v", rooms)
	}
	open.SetOrder([]string{"gdrive", placement.Overflow})
	if rooms := open.Rooms(); len(rooms) != 3 || rooms[0].ID != "gdrive" || rooms[1].ID != "b2-free" || rooms[2].ID != placement.Overflow {
		t.Errorf("Rooms in the drive's order: %+v", rooms)
	}
	values, _ := runner.Secrets.Read("gdrive", key.BackendKeys(BackendName("gdrive")))
	if values["token"] != `{"access_token":"new"}` || values["scope"] != "" {
		t.Errorf("sealed again: %v", values)
	}

	pool.roomErr = errors.New("quota API down")
	open.Refresh(t.Context())
	if rooms := open.Rooms(); len(rooms) != 1 || rooms[0].ID != placement.Overflow || !strings.Contains(open.States()[0].State, "quota API down") {
		t.Errorf("failing: %+v, %+v", rooms, open.States())
	}

	ctx, lock := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { open.Run(ctx); close(done) }()
	lock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't end at Lock")
	}
	if !pool.stopped {
		t.Error("the accounts weren't dropped from the sidecar at Lock")
	}
}

func TestASidecarThatWontStart(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	sidecar.fail = errors.New("connection refused")
	open := runner.Start(t.Context(), key)
	if stores := open.Stores("content").All(); len(stores) != 0 {
		t.Errorf("Stores %v", stores)
	}
	if states := open.States(); !strings.Contains(states[0].State, "connection refused") || !strings.Contains(states[1].State, "connection refused") {
		t.Errorf("states %+v", states)
	}
	if rooms := open.Rooms(); len(rooms) != 1 || rooms[0].ID != placement.Overflow {
		t.Errorf("Rooms %v", rooms)
	}
	ctx, lock := context.WithCancel(t.Context())
	lock()
	open.Run(ctx)
}

// A draining account takes no new pieces; the weekly activity write puts
// and deletes a small object on each account that is ok (#363).
func TestDrainingAndTouch(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	runner.Listed[1].Draining = true
	open := runner.Start(t.Context(), key)
	sidecar.pool.room["gdrive"] = 5 << 30
	open.Refresh(t.Context())
	if rooms := open.Rooms(); len(rooms) != 2 || rooms[0].ID != "gdrive" || rooms[1].ID != placement.Overflow {
		t.Errorf("Rooms %+v", rooms)
	}
	if !open.Draining("b2-free") || open.Draining("gdrive") || !open.States()[1].Draining {
		t.Error("draining isn't said")
	}
	open.Touch(t.Context())
	pool := sidecar.pool
	if pool.touched["gdrive"] != 1 || pool.touched["b2-free"] != 1 {
		t.Errorf("touched %v", pool.touched)
	}
	for id, store := range pool.stores {
		if objects, _ := store.List(t.Context()); len(objects) != 0 {
			t.Errorf("%s keeps %d objects after the write", id, len(objects))
		}
	}
}

// Accounts added in the browser start at once, the first two as Journal
// Accounts, and are there again at the next Unlock (#431).
func TestAddedAccountsStartAndStay(t *testing.T) {
	key := keys.NewMasterKeys()
	sidecar := &fakeSidecar{}
	runner := &Runner{Secrets: Secrets{DataDir: t.TempDir()}, Sidecar: sidecar}
	open := runner.Start(t.Context(), key)
	if open.Any() || len(open.Stores("content").All()) != 0 {
		t.Fatal("accounts before any was added")
	}
	add := func(id string) error {
		return open.Add(t.Context(), key, config.Account{ID: id, Type: "drive", Options: map[string]string{"scope": "drive.file"}, Secrets: []string{"token"}}, map[string]string{"token": "t-" + id})
	}
	if err := open.AddWithoutJournal(t.Context(), key, config.Account{ID: "telegram-2", Type: "telegram", Secrets: []string{"session"}}, map[string]string{"session": "s"}); err != nil {
		t.Fatal(err)
	}
	if err := add("gdrive-1"); err != nil {
		t.Fatal(err)
	}
	if sidecar.pool == nil || len(sidecar.started) != 1 || sidecar.started[0].Options["session"] != "s" {
		t.Fatalf("the first account didn't start the sidecar: %+v", sidecar.started)
	}
	if err := add("gdrive-2"); err != nil {
		t.Fatal(err)
	}
	if err := add("gdrive-3"); err != nil {
		t.Fatal(err)
	}
	if len(sidecar.pool.added) != 3 || open.Stores("content").Store("gdrive-3") == nil {
		t.Errorf("later accounts weren't added to the running pool: %+v", sidecar.pool.added)
	}
	if err := add("gdrive-2"); !errors.Is(err, ErrTaken) {
		t.Errorf("an ID taken: %v", err)
	}
	if err := add("X"); !errors.Is(err, ErrBadID) {
		t.Errorf("a bad ID: %v", err)
	}
	journals := func(states []State) (ids []string) {
		for _, state := range states {
			if state.Journal {
				ids = append(ids, state.ID)
			}
		}
		return ids
	}
	if got := journals(open.States()); !slices.Equal(got, []string{"gdrive-1", "gdrive-2"}) {
		t.Errorf("Journal Accounts %v", got)
	}

	again := runner.Start(t.Context(), key)
	if states := again.States(); len(states) != 4 || states[3].ID != "gdrive-3" || !slices.Equal(journals(states), []string{"gdrive-1", "gdrive-2"}) {
		t.Errorf("at the next Unlock: %+v", states)
	}
	if len(sidecar.started) != 4 || sidecar.started[3].Options["token"] != "t-gdrive-3" {
		t.Errorf("the next Unlock started %+v", sidecar.started)
	}
}

// An account whose Stores couldn't all move into the Obsignet folder sits
// this Unlock out as failing, so nothing on it counts as lost (#436).
func TestAnAccountLeftOutFails(t *testing.T) {
	key := keys.NewMasterKeys()
	secrets := Secrets{DataDir: t.TempDir()}
	listed := []config.Account{{ID: "gdrive-1", Type: "drive", Secrets: []string{"token"}, Journal: true}, {ID: "gdrive-2", Type: "drive", Secrets: []string{"token"}, Journal: true}}
	for _, account := range listed {
		if err := secrets.Login(account.ID, account.Secrets, key.BackendKeys(BackendName(account.ID)), io.Discard, func() (string, error) { return "t", nil }); err != nil {
			t.Fatal(err)
		}
	}
	sidecar := &fakeSidecar{left: map[string]error{"gdrive-2": errors.New("1 Stores still outside Obsignet")}}
	open := (&Runner{Listed: listed, Secrets: secrets, Sidecar: sidecar}).Start(t.Context(), key)
	open.Refresh(t.Context())
	states := open.States()
	if states[0].State != "ok" || !strings.Contains(states[1].State, "still outside Obsignet") {
		t.Errorf("states %+v", states)
	}
	if stores := open.Stores("content").All(); len(stores) != 1 || stores["gdrive-1"] == nil {
		t.Errorf("Stores %v", stores)
	}
}

// The archive account takes no new pieces, and the repair pass empties it
// of ordinary ones as if it were draining (#546); Telegram can be it.
func TestArchiveTakesNoPieces(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	open := runner.Start(t.Context(), key)
	sidecar.pool.room["gdrive"] = 5 << 30
	sidecar.pool.room["b2-free"] = 5 << 30
	open.Refresh(t.Context())
	changed := open.Changed()
	open.SetArchive("b2-free", true)
	select {
	case <-changed:
	default:
		t.Error("choosing an archive account isn't a change")
	}
	ids := func() []string {
		var ids []string
		for _, room := range open.Rooms() {
			ids = append(ids, room.ID)
		}
		return ids
	}
	if got := ids(); slices.Contains(got, "b2-free") || len(got) != 2 {
		t.Errorf("Rooms %v", got)
	}
	if !open.Draining("b2-free") || open.States()[1].Draining || !open.States()[1].Archive {
		t.Errorf("the archive account: %+v", open.States()[1])
	}
	if room, ok := open.ArchiveRoom(); !ok || room.ID != "b2-free" || room.Room <= 0 {
		t.Errorf("the archive's room: %+v, %v", room, ok)
	}
	open.SetArchive(placement.Overflow, true)
	if got := ids(); slices.Contains(got, placement.Overflow) || len(got) != 2 || !open.Draining(placement.Overflow) {
		t.Errorf("Telegram as the archive: Rooms %v", got)
	}
	open.SetArchive("", false)
	if _, ok := open.Archive(); ok || len(ids()) != 3 {
		t.Errorf("none chosen: Rooms %v", ids())
	}
	if _, ok := open.ArchiveRoom(); ok {
		t.Error("room on an archive account when none is chosen")
	}
}

// Removing an account deletes Obsignet's data on it, and it stops; its
// sealed secrets go too, reached or not (#545).
func TestDeletingAllOnARemovedAccount(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	runner.Listed = append(runner.Listed, config.Account{ID: "tg", Type: "telegram", Secrets: []string{"session"}})
	if err := runner.Secrets.Login("tg", []string{"session"}, key.BackendKeys(BackendName("tg")), io.Discard, answers("s")); err != nil {
		t.Fatal(err)
	}
	open := runner.Start(t.Context(), key)
	open.SetRemoved([]string{"b2-free", "tg"})
	if err := open.DeleteAll(t.Context(), "b2-free"); err != nil {
		t.Fatal(err)
	}
	if err := open.DeleteAll(t.Context(), "tg"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sidecar.pool.deleted, []string{"b2-free", "tg"}) || open.Stores("content").Store("b2-free") != nil {
		t.Errorf("deleted %v", sidecar.pool.deleted)
	}
	if _, err := runner.Secrets.Read("tg", key.BackendKeys(BackendName("tg"))); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("the Telegram session: %v", err)
	}
	if _, err := runner.Secrets.Read("b2-free", key.BackendKeys(BackendName("b2-free"))); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("a token: %v", err)
	}
	if err := open.DeleteAll(t.Context(), "never-logged-in"); err == nil {
		t.Error("an account that never started was deleted from")
	}
	if !open.Removed("tg") || open.Removed("gdrive") {
		t.Error("Removed")
	}
	open.SetRemoved([]string{placement.Overflow, "b2-free", "tg"})
	if slices.ContainsFunc(open.Rooms(), func(room placement.Account) bool { return room.ID == placement.Overflow }) {
		t.Error("Telegram, removed, still takes pieces")
	}
}
