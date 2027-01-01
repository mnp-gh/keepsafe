package telegram

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"obsignet/internal/accounts"
)

var errSignInEnded = errors.New("telegram: the sign-in ended")

type signIn struct {
	backend  *Backend
	sessions *session.StorageMemory
	phone    string
	calls    chan func(context.Context)
	stop     context.CancelFunc
	done     chan struct{}

	mu          sync.Mutex
	hash        string
	user, login string
}

// Begin implements the Vault's TelegramSignIns: it connects, and has
// Telegram send phone a code.
func (sidecar Accounts) Begin(ctx context.Context, phone string) (accounts.SignIn, error) {
	sessions := &session.StorageMemory{}
	backend, err := sidecar.settings.backend(sessions)
	if err != nil {
		return nil, err
	}
	runCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	signing := &signIn{backend: backend, sessions: sessions, phone: phone, calls: make(chan func(context.Context)), stop: stop, done: make(chan struct{})}
	go func() {
		defer close(signing.done)
		_ = backend.client.Run(runCtx, func(ctx context.Context) error {
			for {
				select {
				case call := <-signing.calls:
					call(ctx)
				case <-ctx.Done():
					return nil
				}
			}
		})
	}()
	err = signing.do(ctx, func(ctx context.Context) error {
		sent, err := backend.client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
		if err != nil {
			return refusedAs(err, "PHONE_NUMBER_INVALID")
		}
		code, ok := sent.(*tg.AuthSentCode)
		if !ok {
			return fmt.Errorf("telegram: unexpected answer %T to sending the code", sent)
		}
		signing.mu.Lock()
		signing.hash = code.PhoneCodeHash
		signing.mu.Unlock()
		return nil
	})
	if err != nil {
		signing.Close()
		return nil, err
	}
	return signing, nil
}

func refusedAs(err error, codes ...string) error {
	if tgerr.Is(err, codes...) {
		return fmt.Errorf("%w: %v", accounts.ErrLogin, err)
	}
	return err
}

func (signing *signIn) do(ctx context.Context, call func(context.Context) error) error {
	result := make(chan error, 1)
	select {
	case signing.calls <- func(runCtx context.Context) { result <- call(runCtx) }:
	case <-signing.done:
		return errSignInEnded
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-result:
		return err
	case <-signing.done:
		return errSignInEnded
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (signing *signIn) Code(ctx context.Context, code string) (bool, error) {
	password := false
	err := signing.do(ctx, func(ctx context.Context) error {
		signing.mu.Lock()
		hash := signing.hash
		signing.mu.Unlock()
		_, err := signing.backend.client.Auth().SignIn(ctx, signing.phone, code, hash)
		if errors.Is(err, auth.ErrPasswordAuthNeeded) {
			password = true
			return nil
		}
		if err != nil {
			return refusedAs(err, "PHONE_CODE_INVALID", "PHONE_CODE_EMPTY", "PHONE_CODE_EXPIRED")
		}
		return signing.learn(ctx)
	})
	return password, err
}

func (signing *signIn) Password(ctx context.Context, password string) error {
	return signing.do(ctx, func(ctx context.Context) error {
		if _, err := signing.backend.client.Auth().Password(ctx, password); err != nil {
			if errors.Is(err, auth.ErrPasswordInvalid) {
				return fmt.Errorf("%w: %v", accounts.ErrLogin, err)
			}
			return err
		}
		return signing.learn(ctx)
	})
}

func (signing *signIn) learn(ctx context.Context) error {
	self, err := signing.backend.client.Self(ctx)
	if err != nil {
		return err
	}
	signing.mu.Lock()
	defer signing.mu.Unlock()
	signing.user, signing.login = strconv.FormatInt(self.ID, 10), shown(self)
	return nil
}

func (signing *signIn) Login() (string, string) {
	signing.mu.Lock()
	defer signing.mu.Unlock()
	return signing.user, signing.login
}

func (signing *signIn) Secrets() (map[string]string, error) {
	if user, _ := signing.Login(); user == "" {
		return nil, errors.New("telegram: not signed in yet")
	}
	data, err := signing.sessions.Bytes(nil)
	if err != nil {
		return nil, err
	}
	return map[string]string{sessionSecret: string(data)}, nil
}

func (signing *signIn) Close() {
	signing.stop()
	<-signing.done
}
