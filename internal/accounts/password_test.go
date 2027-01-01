package accounts

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	"obsignet/internal/config"
	"obsignet/internal/keys"
)

// A changed password is tried first: a wrong one or too many tries saves
// nothing and leaves the wait as it was. One that signs in is sealed, the
// account starts with it at once, as typed, and its wait is cleared. A
// started account is given it in place; an account with no password is
// refused (#601).
func TestChangingAPassword(t *testing.T) {
	key := keys.NewMasterKeys()
	runner, sidecar := runner(t, key)
	runner.Listed = append(runner.Listed,
		config.Account{ID: "koofr-1", Type: "koofr", Options: map[string]string{"user": "me@example.com"}, Secrets: []string{"password"}},
		config.Account{ID: "koofr-2", Type: "koofr", Secrets: []string{"password"}})
	for _, id := range []string{"koofr-1", "koofr-2"} {
		if err := runner.Secrets.Login(id, []string{"password"}, key.BackendKeys(BackendName(id)), io.Discard, answers("old")); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return now }
	sidecar.left = map[string]error{"koofr-1": fmt.Errorf("401: %w", ErrRefused)}
	open := runner.Start(t.Context(), key)
	runner.read("koofr-1", true)
	waited := runner.get("koofr-1")
	saved := func(id string) string {
		secrets, err := runner.Secrets.Read(id, key.BackendKeys(BackendName(id)))
		if err != nil {
			t.Fatal(err)
		}
		return secrets["password"]
	}

	sidecar.checkErr = fmt.Errorf("rclone: operations/about: 429: %w", ErrTooManyTries)
	if err := open.ChangePassword(t.Context(), key, "koofr-1", "new"); !errors.Is(err, ErrTooManyTries) {
		t.Errorf("too many tries = %v", err)
	}
	sidecar.checkErr = fmt.Errorf("rclone: operations/about: 401: %w", ErrRefused)
	if err := open.ChangePassword(t.Context(), key, "koofr-1", "wrong"); !errors.Is(err, ErrLogin) {
		t.Errorf("a wrong password = %v", err)
	}
	if saved("koofr-1") != "old" || runner.get("koofr-1") != waited || len(sidecar.pool.added) != 0 {
		t.Fatalf("a refused password changed something: %q, %+v, %+v", saved("koofr-1"), runner.get("koofr-1"), sidecar.pool.added)
	}

	sidecar.checkErr = nil
	if err := open.ChangePassword(t.Context(), key, "koofr-1", "new"); err != nil {
		t.Fatal(err)
	}
	checked := sidecar.checked[len(sidecar.checked)-1]
	if checked.Options["password"] != "new" || checked.Options["user"] != "me@example.com" {
		t.Errorf("checked %+v", checked)
	}
	if saved("koofr-1") != "new" {
		t.Errorf("sealed %q", saved("koofr-1"))
	}
	added := sidecar.pool.added
	if len(added) != 1 || added[0].ID != "koofr-1" || added[0].Options["password"] != "new" || added[0].AsSaved {
		t.Errorf("started %+v", added)
	}
	if _, ok := runner.waits["koofr-1"]; ok {
		t.Errorf("still remembered: %+v", runner.waits["koofr-1"])
	}
	if state := stateOf(open, "koofr-1"); state.State != "ok" || !state.RetryAt.IsZero() || open.Stores("content").Store("koofr-1") == nil {
		t.Errorf("state %+v", state)
	}
	again := &Runner{Secrets: runner.Secrets}
	again.readLogins(key)
	if _, ok := again.waits["koofr-1"]; ok {
		t.Error("the kept logins still hold it")
	}

	if err := open.ChangePassword(t.Context(), key, "koofr-2", "new"); err != nil {
		t.Fatal(err)
	}
	if renewed := sidecar.pool.renewed; len(renewed) != 1 || renewed[0].ID != "koofr-2" || renewed[0].Options["password"] != "new" || saved("koofr-2") != "new" {
		t.Errorf("a started account renewed %+v", renewed)
	}
	if slices.ContainsFunc(sidecar.pool.added, func(account Account) bool { return account.ID == "koofr-2" }) {
		t.Error("a started account added again")
	}
	if err := open.ChangePassword(t.Context(), key, "gdrive", "new"); !errors.Is(err, ErrNoPassword) {
		t.Errorf("an account with a token = %v", err)
	}
}
