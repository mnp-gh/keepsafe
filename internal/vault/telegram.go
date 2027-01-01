package vault

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/index"
)

// TelegramSignIns begins signing in to Telegram accounts from the browser
// (#544): Begin has Telegram send phone a code.
type TelegramSignIns interface {
	Begin(ctx context.Context, phone string) (accounts.SignIn, error)
}

const telegramType = "telegram"

type pendingSignIn struct {
	id      string
	signIn  accounts.SignIn
	expires time.Time
}

type stepBody struct {
	Code     string `json:"code"`
	Password string `json:"password"`
}

type stepAnswer struct {
	Token    string `json:"token,omitempty"`
	Password bool   `json:"password,omitempty"`
	ID       string `json:"id,omitempty"`
}

func (vault *Vault) startTelegram(ctx context.Context, open *accounts.Open, id, phone string) (any, error) {
	switch {
	case vault.telegram == nil:
		return nil, ErrRefused
	case phone == "":
		return nil, ErrBadRequest
	}
	if err := open.Free(id); err != nil {
		return nil, err
	}
	signIn, err := vault.telegram.Begin(ctx, phone)
	if err != nil {
		return nil, loginError(err)
	}
	token := rand.Text()
	vault.mu.Lock()
	defer vault.mu.Unlock()
	now := vault.now()
	for each, pending := range vault.signIns {
		if now.After(pending.expires) {
			delete(vault.signIns, each)
			go pending.signIn.Close()
		}
	}
	if vault.signIns == nil {
		vault.signIns = map[string]pendingSignIn{}
	}
	vault.signIns[token] = pendingSignIn{id: id, signIn: signIn, expires: now.Add(googleWait)}
	return stepAnswer{Token: token}, nil
}

func loginError(err error) error {
	if errors.Is(err, accounts.ErrLogin) {
		return fmt.Errorf("%w: %v", ErrAccountLogin, err)
	}
	return err
}

func (vault *Vault) adding(session opened) (*accounts.Open, error) {
	vault.mu.Lock()
	open := vault.current().accounts
	vault.mu.Unlock()
	switch {
	case session.by != "":
		return nil, ErrForbidden
	case session.compartment, open == nil:
		return nil, ErrRefused
	}
	return open, nil
}

// AccountCode answers the code the service sent for the sign-in token
// names. It answers whether a password is needed next, or else the ID of
// the account it added.
func (vault *Vault) AccountCode(ctx context.Context, request Request, token string) ([]byte, error) {
	return vault.step(request, token, func(pending pendingSignIn, body stepBody) (any, error) {
		password, err := pending.signIn.Code(ctx, body.Code)
		if err != nil || password {
			return stepAnswer{Password: password}, err
		}
		return vault.finishSignIn(ctx, token, pending)
	})
}

// AccountPassword answers the password for the sign-in token names, and
// answers the ID of the account it added.
func (vault *Vault) AccountPassword(ctx context.Context, request Request, token string) ([]byte, error) {
	return vault.step(request, token, func(pending pendingSignIn, body stepBody) (any, error) {
		if err := pending.signIn.Password(ctx, body.Password); err != nil {
			return nil, err
		}
		return vault.finishSignIn(ctx, token, pending)
	})
}

func (vault *Vault) step(request Request, token string, do func(pendingSignIn, stepBody) (any, error)) ([]byte, error) {
	var body stepBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if _, err := vault.adding(session); err != nil {
			return nil, err
		}
		vault.mu.Lock()
		pending, ok := vault.signIns[token]
		vault.mu.Unlock()
		if !ok || vault.now().After(pending.expires) {
			vault.dropSignIn(token)
			return nil, ErrBadRequest
		}
		answer, err := do(pending, body)
		err = loginError(err)
		if err != nil && !errors.Is(err, ErrAccountLogin) {
			vault.dropSignIn(token)
		}
		return answer, err
	})
}

func (vault *Vault) dropSignIn(token string) {
	vault.mu.Lock()
	pending, ok := vault.signIns[token]
	delete(vault.signIns, token)
	vault.mu.Unlock()
	if ok {
		go pending.signIn.Close()
	}
}

func (vault *Vault) finishSignIn(ctx context.Context, token string, pending pendingSignIn) (any, error) {
	defer vault.dropSignIn(token)
	user, login := pending.signIn.Login()
	vault.mu.Lock()
	u, key := vault.current(), vault.masterKey()
	open, kept, backendAs := u.accounts, u.files, u.backendAs
	vault.mu.Unlock()
	defer key.Clear()
	if open == nil || kept == nil {
		return nil, ErrLocked
	}
	if other := sameTelegram(open, kept.Logins(), kept.Names(), backendAs, user); other != "" {
		return nil, sameLoginError(fmt.Sprintf("The Telegram user %s is already added as %s.", login, other))
	}
	secrets, err := pending.signIn.Secrets()
	if err != nil {
		return nil, err
	}
	account := config.Account{ID: pending.id, Type: telegramType, Secrets: []string{"session"}}
	if err := open.AddWithoutJournal(ctx, key, account, secrets); err != nil {
		return nil, err
	}
	if err := kept.SetLogin(ctx, pending.id, index.Login{User: user, Login: login}); err != nil {
		return nil, fmt.Errorf("added, but its login wasn't recorded: %w", err)
	}
	return stepAnswer{ID: pending.id}, nil
}

func sameTelegram(open *accounts.Open, logins map[string]index.Login, names map[string]string, backendAs index.Login, user string) string {
	if backendAs.User == user {
		return cmp(names[""], "Telegram")
	}
	for id, known := range logins {
		if known.User == user && open.Listed(id) {
			return cmp(names[id], id)
		}
	}
	return ""
}

func (vault *Vault) addTypes(u *unlocked) []string {
	if u.accounts == nil {
		return nil
	}
	var types []string
	if vault.google != nil {
		types = append(types, "drive")
	}
	types = append(types, "koofr")
	if vault.telegram != nil {
		types = append(types, telegramType)
	}
	return types
}

func (u *unlocked) named(states []accounts.State) []accounts.State {
	if u.files == nil {
		return states
	}
	states = inOrder(states, u.files.Order())
	emails, logins, names := u.files.Emails(), u.files.Logins(), u.files.Names()
	for i := range states {
		id := states[i].ID
		states[i].Email = cmp(emails[id], cmp(logins[id].Login, states[i].Email))
		states[i].Name = names[id]
	}
	return states
}

func (vault *Vault) setBackendAs(ctx context.Context, login index.Login) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		vault.current().backendAs = login
	}
}
