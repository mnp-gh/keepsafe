package vault

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/files"
)

var (
	// ErrAccountLogin means a Storage Account being added didn't sign in,
	// such as with a wrong password (#555): nothing was saved.
	ErrAccountLogin = errors.New("the login didn't work")
	// ErrSameLogin means a Storage Account being added signs in as one
	// already added (#489, #555).
	ErrSameLogin = errors.New("that login is already added")
	// ErrAccountTooManyTries means the service refused a login for being
	// tried too often (#601): nothing was saved, and it may be tried later.
	ErrAccountTooManyTries = errors.New("the service says it was tried too often: try again later")
)

type sameLoginError string

func (err sameLoginError) Error() string { return string(err) }

func (sameLoginError) Is(target error) bool { return target == ErrSameLogin }

type accountBody struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Phone    string `json:"phone"`
}

// AddAccount adds a Storage Account of the body's type, for the Owner,
// from the drive, once its login is checked (#555): "koofr" with an ID,
// the Koofr email and an app password. For "telegram", with an ID and a
// phone number, it begins a sign-in and answers its token (#544).
func (vault *Vault) AddAccount(ctx context.Context, request Request) ([]byte, error) {
	var body accountBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		email := strings.TrimSpace(body.Email)
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment, open == nil:
			return nil, ErrRefused
		case body.Type == telegramType:
			return vault.startTelegram(ctx, open, body.ID, strings.TrimSpace(body.Phone))
		case body.Type != "koofr" || email == "" || body.Password == "":
			return nil, ErrBadRequest
		}
		return nil, vault.addKoofr(ctx, open, session.files, body.ID, email, body.Password)
	})
}

func (vault *Vault) addKoofr(ctx context.Context, open *accounts.Open, kept *files.Files, id, email, password string) error {
	if err := open.Free(id); err != nil {
		return err
	}
	if err := sameLogin(open, kept, "koofr", email); err != nil {
		return err
	}
	account := config.Account{ID: id, Type: "koofr", Options: map[string]string{"provider": "koofr", "user": email}, Secrets: []string{"password"}}
	secrets := map[string]string{"password": password}
	if err := open.Check(ctx, account, secrets); err != nil {
		return fmt.Errorf("%w: %v", ErrAccountLogin, err)
	}
	vault.mu.Lock()
	unlocked, key := vault.key != nil, vault.masterKey()
	vault.mu.Unlock()
	defer key.Clear()
	if !unlocked {
		return ErrLocked
	}
	if err := open.Add(ctx, key, account, secrets); err != nil {
		return err
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	go func() {
		defer cancel()
		recordEmail(recordCtx, open, kept, id, "koofr", email)
	}()
	return nil
}

// ChangeAccountPassword changes a password account's password, such as a
// Koofr app password, for the Owner, from the drive (#601). A password the
// service refuses is ErrAccountLogin, and too many tries
// ErrAccountTooManyTries; neither saves anything. An account that has no
// password is ErrRefused.
func (vault *Vault) ChangeAccountPassword(ctx context.Context, request Request, account string) ([]byte, error) {
	var body struct {
		Password string `json:"password"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		unlocked, key := vault.key != nil, vault.masterKey()
		vault.mu.Unlock()
		defer key.Clear()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case !unlocked:
			return nil, ErrLocked
		case open == nil || !open.Listed(account):
			return nil, ErrNotFound
		case body.Password == "":
			return nil, ErrBadRequest
		}
		err := open.ChangePassword(ctx, key, account, body.Password)
		switch {
		case errors.Is(err, accounts.ErrNoPassword):
			return nil, ErrRefused
		case errors.Is(err, accounts.ErrTooManyTries):
			return nil, fmt.Errorf("%w: %v", ErrAccountTooManyTries, err)
		}
		return nil, loginError(err)
	})
}
