package vault

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/placement"
)

type journalTest struct {
	*testVault
	t      *testing.T
	unlock func()
	owner  browser
}

func withThreeAccounts(t *testing.T) *journalTest {
	t.Helper()
	v := newVault(t)
	v.stuckFirst, v.journalDir = 20*time.Millisecond, filepath.Join(stagingDir(t), "journal")
	unlock := withTwoAccounts(t, v)
	third := config.Account{ID: "jc", Type: "b2", Secrets: []string{"key"}}
	if err := v.accountsRunner.Secrets.Login(third.ID, third.Secrets, v.master.BackendKeys(accounts.BackendName(third.ID)), io.Discard, func() (string, error) { return "t", nil }); err != nil {
		t.Fatal(err)
	}
	v.accountsRunner.Listed = append(v.accountsRunner.Listed, third)
	unlock()
	return &journalTest{v, t, unlock, v.browser(t)}
}

func (v *journalTest) again() {
	v.t.Helper()
	v.Lock()
	v.unlock()
	v.owner = v.browser(v.t)
}

func (v *journalTest) mark(account string, on bool) error {
	return v.owner.call(v.t, "PUT", "/accounts/"+account+"/journal", map[string]any{"journal": on}, func(r Request) ([]byte, error) { return v.SetJournal(r, account) }, nil)
}

func (v *journalTest) folder(name string) {
	v.t.Helper()
	if err := v.owner.call(v.t, "POST", "/entries/root/folders", map[string]any{"name": name}, func(r Request) ([]byte, error) { return v.MakeFolder(v.t.Context(), r, "root") }, nil); err != nil {
		v.t.Fatal(err)
	}
}

func (v *journalTest) folders() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	var names []string
	for _, entry := range v.current().drive.Index.Entries() {
		names = append(names, entry.Name)
	}
	slices.Sort(names)
	return names
}

func (v *journalTest) on(accounts ...string) {
	v.t.Helper()
	eventually(v.t, "the Journal on "+strings.Join(accounts, ", "), func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return slices.Equal(v.current().journalOn, accounts)
	})
}

func (v *journalTest) kept(account string) []string {
	sidecar := v.accountsRunner.Sidecar.(*sidecarForTest)
	sidecar.mu.Lock()
	store := sidecar.stores[account+"/"+v.master.JournalStoreName()]
	sidecar.mu.Unlock()
	if store == nil {
		return nil
	}
	return store.Names()
}

// The Owner keeps the drive's Journal on a third account, then stops
// keeping it on one of the first two; its copy goes, and each Unlock finds
// the Journal where it now is (#554).
func TestTheJournalMovesToChosenAccounts(t *testing.T) {
	v := withThreeAccounts(t)
	v.folder("before")
	if err := v.mark("ja", false); !errors.Is(err, ErrRefused) {
		t.Fatalf("left on one account: %v", err)
	}
	if err := v.mark("jc", true); err != nil {
		t.Fatal(err)
	}
	v.on("ja", "jb", "jc")
	v.folder("between")
	if err := v.mark("ja", false); err != nil {
		t.Fatal(err)
	}
	v.on("jb", "jc")
	eventually(t, "the copy on ja deleted", func() bool { return len(v.kept("ja")) == 0 })
	v.folder("after")
	v.again()
	v.on("jb", "jc")
	if got := v.folders(); !slices.Equal(got, []string{"after", "before", "between"}) {
		t.Errorf("opened with %v", got)
	}
	if b, c := v.kept("jb"), v.kept("jc"); len(c) == 0 || !slices.Equal(b, c) {
		t.Errorf("jb keeps %v, jc %v", b, c)
	}
}

// A Gateway started from an empty disk finds the Journal by the accounts'
// notes (#554).
func TestTheChoiceIsFoundWithoutTheGatewaysDisk(t *testing.T) {
	v := withThreeAccounts(t)
	v.folder("kept")
	if err := v.mark("jc", true); err != nil {
		t.Fatal(err)
	}
	v.on("ja", "jb", "jc")
	if err := v.mark("ja", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the copy on ja deleted", func() bool { return len(v.kept("ja")) == 0 })
	v.Lock()
	if err := os.Remove(filepath.Join(v.accountsRunner.Secrets.DataDir, "journal-accounts")); err != nil {
		t.Fatal(err)
	}
	v.again()
	v.on("jb", "jc")
	if got := v.folders(); !slices.Equal(got, []string{"kept"}) {
		t.Errorf("opened with %v", got)
	}
}

// Telegram keeps the drive's Journal as any account can (#554).
func TestTelegramKeepsTheJournal(t *testing.T) {
	v := withThreeAccounts(t)
	v.folder("before")
	if err := v.mark(placement.Overflow, true); err != nil {
		t.Fatal(err)
	}
	v.on("ja", "jb", "")
	if err := v.mark("jb", false); err != nil {
		t.Fatal(err)
	}
	v.folder("after")
	v.again()
	v.on("ja", "")
	if got := v.folders(); !slices.Equal(got, []string{"after", "before"}) {
		t.Errorf("opened with %v", got)
	}
}

// An account that doesn't answer is unmarked all the same, which lets the
// saves waiting for it through (#554).
func TestAnAccountThatDoesNotAnswerIsUnmarked(t *testing.T) {
	v := withThreeAccounts(t)
	if err := v.mark("jc", true); err != nil {
		t.Fatal(err)
	}
	v.on("ja", "jb", "jc")
	sidecar := v.accountsRunner.Sidecar.(*sidecarForTest)
	refuse := func(account string) {
		sidecar.mu.Lock()
		defer sidecar.mu.Unlock()
		sidecar.refusing = account
	}
	refuse("ja")
	v.folder("waiting")
	if err := v.mark("ja", false); err != nil {
		t.Fatal(err)
	}
	v.on("jb", "jc")
	eventually(t, "saved", func() bool { return v.Status().Saving.Records == 0 })
	refuse("")
	eventually(t, "the copy on ja deleted once it answers", func() bool { return len(v.kept("ja")) == 0 })
}

// Compartments keep their Journals where they are, and a new one's goes to
// two of the chosen accounts, where the next Unlock finds it (#554).
func TestCompartmentJournalsAfterAChoice(t *testing.T) {
	v := withThreeAccounts(t)
	old := shareWith(t, v.testVault, "Old", "guest@example.com")
	if err := v.mark("jc", true); err != nil {
		t.Fatal(err)
	}
	v.on("ja", "jb", "jc")
	if err := v.mark("ja", false); err != nil {
		t.Fatal(err)
	}
	v.on("jb", "jc")
	fresh := shareWith(t, v.testVault, "New", "other@example.com")
	check := func() {
		t.Helper()
		if on := v.space(old).JournalOn(); !slices.Equal(on, []string{"ja", "jb"}) {
			t.Errorf("the old one's Journal is on %v", on)
		}
		on := v.space(fresh).JournalOn()
		slices.Sort(on)
		if !slices.Equal(on, []string{"jb", "jc"}) {
			t.Errorf("the new one's Journal is on %v", on)
		}
	}
	check()
	v.again()
	eventually(t, "both open", func() bool { return v.space(old) != nil && v.space(fresh) != nil })
	check()
	err := v.owner.call(t, "POST", "/accounts/ja/remove", nil, func(r Request) ([]byte, error) { return v.RemoveAccount(t.Context(), r, "ja") }, nil)
	if !errors.Is(err, ErrAccountHeld) {
		t.Errorf("removing what holds a Compartment's Journal = %v", err)
	}
}

// Without the Gateway's disk, every account that keeps the Journal must have
// started, at each Unlock until one finds them all: one missing may hold
// what the others lack (#554).
func TestAFoundChoiceNeedsEveryAccount(t *testing.T) {
	v := withThreeAccounts(t)
	v.folder("kept")
	if err := v.mark("jc", true); err != nil {
		t.Fatal(err)
	}
	v.on("ja", "jb", "jc")
	eventually(t, "the notes written", func() bool {
		sidecar := v.accountsRunner.Sidecar.(*sidecarForTest)
		sidecar.mu.Lock()
		defer sidecar.mu.Unlock()
		store := sidecar.stores["jb/"+accounts.ActivityStore]
		return store != nil && slices.Contains(store.Names(), "journal-accounts")
	})
	v.Lock()
	dir := v.accountsRunner.Secrets.DataDir
	if err := os.Remove(filepath.Join(dir, "journal-accounts")); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "account-jc")
	if err := os.Rename(secret, secret+".away"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := v.testVault.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
			t.Fatal(err)
		}
		eventually(t, "refused", func() bool { return strings.Contains(v.Status().Index, "haven't started: jc") })
		v.Lock()
	}
	if err := os.Rename(secret+".away", secret); err != nil {
		t.Fatal(err)
	}
	v.again()
	if got := v.folders(); !slices.Equal(got, []string{"kept"}) {
		t.Errorf("opened with %v", got)
	}
}

// An account joining the Journal doesn't hold the Journal's lock while it
// waits for the Vault's, which Status takes first (#658).
func TestJoiningTheJournalDoesNotHoldUpStatus(t *testing.T) {
	v := withThreeAccounts(t)
	v.on("ja", "jb")
	v.mu.Lock()
	kept := v.current().driveJournal
	v.mu.Unlock()
	if err := kept.choose("jc", true, []string{"ja", "jb"}); err != nil {
		t.Fatal(err)
	}
	joined := make(chan error, 1)
	func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		go func() { joined <- v.joinJournal(kept, "jc", kept.open.LiveStore("jc", kept.name)) }()
		eventually(t, "jc chosen", func() bool { return slices.Contains(kept.on(), "jc") })
		eventually(t, "the Journal's lock let go", func() bool {
			free := kept.mu.TryLock()
			if free {
				kept.mu.Unlock()
			}
			return free
		})
	}()
	if err := <-joined; err != nil {
		t.Fatal(err)
	}
	v.on("ja", "jb", "jc")
}
