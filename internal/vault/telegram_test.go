package vault

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

type signInsForTest struct{ users map[string]string }

func (s signInsForTest) Begin(_ context.Context, phone string) (accounts.SignIn, error) {
	return &signInForTest{user: s.users[phone], phone: phone}, nil
}

type signInForTest struct {
	phone, user string
	signedIn    bool
	closed      bool
}

func (s *signInForTest) Code(_ context.Context, code string) (bool, error) {
	switch code {
	case "12345":
		s.signedIn = true
		return false, nil
	case "2fa":
		return true, nil
	}
	return false, accounts.ErrLogin
}

func (s *signInForTest) Password(_ context.Context, password string) error {
	if password != "secret" {
		return accounts.ErrLogin
	}
	s.signedIn = true
	return nil
}

func (s *signInForTest) Login() (string, string) { return s.user, "@" + s.phone }

func (s *signInForTest) Secrets() (map[string]string, error) {
	return map[string]string{"session": "s-" + s.user}, nil
}

func (s *signInForTest) Close() { s.closed = true }

func TestAddingTelegram(t *testing.T) {
	v := newVault(t)
	backend := &storagetest.Backend{}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return backend }
	v.accountsRunner = &accounts.Runner{Secrets: accounts.Secrets{DataDir: t.TempDir()}, Sidecar: &sidecarForTest{}}
	v.telegram = signInsForTest{users: map[string]string{"me": "42", "two": "43", "today": "1"}}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ready", func() bool { return v.Status().Index == "ready" })
	if !slices.Equal(v.Status().AddTypes, []string{"koofr", "telegram"}) {
		t.Fatalf("add types %v", v.Status().AddTypes)
	}
	b := v.browser(t)
	start := func(id, phone string) (string, error) {
		var answer stepAnswer
		err := b.call(t, "POST", "/accounts", map[string]string{"type": "telegram", "id": id, "phone": phone}, func(r Request) ([]byte, error) { return v.AddAccount(t.Context(), r) }, &answer)
		return answer.Token, err
	}
	code := func(token, code string) (stepAnswer, error) {
		var answer stepAnswer
		err := b.call(t, "POST", "/accounts/"+token+"/code", map[string]string{"code": code}, func(r Request) ([]byte, error) { return v.AccountCode(t.Context(), r, token) }, &answer)
		return answer, err
	}
	password := func(token, password string) (stepAnswer, error) {
		var answer stepAnswer
		err := b.call(t, "POST", "/accounts/"+token+"/password", map[string]string{"password": password}, func(r Request) ([]byte, error) { return v.AccountPassword(t.Context(), r, token) }, &answer)
		return answer, err
	}

	if _, err := start("Bad ID", "me"); !errors.Is(err, ErrAccountID) {
		t.Errorf("a bad ID: %v", err)
	}
	token, err := start("telegram-2", "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := code(token, "wrong"); !errors.Is(err, ErrAccountLogin) {
		t.Errorf("a wrong code: %v", err)
	}
	answer, err := code(token, "2fa")
	if err != nil || !answer.Password {
		t.Fatalf("a login with a password: %+v, %v", answer, err)
	}
	if _, err := password(token, "wrong"); !errors.Is(err, ErrAccountLogin) {
		t.Errorf("a wrong password: %v", err)
	}
	if answer, err = password(token, "secret"); err != nil || answer.ID != "telegram-2" {
		t.Fatalf("the password: %+v, %v", answer, err)
	}
	if _, err := code(token, "12345"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("a finished sign-in again: %v", err)
	}
	status := v.Status()
	at := slices.IndexFunc(status.Accounts, func(state accounts.State) bool { return state.ID == "telegram-2" })
	if at < 0 || status.Accounts[at].Email != "@me" || status.Accounts[at].Journal {
		t.Errorf("accounts %+v", status.Accounts)
	}
	today := slices.IndexFunc(status.Accounts, func(state accounts.State) bool { return state.ID == "" })
	if status.Accounts[today].Email != "test_account" {
		t.Errorf("today's Telegram shows %q", status.Accounts[today].Email)
	}

	token, _ = start("telegram-3", "me")
	if _, err := code(token, "12345"); !errors.Is(err, ErrSameLogin) || !strings.Contains(err.Error(), "The Telegram user @me is already added as telegram-2.") {
		t.Errorf("the same login again: %v", err)
	}
	token, _ = start("telegram-3", "today")
	if _, err := code(token, "12345"); !errors.Is(err, ErrSameLogin) || !strings.Contains(err.Error(), "already added as Telegram.") {
		t.Errorf("today's Telegram's login: %v", err)
	}

	token, _ = start("telegram-3", "two")
	v.now = func() time.Time { return time.Now().Add(googleWait + time.Minute) }
	if _, err := code(token, "12345"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("an expired sign-in: %v", err)
	}
}
