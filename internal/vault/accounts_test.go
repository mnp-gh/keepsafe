package vault

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/content"
	"obsignet/internal/files"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

type sidecarForTest struct {
	mu      sync.Mutex
	starts  int
	stopped int
	deleted []string
	broken  string
	stores  map[string]*storagetest.Named
	notes   map[string]string

	refusing string
}

func (*sidecarForTest) ValidID(id string) bool {
	return id == strings.ToLower(id) && !strings.Contains(id, " ")
}

func (*sidecarForTest) Check(_ context.Context, account accounts.Account) error {
	switch password := account.Options["password"]; {
	case password == "busy":
		return fmt.Errorf("rclone: operations/about: 429 Too Many Requests: %w", accounts.ErrTooManyTries)
	case !strings.HasPrefix(password, "app"):
		return errors.New("rclone: operations/about: 401 Unauthorized")
	}
	return nil
}

func (s *sidecarForTest) Start(context.Context, []accounts.Account) (accounts.Pool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	return poolForTest{s}, nil
}

type poolForTest struct{ sidecar *sidecarForTest }

func (p poolForTest) Store(account, name string) storage.Store {
	p.sidecar.mu.Lock()
	defer p.sidecar.mu.Unlock()
	if p.sidecar.stores == nil {
		p.sidecar.stores = map[string]*storagetest.Named{}
	}
	key := account + "/" + name
	if p.sidecar.stores[key] == nil {
		p.sidecar.stores[key] = &storagetest.Named{}
	}
	return refusable{p.sidecar.stores[key], p.sidecar, account}
}

type refusable struct {
	*storagetest.Named
	sidecar *sidecarForTest
	account string
}

func (r refusable) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	r.sidecar.mu.Lock()
	refused := r.sidecar.refusing == r.account
	r.sidecar.mu.Unlock()
	if refused {
		return "", errors.New(r.account + " refuses")
	}
	return r.Named.Put(ctx, name, data, size)
}

func (p poolForTest) Room(_ context.Context, account string, _ int64, _ bool) (int64, error) {
	p.sidecar.mu.Lock()
	defer p.sidecar.mu.Unlock()
	if account == p.sidecar.broken {
		return 0, errors.New("rclone: operations/about: 401 Unauthorized")
	}
	return 5 << 30, nil
}
func (p poolForTest) Options(context.Context, string) (map[string]string, error) { return nil, nil }
func (p poolForTest) Add(context.Context, accounts.Account) error                { return nil }
func (p poolForTest) Renew(context.Context, accounts.Account) error              { return nil }
func (p poolForTest) DeleteAll(_ context.Context, account string) error {
	p.sidecar.mu.Lock()
	defer p.sidecar.mu.Unlock()
	if account == "unreached" {
		return errors.New("rclone: operations/purge: dial tcp: i/o timeout")
	}
	p.sidecar.deleted = append(p.sidecar.deleted, account)
	return nil
}
func (p poolForTest) Left() map[string]error { return nil }
func (p poolForTest) Note(_ context.Context, account, name string, text []byte) error {
	p.sidecar.mu.Lock()
	defer p.sidecar.mu.Unlock()
	if p.sidecar.notes == nil {
		p.sidecar.notes = map[string]string{}
	}
	p.sidecar.notes[account+"/"+name] = string(text)
	return nil
}
func (p poolForTest) Names(_ context.Context, account string) ([]string, error) {
	p.sidecar.mu.Lock()
	defer p.sidecar.mu.Unlock()
	var names []string
	for key, store := range p.sidecar.stores {
		if on, name, _ := strings.Cut(key, "/"); on == account && len(store.Names()) > 0 {
			names = append(names, name)
		}
	}
	return names, nil
}
func (p poolForTest) Stop(context.Context) error {
	p.sidecar.mu.Lock()
	defer p.sidecar.mu.Unlock()
	p.sidecar.stopped++
	return nil
}

// The Storage Accounts start with the drive at Unlock, take part in its
// Content Stores, show in Status, and are dropped at Lock (#359).
func TestAccountsFollowUnlockAndLock(t *testing.T) {
	v := newVault(t)
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	sidecar := &sidecarForTest{}
	secrets := accounts.Secrets{DataDir: t.TempDir()}
	v.accountsRunner = &accounts.Runner{Listed: []config.Account{{ID: "gdrive", Type: "drive", Secrets: []string{"token"}, Journal: true}}, Secrets: secrets, Sidecar: sidecar}
	if err := secrets.Login("gdrive", []string{"token"}, v.master.BackendKeys(accounts.BackendName("gdrive")), io.Discard, func() (string, error) { return "t", nil }); err != nil {
		t.Fatal(err)
	}

	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ready", func() bool { return v.Status().Index == "ready" })
	eventually(t, "room read", func() bool {
		states := others(v.Status().Accounts)
		return len(states) == 1 && states[0].State == "ok" && states[0].Room == 5<<30
	})
	v.mu.Lock()
	inContent := v.current().drive.Content.Accounts.Store("gdrive") != nil
	v.mu.Unlock()
	if !inContent {
		t.Error("the account isn't among the drive's Content Stores")
	}

	v.Lock()
	eventually(t, "dropped at Lock", func() bool {
		sidecar.mu.Lock()
		defer sidecar.mu.Unlock()
		return sidecar.stopped == 1
	})
	if states := v.Status().Accounts; states != nil {
		t.Errorf("Locked, yet Status shows %+v", states)
	}
}

func withTwoAccounts(t *testing.T, v *testVault) (unlock func()) {
	backend := reopenedBackend{&storagetest.Backend{}, make(chan struct{}, 2)}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return backend }
	secrets := accounts.Secrets{DataDir: t.TempDir()}
	listed := []config.Account{
		{ID: "ja", Type: "drive", Secrets: []string{"token"}, Journal: true},
		{ID: "jb", Type: "b2", Secrets: []string{"key"}, Journal: true},
	}
	for _, account := range listed {
		if err := secrets.Login(account.ID, account.Secrets, v.master.BackendKeys(accounts.BackendName(account.ID)), io.Discard, func() (string, error) { return "t", nil }); err != nil {
			t.Fatal(err)
		}
	}
	v.accountsRunner = &accounts.Runner{Listed: listed, Secrets: secrets, Sidecar: &sidecarForTest{}}
	return func() {
		t.Helper()
		if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
			t.Fatal(err)
		}
		eventually(t, "ready", func() bool { return v.Status().Index == "ready" })
		eventually(t, "rooms read", func() bool {
			v.mu.Lock()
			defer v.mu.Unlock()
			return v.current().accounts != nil && len(slices.DeleteFunc(v.current().accounts.Rooms(), func(room placement.Account) bool { return room.ID == placement.Overflow })) == len(v.accountsRunner.Listed)
		})
	}
}

func TestCompartmentsOnTheAccounts(t *testing.T) {
	v := newVault(t)
	unlock := withTwoAccounts(t, v)
	unlock()
	b := v.browser(t)
	var created struct{ ID string }
	err := b.call(t, "POST", "/compartments", map[string]any{"name": "Wedding"}, func(r Request) ([]byte, error) {
		return v.CreateCompartment(t.Context(), r)
	}, &created)
	if err != nil {
		t.Fatal(err)
	}

	v.Lock()
	unlock()
	b = v.browser(t)
	var list struct{ Compartments []compartmentItem }
	if err := b.call(t, "POST", "/compartments/list", nil, func(r Request) ([]byte, error) { return v.ListCompartments(r) }, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Compartments) != 1 || list.Compartments[0].Name != "Wedding" || !list.Compartments[0].OnAccounts {
		t.Fatalf("list after another Unlock = %+v", list.Compartments)
	}
}

// The Owner sets how new files are kept (#362) to a scheme the accounts
// can hold, and only a Compartment to One copy.
func TestSettingTheScheme(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	o := v.browser(t)
	settings := func(b browser) settingsBody {
		t.Helper()
		var got settingsBody
		if err := b.call(t, "POST", "/settings", nil, func(r Request) ([]byte, error) { return v.Settings(r) }, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	set := func(b browser, scheme content.Scheme) error {
		return b.call(t, "PUT", "/settings", map[string]any{"scheme": scheme}, func(r Request) ([]byte, error) { return v.SetSettings(t.Context(), r) }, nil)
	}
	got := settings(o)
	if got.Scheme == nil || *got.Scheme != placement.Default || len(got.Offered) != 6 || got.Places != 3 || got.Asking != "always" {
		t.Fatalf("drive settings = %+v", got)
	}
	if err := set(o, content.Scheme{Data: 6, Parity: 2}); err != nil {
		t.Errorf("6+2 over two accounts and Telegram, pieces doubled = %v", err)
	}
	if err := set(o, placement.OneCopy); !errors.Is(err, ErrBadRequest) {
		t.Errorf("the drive set to One copy = %v", err)
	}
	if err := set(o, placement.Default); err != nil {
		t.Errorf("setting it as it is = %v", err)
	}

	convert := func(body map[string]any) error {
		return o.call(t, "PUT", "/settings", body, func(r Request) ([]byte, error) { return v.SetSettings(t.Context(), r) }, nil)
	}
	if err := convert(map[string]any{"convert": true}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("converting to no scheme = %v", err)
	}
	if err := convert(map[string]any{"scheme": placement.Default, "convert": true}); err != nil {
		t.Errorf("converting to the scheme as it is = %v", err)
	}
	if got := settings(o); !got.Convert || len(got.ConvertBytes) != len(got.Offered) {
		t.Errorf("converting: %+v", got)
	}
	if err := set(o, placement.Default); err != nil || settings(o).Convert {
		t.Errorf("stopping = %v, converting %v", err, settings(o).Convert)
	}

	id := shareWith(t, v, "Album", "guest@example.com")
	c, g := v.browser(t), v.browserAs(t, "guest@example.com")
	c.in, g.in = id, id
	if got := settings(c); !slices.Contains(got.Offered, placement.OneCopy) {
		t.Fatalf("Compartment offered %v", got.Offered)
	}
	if err := set(g, placement.OneCopy); !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest's change = %v", err)
	}
	urged := v.urged()
	if err := set(c, placement.OneCopy); err != nil {
		t.Fatal(err)
	}
	select {
	case <-urged:
	default:
		t.Error("no repair pass started at once (#607)")
	}
	if got := settings(c); *got.Scheme != placement.OneCopy || *settings(o).Scheme != placement.Default {
		t.Errorf("after: Compartment %v, drive %v", got.Scheme, settings(o).Scheme)
	}
}

// The Owner limits a Compartment to some accounts (#424), Telegram among
// them or not (#543); the drive can't be, and an unknown account is refused.
func TestChoosingACompartmentsAccounts(t *testing.T) {
	v := newVault(t)
	unlock := withTwoAccounts(t, v)
	unlock()
	o := v.browser(t)
	id := shareWith(t, v, "Album", "guest@example.com")
	c := v.browser(t)
	c.in = id
	settings := func(b browser) settingsBody {
		t.Helper()
		var got settingsBody
		if err := b.call(t, "POST", "/settings", nil, func(r Request) ([]byte, error) { return v.Settings(r) }, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	set := func(b browser, accounts []string) error {
		return b.call(t, "PUT", "/settings", map[string]any{"accounts": accounts}, func(r Request) ([]byte, error) { return v.SetSettings(t.Context(), r) }, nil)
	}
	if got := settings(c); got.Accounts == nil || len(*got.Accounts) != 0 || settings(o).Accounts != nil {
		t.Fatalf("every account at first: Compartment %v, drive %v", got.Accounts, settings(o).Accounts)
	}
	if err := set(o, []string{"ja"}); !errors.Is(err, ErrRefused) {
		t.Errorf("the drive limited = %v", err)
	}
	if err := set(c, []string{"nowhere"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account = %v", err)
	}
	if err := set(c, []string{placement.Overflow}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("only Telegram, which can't hold its Journal = %v", err)
	}
	if err := set(c, []string{"jb", placement.Overflow}); err != nil {
		t.Fatal(err)
	}
	got := settings(c)
	if got.Accounts == nil || !slices.Equal(*got.Accounts, []string{placement.Overflow, "jb"}) {
		t.Errorf("after: %+v", got)
	}
	eventually(t, "its Journal on jb and Telegram", func() bool { return slices.Equal(v.space(id).JournalOn(), []string{"jb", ""}) })
	v.Lock()
	unlock()
	eventually(t, "found where its Journal moved", func() bool {
		each := v.space(id)
		return each != nil && slices.Equal(each.JournalOn(), []string{"jb", ""})
	})
	c = v.browser(t)
	c.in = id
	if err := set(c, []string{"jb"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "its Journal on jb alone (#646)", func() bool { return slices.Equal(v.space(id).JournalOn(), []string{"jb"}) })
	v.Lock()
	unlock()
	eventually(t, "found on jb alone", func() bool {
		each := v.space(id)
		return each != nil && slices.Equal(each.JournalOn(), []string{"jb"})
	})
	c = v.browser(t)
	c.in = id
	if err := set(c, []string{}); err != nil || len(*settings(c).Accounts) != 0 {
		t.Errorf("every account again: %v", err)
	}
	eventually(t, "its Journal on two accounts again", func() bool {
		on := v.space(id).JournalOn()
		return len(on) == 2 && !slices.Contains(on, "")
	})
	rule := func(where string) error {
		return c.call(t, "PUT", "/settings", map[string]any{"where": where}, func(r Request) ([]byte, error) { return v.SetSettings(t.Context(), r) }, nil)
	}
	if settings(c).Where != journal.WhereOrder {
		t.Errorf("the rule at first: %q", settings(c).Where)
	}
	if err := rule("somewhere"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("an unknown rule = %v", err)
	}
	if err := set(c, []string{"jb", placement.Overflow}); err != nil {
		t.Fatal(err)
	}
	if err := rule(journal.WhereSpread); err != nil {
		t.Fatal(err)
	}
	if got := settings(c); got.Where != journal.WhereSpread || !slices.Equal(*got.Accounts, []string{placement.Overflow, "jb"}) {
		t.Errorf("after spreading: %+v", got)
	}
	if err := set(c, []string{}); err != nil || settings(c).Where != journal.WhereSpread {
		t.Errorf("accounts changed the rule: %v", err)
	}
}

// The Owner keeps one copy of new files in a folder (#362), shown in the
// listing; a Guest may not.
func TestFoldersKeepOneCopy(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	o := v.browser(t)
	id := o.mkdir(t, "root", "Scans")
	set := func(b browser, on bool) error {
		return b.call(t, "PUT", "/entries/"+id+"/one-copy", map[string]any{"one_copy": on}, func(r Request) ([]byte, error) { return v.SetOneCopy(t.Context(), r, id) }, nil)
	}
	if o.listed(t, id).OneCopy {
		t.Fatal("one copy before it was chosen")
	}
	urged := v.urged()
	if err := set(o, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-urged:
	default:
		t.Error("no repair pass started at once (#627)")
	}
	if listed := o.listed(t, id); !listed.OneCopy || listed.OneCopyWhere != journal.WhereOrder || listed.OneCopyOn != nil {
		t.Errorf("listed %+v", listed)
	}
	where := func(rule string, accounts ...string) error {
		body := map[string]any{"accounts": accounts, "where": rule}
		return o.call(t, "PUT", "/entries/"+id+"/one-copy-where", body, func(r Request) ([]byte, error) { return v.SetOneCopyWhere(t.Context(), r, id) }, nil)
	}
	for _, c := range []struct {
		rule     string
		accounts []string
		want     error
	}{
		{"somewhere", nil, ErrBadRequest},
		{journal.WhereOrder, []string{"ja", "ja"}, ErrBadRequest},
		{journal.WhereOrder, []string{"nowhere"}, ErrNotFound},
	} {
		if err := where(c.rule, c.accounts...); !errors.Is(err, c.want) {
			t.Errorf("%s %q: %v, want %v", c.rule, c.accounts, err, c.want)
		}
	}
	if err := where(journal.WhereSpread, "jb", placement.Overflow); err != nil {
		t.Fatal(err)
	}
	if listed := o.listed(t, id); listed.OneCopyWhere != journal.WhereSpread || !slices.Equal(listed.OneCopyOn, []string{placement.Overflow, "jb"}) {
		t.Errorf("after ticking: %+v", listed)
	}
	coded := o.mkdir(t, "root", "Docs")
	body := map[string]any{"accounts": []string{"jb"}, "where": journal.WhereOrder}
	err := o.call(t, "PUT", "/entries/"+coded+"/one-copy-where", body, func(r Request) ([]byte, error) { return v.SetOneCopyWhere(t.Context(), r, coded) }, nil)
	if !errors.Is(err, ErrRefused) {
		t.Errorf("fewer ticked than a coded folder's pieces = %v", err)
	}
	body = map[string]any{"accounts": []string{}, "where": journal.WhereSpread}
	if err := o.call(t, "PUT", "/entries/"+coded+"/one-copy-where", body, func(r Request) ([]byte, error) { return v.SetOneCopyWhere(t.Context(), r, coded) }, nil); err != nil {
		t.Fatal(err)
	}
	if listed := o.listed(t, coded); listed.OneCopy || listed.OneCopyWhere != journal.WhereSpread {
		t.Errorf("a coded folder spreading evenly (#664): %+v", listed)
	}

	album := shareWith(t, v, "Album", "guest@example.com")
	g := v.browserAs(t, "guest@example.com")
	g.in = album
	inside := g.mkdir(t, "root", "Theirs")
	err = g.call(t, "PUT", "/entries/"+inside+"/one-copy", map[string]any{"one_copy": true}, func(r Request) ([]byte, error) { return v.SetOneCopy(t.Context(), r, inside) }, nil)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest's change = %v", err)
	}
}

// The repair pass runs soon after the accounts start, and Status carries
// what it left less protected (#362).
func TestTheRepairPassRunsOnceAccountsStart(t *testing.T) {
	v := newVault(t)
	v.repairSettle = 10 * time.Millisecond
	if v.Status().LessProtected != nil {
		t.Fatal("a count before any pass")
	}
	withTwoAccounts(t, v)()
	eventually(t, "a pass", func() bool { return v.Status().LessProtected != nil })
	if got := *v.Status().LessProtected; got != 0 {
		t.Errorf("%d less protected on an empty drive", got)
	}
}

// The Owner drains an ordinary account and, once it is empty, removes it
// for good from the drive; Obsignet's data on it and its sealed secrets are
// deleted (#545). A Journal Account is refused until a third is marked
// journal (#363).
func TestRemovingAnAccount(t *testing.T) {
	v := newVault(t)
	unlock := withTwoAccounts(t, v)
	runner := v.accountsRunner
	runner.Listed = append(runner.Listed, config.Account{ID: "plain", Type: "koofr", Secrets: []string{"password"}}, config.Account{ID: "unreached", Type: "koofr", Secrets: []string{"password"}}, config.Account{ID: "broken", Type: "koofr", Secrets: []string{"password"}})
	for _, id := range []string{"plain", "unreached", "broken"} {
		if err := runner.Secrets.Login(id, []string{"password"}, v.master.BackendKeys(accounts.BackendName(id)), io.Discard, func() (string, error) { return "p", nil }); err != nil {
			t.Fatal(err)
		}
	}
	v.repairSettle = 10 * time.Millisecond
	unlock()
	b := v.browser(t)
	var answer removal
	remove := func(account string) error {
		answer = removal{}
		return b.call(t, "POST", "/accounts/"+account+"/remove", nil, func(r Request) ([]byte, error) { return v.RemoveAccount(t.Context(), r, account) }, &answer)
	}
	if err := remove("ja"); !errors.Is(err, ErrJournalAccount) {
		t.Errorf("a Journal Account: %v", err)
	}
	if err := remove("nowhere"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account: %v", err)
	}
	if err := remove("plain"); !errors.Is(err, ErrAccountHeld) {
		t.Fatalf("not drained: %v", err)
	}
	for _, id := range []string{"plain", "unreached"} {
		if err := b.call(t, "PUT", "/accounts/"+id+"/draining", map[string]bool{"draining": true}, func(r Request) ([]byte, error) { return v.SetDraining(t.Context(), r, id) }, nil); err != nil {
			t.Fatal(err)
		}
	}
	if state := others(v.Status().Accounts)[2]; !state.Draining {
		t.Errorf("drained from the drive: %+v", state)
	}
	eventually(t, "counted", func() bool { return v.Status().LessProtected != nil && !v.Status().Counting })
	if err := remove("plain"); err != nil || answer.Unreached {
		t.Fatal(err, answer)
	}
	if _, err := runner.Secrets.Read("plain", v.master.BackendKeys(accounts.BackendName("plain"))); !errors.Is(err, accounts.ErrNotLoggedIn) {
		t.Errorf("its secrets: %v", err)
	}
	sidecar := runner.Sidecar.(*sidecarForTest)
	sidecar.mu.Lock()
	deleted := slices.Clone(sidecar.deleted)
	sidecar.mu.Unlock()
	if !slices.Equal(deleted, []string{"plain"}) {
		t.Errorf("deleted from %v", deleted)
	}
	if err := remove("plain"); err != nil {
		t.Errorf("removing it again: %v", err)
	}
	if err := remove("unreached"); err != nil || !answer.Unreached {
		t.Errorf("an account that can't be reached: %v, %+v", err, answer)
	}
	sidecar.mu.Lock()
	sidecar.broken = "broken"
	sidecar.mu.Unlock()
	v.mu.Lock()
	open := v.current().accounts
	v.mu.Unlock()
	open.Refresh(t.Context())
	removeTyping := func(account, name string) error {
		answer = removal{}
		return b.call(t, "POST", "/accounts/"+account+"/remove", map[string]string{"name": name}, func(r Request) ([]byte, error) { return v.RemoveAccount(t.Context(), r, account) }, &answer)
	}
	if err := removeTyping("broken", "brokn"); !errors.Is(err, ErrConflict) {
		t.Errorf("a failing account, its name mistyped: %v", err)
	}
	if err := removeTyping("broken", "Broken"); err != nil || !answer.Unreached {
		t.Errorf("a failing account, not drained: %v, %+v", err, answer)
	}
	if _, err := runner.Secrets.Read("broken", v.master.BackendKeys(accounts.BackendName("broken"))); !errors.Is(err, accounts.ErrNotLoggedIn) {
		t.Errorf("a failing account's secrets: %v", err)
	}
	states := others(v.Status().Accounts)
	if !states[2].Removed || states[0].Removed {
		t.Errorf("states %+v", states)
	}
	v.mu.Lock()
	rooms, removed := v.current().accounts.Rooms(), v.current().files.Removed()
	v.mu.Unlock()
	if len(rooms) != 3 || !slices.Equal(removed, []string{"broken", "plain", "unreached"}) || states[2].State != "ok" {
		t.Errorf("rooms %+v, removed %v", rooms, removed)
	}
}

// The Owner adds a Google Drive account from the browser: Google signs in,
// its redirect trades the code for a token, and the account is used at
// once, by the drive's Content Stores too (#431).
func TestAddingGoogleDrive(t *testing.T) {
	var gotForm url.Values
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/about" {
			if auth := r.Header.Get("Authorization"); auth != "Bearer at" && auth != "Bearer refreshed" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Write([]byte(`{"user":{"emailAddress":"me@example.com"}}`))
			return
		}
		r.ParseForm()
		if r.PostForm.Get("grant_type") == "refresh_token" && r.PostForm.Get("refresh_token") == "rt" {
			w.Write([]byte(`{"access_token":"refreshed","expires_in":3600}`))
			return
		}
		gotForm = r.PostForm
		if r.PostForm.Get("code") != "good" {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Write([]byte(`{"access_token":"at","refresh_token":"rt","expires_in":3600,"token_type":"Bearer"}`))
	}))
	defer google.Close()
	v := newVault(t)
	backend := &storagetest.Backend{}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return backend }
	sidecar := &sidecarForTest{}
	v.accountsRunner = &accounts.Runner{Secrets: accounts.Secrets{DataDir: t.TempDir()}, Sidecar: sidecar}
	v.google = &GoogleClient{ID: "cid", Secret: "csecret", AuthURL: "https://google.test/auth", TokenURL: google.URL, AboutURL: google.URL + "/about"}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ready", func() bool { return v.Status().Index == "ready" })
	if !slices.Equal(v.Status().AddTypes, []string{"drive", "koofr"}) || len(v.Status().Accounts) != 1 {
		t.Fatalf("status %+v", v.Status())
	}
	b := v.browser(t)
	start := func(id, redirect string) (googleAnswer, error) {
		var answer googleAnswer
		err := b.call(t, "POST", "/accounts/google", map[string]string{"id": id, "redirect": redirect}, func(r Request) ([]byte, error) { return v.StartGoogle(r) }, &answer)
		return answer, err
	}
	if _, err := start("Bad ID", "https://gw.example/oauth/google"); !errors.Is(err, ErrAccountID) {
		t.Errorf("a bad ID: %v", err)
	}
	if _, err := start("gdrive-1", "https://evil.example/elsewhere"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("a redirect elsewhere: %v", err)
	}
	answer, err := start("gdrive-1", "https://gw.example/oauth/google")
	if err != nil {
		t.Fatal(err)
	}
	signIn, _ := url.Parse(answer.URL)
	state := signIn.Query().Get("state")
	if signIn.Host != "google.test" || signIn.Query().Get("client_id") != "cid" || signIn.Query().Get("access_type") != "offline" || state == "" {
		t.Fatalf("sign-in URL %s", answer.URL)
	}
	if _, err := v.FinishGoogle(t.Context(), state, "bad"); err == nil {
		t.Error("a code Google refused added the account")
	}
	answer, _ = start("gdrive-1", "https://gw.example/oauth/google")
	signIn, _ = url.Parse(answer.URL)
	state = signIn.Query().Get("state")
	id, err := v.FinishGoogle(t.Context(), state, "good")
	if err != nil || id != "gdrive-1" {
		t.Fatalf("FinishGoogle = %q, %v", id, err)
	}
	if gotForm.Get("redirect_uri") != "https://gw.example/oauth/google" || gotForm.Get("client_secret") != "csecret" {
		t.Errorf("the token request: %v", gotForm)
	}
	if _, err := v.FinishGoogle(t.Context(), state, "good"); err == nil {
		t.Error("a state was used twice")
	}
	eventually(t, "the account ok", func() bool {
		states := others(v.Status().Accounts)
		return len(states) == 1 && states[0].State == "ok" && states[0].Journal
	})
	v.mu.Lock()
	inContent := v.current().drive.Content.Accounts.Store("gdrive-1") != nil
	placing := v.current().files.Placing()
	v.mu.Unlock()
	if !inContent || !placing {
		t.Errorf("not used at once: in the Content Stores %v, placing %v", inContent, placing)
	}
	if _, err := start("gdrive-1", "https://gw.example/oauth/google"); !errors.Is(err, ErrAccountTaken) {
		t.Errorf("the same ID again: %v", err)
	}

	eventually(t, "its Google account known", func() bool { return others(v.Status().Accounts)[0].Email == "me@example.com" })
	sidecar.mu.Lock()
	note := sidecar.notes["gdrive-1/obsignet-account.txt"]
	sidecar.mu.Unlock()
	if !strings.Contains(note, "obsignet-account: gdrive-1") || !strings.Contains(note, "me@example.com") {
		t.Errorf("the note %q", note)
	}
	answer, _ = start("gdrive-2", "https://gw.example/oauth/google")
	signIn, _ = url.Parse(answer.URL)
	if _, err := v.FinishGoogle(t.Context(), signIn.Query().Get("state"), "good"); err == nil || !strings.Contains(err.Error(), "me@example.com is already added as gdrive-1") {
		t.Errorf("the same Google account again: %v", err)
	}
	if len(v.Status().Accounts) != 2 {
		t.Errorf("the same Google account was added: %+v", v.Status().Accounts)
	}
	if email, err := v.googleEmail(t.Context(), `{"access_token":"old","refresh_token":"rt","expiry":"1970-01-02T00:00:00Z"}`); err != nil || email != "me@example.com" {
		t.Errorf("an expired token: %q, %v", email, err)
	}
}

func others(states []accounts.State) []accounts.State {
	return slices.DeleteFunc(slices.Clone(states), func(state accounts.State) bool { return state.ID == placement.Overflow })
}

// Telegram is listed, an account with unlimited room (#438), and last
// until the Owner orders the accounts (#543).
func TestTelegramIsListed(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	states := v.Status().Accounts
	if len(states) != 3 || states[2].ID != placement.Overflow || states[2].Room != placement.Unlimited || states[2].State != "ok" {
		t.Errorf("accounts %+v", states)
	}
}

// The Owner orders the accounts from More: the drive's Journal keeps the
// order across Unlocks, new pieces go to the highest, and More lists them
// in it (#543).
func TestOrderingTheAccounts(t *testing.T) {
	v := newVault(t)
	unlock := withTwoAccounts(t, v)
	unlock()
	order := func(accounts ...string) error {
		return v.browser(t).call(t, "PUT", "/accounts/order", map[string][]string{"accounts": accounts}, func(r Request) ([]byte, error) { return v.SetAccountOrder(t.Context(), r) }, nil)
	}
	if err := order("jb", "jb"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("an account twice: %v", err)
	}
	if err := order("nowhere"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account: %v", err)
	}
	if err := order(placement.Overflow, "jb", "ja"); err != nil {
		t.Fatal(err)
	}
	ids := func() (listed, rooms []string) {
		for _, state := range v.Status().Accounts {
			listed = append(listed, state.ID)
		}
		v.mu.Lock()
		defer v.mu.Unlock()
		for _, room := range v.current().accounts.Rooms() {
			rooms = append(rooms, room.ID)
		}
		return listed, rooms
	}
	want := []string{placement.Overflow, "jb", "ja"}
	if listed, rooms := ids(); !slices.Equal(listed, want) || !slices.Equal(rooms, want) {
		t.Errorf("listed %q, rooms %q", listed, rooms)
	}
	v.Lock()
	unlock()
	if listed, rooms := ids(); !slices.Equal(listed, want) || !slices.Equal(rooms, want) {
		t.Errorf("after the next Unlock: listed %q, rooms %q", listed, rooms)
	}
}

// Moving now lists each movement (#445, #574): the drive's Journal still
// on Telegram, and what each space has left to move, with "working" and
// its own speed on each moved within the last minute (#605), and the
// accounts slowed down now.
func TestMovingSaysWhatIsLeft(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	now := time.Now()
	v.mu.Lock()
	u := v.current()
	on := slices.Clone(u.journalOn)
	gone := u.movements(nil, now)
	u.journalOn = nil
	u.repaired = map[string]files.Report{"": {Left: map[files.Movement]files.Left{
		files.Onto:  {From: []string{""}, Versions: 2, Bytes: 20},
		files.Drain: {From: []string{"jb"}, Versions: 1, Bytes: 10},
	}}}
	u.moves = map[moveKey][]sample{
		{"", files.Drain}: {{now.Add(-3 * time.Second), now.Add(-2 * time.Second), 30 << 20}, {now.Add(-2 * time.Second), now.Add(-time.Second), 30 << 20}},
		{"", files.Onto}:  {{now.Add(-50 * time.Second), now.Add(-40 * time.Second), 1 << 20}},
	}
	left := u.movements(map[string]storage.Waits{"jb": {Count: 1, Last: time.Minute, At: now.Add(-time.Second)}, "ja": {Count: 1, Last: time.Second, At: now.Add(-time.Minute)}}, now)
	v.mu.Unlock()
	if len(on) != 2 || len(gone) != 0 {
		t.Errorf("all moved: Journal on %v, moving %+v", on, gone)
	}
	if len(left) != 3 || left[0].Kind != journalMove || left[1].Kind != files.Drain || left[2].Kind != files.Onto {
		t.Fatalf("moving %+v", left)
	}
	drain, onto := left[1], left[2]
	if drain.Files != 1 || drain.Bytes != 10 || !drain.Working || drain.Speed != 20<<20 || !slices.Equal(drain.Waiting, []string{"jb"}) || len(drain.To) == 0 {
		t.Errorf("draining %+v", drain)
	}
	if onto.Files != 2 || !onto.Working || onto.Speed != (1<<20)/50 || !slices.Equal(onto.Waiting, []string{"jb"}) {
		t.Errorf("onto the accounts %+v", onto)
	}
}

// A movement is working for as long as a Chunk of it is being moved, however
// long that takes, and what is left is as last told (#617).
func TestMovingWhileAChunkIsInProgress(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	onto := func() Movement {
		v.mu.Lock()
		defer v.mu.Unlock()
		list := v.current().movements(nil, time.Now())
		if len(list) != 1 {
			t.Fatalf("moving %+v", list)
		}
		return list[0]
	}
	v.setRepaired("", &files.Report{Versions: 3, Left: map[files.Movement]files.Left{files.Onto: {From: []string{""}, Versions: 2, Bytes: 20}}})
	if onto().Working {
		t.Error("working before it began")
	}
	done := v.moving("", files.Onto)
	if each := onto(); !each.Working || each.Speed != 0 {
		t.Errorf("in progress: %+v", each)
	}
	v.setLeft("", map[files.Movement]files.Left{files.Onto: {From: []string{""}, Versions: 1, Bytes: 10}})
	done()
	if each := onto(); each.Working || each.Files != 1 || each.Bytes != 10 {
		t.Errorf("after: %+v", each)
	}
	v.setLeft("gone", nil)
	if _, ok := v.current().repaired["gone"]; ok {
		t.Error("left told for a space with no report made one")
	}
}

// Moving now says why a movement is stuck: what the last pass found, or
// why the pass itself failed (#603).
func TestMovingSaysWhyItIsStuck(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	v.mu.Lock()
	u := v.current()
	u.repaired = map[string]files.Report{"": {
		Left:  map[files.Movement]files.Left{files.Onto: {From: []string{""}, Versions: 2, Bytes: 20}, files.Drain: {From: []string{"jb"}, Versions: 1, Bytes: 10}},
		Stuck: map[files.Movement]string{files.Onto: "no room"},
	}}
	found := u.movements(nil, time.Now())
	v.mu.Unlock()
	v.setPassFailed("", errors.New("listing failed"))
	v.mu.Lock()
	failed := u.movements(nil, time.Now())
	v.mu.Unlock()
	v.setPassFailed("", nil)
	v.mu.Lock()
	again := u.movements(nil, time.Now())
	v.mu.Unlock()
	if len(found) != 2 || found[0].Stuck != "" || found[1].Stuck != "no room" {
		t.Errorf("as the pass found: %+v", found)
	}
	if len(failed) != 2 || failed[0].Stuck != "listing failed" || failed[1].Stuck != "listing failed" {
		t.Errorf("the pass failed: %+v", failed)
	}
	if len(again) != 2 || again[1].Stuck != "no room" {
		t.Errorf("after a pass that didn't fail: %+v", again)
	}
}

// The repair pass moves while files are being opened, so a tab making
// thumbnails all night doesn't hold it back (#603).
func TestRepairMovesWhileFilesAreOpened(t *testing.T) {
	v := newVault(t)
	v.repairSettle = 10 * time.Millisecond
	withTwoAccounts(t, v)()
	eventually(t, "the first pass", func() bool { return v.Status().LessProtected != nil })
	opened := v.storeFile(t, "g", "a file the tab keeps opening")
	id, _ := v.openSession(t)
	ctx, stop := context.WithCancel(t.Context())
	opening, first := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(opening)
		signalled := false
		for ctx.Err() == nil {
			_, err := v.Download(ctx, DownloadRequest{Session: id, Email: owner, Entry: "g", Version: opened.ID, Path: "/entries/g/versions/" + opened.ID, Range: Range{Start: 0, End: 1}, Background: true})
			if err == nil && !signalled {
				close(first)
				signalled = true
			}
			time.Sleep(time.Millisecond)
		}
	}()
	defer func() { stop(); <-opening }()
	<-first
	v.storeFile(t, "f", "an old file, kept whole on Telegram")
	v.urge()
	eventually(t, "the old file moved", func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		entry, _ := v.current().drive.Index.Entry("f")
		return entry.Versions[0].Chunks[0].Placed()
	})
}

// Draining an account starts a repair pass at once, not after the settle
// the passes that list every account wait (#574).
func TestDrainingMovesAtOnce(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	counted := func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		_, counted := v.current().repaired[""]
		return counted
	}
	if counted() {
		t.Fatal("a pass ran before the settle")
	}
	b := v.browser(t)
	if err := b.call(t, "PUT", "/accounts/jb/draining", map[string]bool{"draining": true}, func(r Request) ([]byte, error) { return v.SetDraining(t.Context(), r, "jb") }, nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a pass after draining", counted)
}

// A limit set from More is kept in the drive's Journal and cuts the
// account's room to what it leaves; 0 takes it off (#443).
func TestLimitingAnAccount(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	b := v.browser(t)
	limit := func(account string, bytes int64) error {
		return b.call(t, "PUT", "/accounts/"+account+"/limit", map[string]int64{"bytes": bytes}, func(r Request) ([]byte, error) { return v.SetLimit(t.Context(), r, account) }, nil)
	}
	if err := limit("nowhere", 1<<30); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account: %v", err)
	}
	if err := limit("ja", -1); !errors.Is(err, ErrBadRequest) {
		t.Errorf("below 0: %v", err)
	}
	if err := limit("ja", 1<<30); err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	states, limits := v.current().accounts.States(), v.current().files.Limits()
	v.current().accounts.SetUsed(map[string]int64{"ja": 1 << 30})
	rooms := v.current().accounts.Rooms()
	v.mu.Unlock()
	if states[0].Limit != 1<<30 || states[0].Room != 1<<30 || limits["ja"] != 1<<30 {
		t.Errorf("states %+v, limits %v", states, limits)
	}
	if len(rooms) != 2 || rooms[0].ID != "jb" || rooms[1].ID != "" {
		t.Errorf("ja at its limit still takes pieces: %+v", rooms)
	}
	if err := limit("ja", 0); err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	rooms, limits = v.current().accounts.Rooms(), v.current().files.Limits()
	v.mu.Unlock()
	if len(rooms) != 3 || len(limits) != 0 {
		t.Errorf("no limit: rooms %+v, limits %v", rooms, limits)
	}
}

func telegramState(v *testVault) accounts.State {
	for _, state := range v.Status().Accounts {
		if state.ID == placement.Overflow {
			return state
		}
	}
	return accounts.State{}
}

func telegramTakes(v *testVault) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.ContainsFunc(v.current().accounts.Rooms(), func(room placement.Account) bool { return room.ID == placement.Overflow })
}

// Telegram can have a limit too (#451): its room in the status is what the
// limit leaves, and at it Telegram takes nothing.
func TestLimitingTelegram(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	b := v.browser(t)
	if err := b.call(t, "PUT", "/backend/limit", map[string]int64{"bytes": 1 << 30}, func(r Request) ([]byte, error) { return v.SetLimit(t.Context(), r, "") }, nil); err != nil {
		t.Fatal(err)
	}
	if telegram := telegramState(v); telegram.Limit != 1<<30 || telegram.Room != 1<<30 {
		t.Errorf("Telegram %+v", telegram)
	}
	v.mu.Lock()
	v.current().accounts.SetUsed(map[string]int64{"": 1 << 30})
	v.mu.Unlock()
	if telegramTakes(v) {
		t.Error("Telegram at its limit still takes objects")
	}
}

// Storage figures show only once the drive and every Compartment on the
// accounts have been counted, so a part never passes for the whole (#461).
func TestStorageFiguresWaitForEverySpace(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	id := shareWith(t, v, "Album", "guest@example.com")
	eventually(t, "the Compartment on the accounts", func() bool {
		each := v.space(id)
		return each != nil && each.files.Placing()
	})
	v.setRepaired("", &files.Report{Held: map[string]int64{"ja": 30}, Bytes: 20})
	if got := v.Status(); got.Held != nil || got.LessProtected != nil || !got.Counting {
		t.Fatalf("before the Compartment was counted: %+v, counting %v", got.Held, got.Counting)
	}
	v.setRepaired(id, &files.Report{Held: map[string]int64{"ja": 3}, Bytes: 2})
	if got := v.Status(); got.Held["ja"] != 33 || got.Bytes != 22 || got.LessProtected == nil || got.Counting {
		t.Fatalf("figures %+v, %d bytes", got.Held, got.Bytes)
	}
}

// A Compartment lists what each account holds of it to the Owner, as the
// repair pass last counted, and nothing before it has or to a Guest (#575).
func TestACompartmentShowsWhereItIsStored(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	id := shareWith(t, v, "Album", "guest@example.com")
	held := func(b browser) map[string]int64 {
		t.Helper()
		var list struct{ Compartments []compartmentItem }
		if err := b.call(t, "POST", "/compartments/list", nil, func(r Request) ([]byte, error) { return v.ListCompartments(r) }, &list); err != nil {
			t.Fatal(err)
		}
		return list.Compartments[0].Held
	}
	owner, guest := v.browser(t), v.browserAs(t, "guest@example.com")
	if got := held(owner); got != nil {
		t.Errorf("before the repair pass: %v", got)
	}
	v.setRepaired(id, &files.Report{Held: map[string]int64{"ja": 3, "jb": 2}})
	if got := held(owner); got["ja"] != 3 || got["jb"] != 2 {
		t.Errorf("the Owner's %v", got)
	}
	if got := held(guest); got != nil {
		t.Errorf("a Guest's %v", got)
	}
}

// An account, Telegram too, can show as a name of the Owner's; the drive's
// Journal keeps it, so it is there after the next Unlock, and "" shows the
// ID again (#457).
func TestNamingAnAccount(t *testing.T) {
	v := newVault(t)
	unlock := withTwoAccounts(t, v)
	unlock()
	b := v.browser(t)
	name := func(account, name string) error {
		return b.call(t, "PUT", "/accounts/"+account+"/name", map[string]string{"name": name}, func(r Request) ([]byte, error) { return v.SetAccountName(t.Context(), r, account) }, nil)
	}
	if err := name("nowhere", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account: %v", err)
	}
	if err := name("ja", strings.Repeat("x", maxAccountName+1)); !errors.Is(err, ErrBadRequest) {
		t.Errorf("too long: %v", err)
	}
	if err := name("ja", "  Photos drive "); err != nil {
		t.Fatal(err)
	}
	if err := b.call(t, "PUT", "/backend/name", map[string]string{"name": "Saved Messages"}, func(r Request) ([]byte, error) { return v.SetAccountName(t.Context(), r, "") }, nil); err != nil {
		t.Fatal(err)
	}
	named := func() map[string]string {
		names := map[string]string{}
		for _, account := range v.Status().Accounts {
			names[account.ID] = account.Name
		}
		return names
	}
	if got := named(); got["ja"] != "Photos drive" || got[""] != "Saved Messages" || got["jb"] != "" {
		t.Errorf("names %v", got)
	}
	v.Lock()
	unlock()
	if got := named(); got["ja"] != "Photos drive" {
		t.Errorf("after the next Unlock: %v", got)
	}
	b = v.browser(t)
	if err := name("ja", ""); err != nil {
		t.Fatal(err)
	}
	if got := named(); got["ja"] != "" {
		t.Errorf("cleared: %v", got)
	}
}

// Telegram can be drained from its sheet (#438): the drive's Journal keeps
// it across Unlocks, draining it takes nothing new, and it can be undone.
func TestDrainingTelegram(t *testing.T) {
	v := newVault(t)
	unlock := withTwoAccounts(t, v)
	unlock()
	drain := func(on bool) error {
		return v.browser(t).call(t, "PUT", "/backend/draining", map[string]bool{"draining": on}, func(r Request) ([]byte, error) { return v.SetDraining(t.Context(), r, "") }, nil)
	}
	if err := drain(true); err != nil {
		t.Fatal(err)
	}
	if telegram := telegramState(v); !telegram.Draining || telegramTakes(v) {
		t.Errorf("draining: %+v, takes new objects %v", telegram, telegramTakes(v))
	}
	v.Lock()
	unlock()
	if telegram := telegramState(v); !telegram.Draining {
		t.Errorf("after the next Unlock: %+v", telegram)
	}
	if err := drain(false); err != nil {
		t.Fatal(err)
	}
	if telegram := telegramState(v); telegram.Draining || !telegramTakes(v) {
		t.Errorf("stopped: %+v", telegram)
	}
}

// The archive account is chosen from the drive (#546): any listed account
// but a Journal Account, Telegram too. The drive's Journal keeps it across
// Unlocks, it takes nothing new, and null leaves the drive with none.
func TestChoosingTheArchiveAccount(t *testing.T) {
	v := newVault(t)
	unlock := withTwoAccounts(t, v)
	unlock()
	archive := func(account *string) error {
		return v.browser(t).call(t, "PUT", "/archive", map[string]*string{"account": account}, func(r Request) ([]byte, error) { return v.SetArchive(t.Context(), r) }, nil)
	}
	nowhere, journalAccount, telegram := "nowhere", "ja", ""
	if err := archive(&nowhere); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account: %v", err)
	}
	if err := archive(&journalAccount); !errors.Is(err, ErrRefused) {
		t.Errorf("a Journal Account: %v", err)
	}
	if err := archive(&telegram); err != nil {
		t.Fatal(err)
	}
	if got := telegramState(v); !got.Archive || got.Draining || telegramTakes(v) {
		t.Errorf("Telegram as the archive: %+v, takes new objects %v", got, telegramTakes(v))
	}
	v.Lock()
	unlock()
	if got := telegramState(v); !got.Archive {
		t.Errorf("after the next Unlock: %+v", got)
	}
	if err := archive(nil); err != nil {
		t.Fatal(err)
	}
	if got := telegramState(v); got.Archive || !telegramTakes(v) {
		t.Errorf("none chosen: %+v", got)
	}
}

// After a failed pass the next comes soon, asking for a listing; while a
// pass moves and something is left the next comes soon without one; a pass
// that moves nothing of what is left tries again after 5 min, backing off
// to 1 h; once nothing is left it waits for the daily pass (#538, #605).
func TestWhichRepairPassComesNext(t *testing.T) {
	v := newVault(t)
	left := map[files.Movement]files.Left{files.Onto: {Versions: 10}}
	for name, c := range map[string]struct {
		report    files.Report
		moved     int
		err       error
		idle      int
		next      time.Duration
		list      bool
		idleAfter int
	}{
		"failed":             {err: errors.New("unreachable"), idle: 2, next: v.repairSettle, list: true, idleAfter: 2},
		"still moving":       {report: files.Report{Left: left}, moved: 3, idle: 2, next: v.repairSettle},
		"moved the last":     {moved: 3, idle: 1, next: repairEvery, list: true},
		"nothing moved":      {report: files.Report{Left: left}, next: 5 * time.Minute, idleAfter: 1},
		"nothing moved, 2nd": {report: files.Report{Left: left}, idle: 1, next: 10 * time.Minute, idleAfter: 2},
		"nothing moved, 5th": {report: files.Report{Left: left}, idle: 4, next: time.Hour, idleAfter: 5},
		"nothing for long":   {report: files.Report{Left: left}, idle: 60, next: time.Hour, idleAfter: 61},
	} {
		next, list, idleAfter := v.nextRepair(c.report, c.moved, c.err, c.idle)
		if next != c.next || list != c.list || idleAfter != c.idleAfter {
			t.Errorf("%s: next in %v, list %v, idle %d", name, next, list, idleAfter)
		}
	}
}

// A pass that would list every account lists at most once an hour: at
// Unlock, then only once an hour has gone by since the last (#605).
func TestListingEveryAccountAtMostHourly(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		want     bool
		listedAt time.Time
		list     bool
	}{
		"at Unlock":        {want: true, list: true},
		"just listed":      {want: true, listedAt: now.Add(-time.Minute)},
		"an hour ago":      {want: true, listedAt: now.Add(-time.Hour), list: true},
		"only moving":      {listedAt: now.Add(-2 * time.Hour)},
		"only moving, new": {},
	} {
		if got := listNow(c.want, c.listedAt, now); got != c.list {
			t.Errorf("%s: list %v", name, got)
		}
	}
}

// The Owner tries an account again at once from the drive; an unknown one
// isn't found (#598).
func TestRetryingAnAccount(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	b := v.browser(t)
	retry := func(account string) error {
		return b.call(t, "POST", "/accounts/"+account+"/retry", nil, func(r Request) ([]byte, error) { return v.RetryAccount(t.Context(), r, account) }, nil)
	}
	if err := retry("nowhere"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account: %v", err)
	}
	if err := retry("ja"); err != nil {
		t.Errorf("a listed account: %v", err)
	}
}

// A listing says to the Owner, and only to them, that a file is less
// protected than chosen, and Stored on says how it is kept (#662).
func TestTheOwnerSeesLessProtectedFiles(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	id := shareWith(t, v, "Album", "guest@example.com")
	oneCopy := placement.OneCopy
	chunk := content.Chunk{ID: "c", Size: 5 << 20, Scheme: &oneCopy, Places: []content.Place{{Account: "ja", Ref: "c"}}}
	err := v.space(id).Drive.Record(t.Context(),
		journal.Change{Kind: journal.Create, Entry: "photo", Name: "photo"},
		journal.Change{Kind: journal.NewVersion, Entry: "photo", Version: &content.Version{ID: "v", Size: 5 << 20, Chunks: []content.Chunk{chunk}}})
	if err != nil {
		t.Fatal(err)
	}
	owner, guest := v.browser(t), v.browserAs(t, "guest@example.com")
	owner.in, guest.in = id, id
	if listed := owner.listed(t, "photo"); listed.State != "stored" || !listed.LessProtected {
		t.Errorf("the Owner's listing: %+v", listed)
	}
	if guest.listed(t, "photo").LessProtected {
		t.Error("a Guest sees it is less protected")
	}
	var stored struct {
		Kept   []content.Scheme
		Chosen *content.Scheme
	}
	err = owner.call(t, "POST", "/entries/photo/stored", nil, func(r Request) ([]byte, error) { return v.Stored(r, "photo") }, &stored)
	if err != nil || !slices.Equal(stored.Kept, []content.Scheme{placement.OneCopy}) || stored.Chosen == nil || *stored.Chosen != placement.Default {
		t.Errorf("stored: %+v, %v", stored, err)
	}
}
