// Package telegram is the gotd-backed Storage Backend. All of its traffic goes
// through a SOCKS5 proxy unless the Gateway was started with --insecure-direct.
package telegram

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"golang.org/x/net/proxy"

	"github.com/mnp-gh/keepsafe/internal/storage"
)

// ErrNotLoggedIn means `keepsafe login` has not been run for this drive.
var ErrNotLoggedIn = errors.New("telegram: Storage Account not logged in; run `keepsafe login`")

// Backend is a Telegram connection for one Unlocked period.
type Backend struct {
	client *telegram.Client
}

// New prepares a connection. Proxy is a SOCKS5 address, or empty for a direct
// connection (development only). appID and appHash come from the environment.
func New(dataDir, proxyAddr string, sessionKey []byte) (*Backend, error) {
	appID, appHash, err := credentialsFromEnv()
	if err != nil {
		return nil, err
	}
	options := telegram.Options{
		SessionStorage: sealedSession{filepath.Join(dataDir, "telegram-session"), sessionKey},
		Middlewares:    []telegram.Middleware{waitOutFloodWait(sleep)},
	}
	if proxyAddr != "" {
		dialer, err := proxy.SOCKS5("tcp", proxyAddr, nil, proxy.Direct)
		if err != nil {
			return nil, err
		}
		contextDialer := dialer.(proxy.ContextDialer)
		options.Resolver = dcs.Plain(dcs.PlainOptions{
			Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return contextDialer.DialContext(ctx, network, addr)
			},
		})
	}
	return &Backend{client: telegram.NewClient(appID, appHash, options)}, nil
}

func credentialsFromEnv() (int, string, error) {
	appID, err := strconv.Atoi(os.Getenv("TELEGRAM_API_ID"))
	appHash := os.Getenv("TELEGRAM_API_HASH")
	if err != nil || appHash == "" {
		return 0, "", errors.New("telegram: set TELEGRAM_API_ID and TELEGRAM_API_HASH (from my.telegram.org)")
	}
	return appID, appHash, nil
}

// Run implements storage.Backend.
func (backend *Backend) Run(ctx context.Context, connected func(storage.Identity)) error {
	return backend.client.Run(ctx, func(ctx context.Context) error {
		status, err := backend.client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if !status.Authorized {
			return ErrNotLoggedIn
		}
		self, err := backend.client.Self(ctx)
		if err != nil {
			return err
		}
		connected(storage.Identity{ID: self.ID, Username: self.Username})
		<-ctx.Done()
		return nil
	})
}

// Login does the one-time phone, code and 2FA login, prompting on in/out, and
// leaves the sealed session on disk. Nothing typed is stored except by Telegram's
// own session.
func (backend *Backend) Login(ctx context.Context, in io.Reader, out io.Writer, readSecret func() (string, error)) error {
	reader := bufio.NewReader(in)
	prompt := func(question string) (string, error) {
		fmt.Fprint(out, question)
		line, err := reader.ReadString('\n')
		return strings.TrimSpace(line), err
	}
	phone, err := prompt("Storage Account phone number (with country code): ")
	if err != nil {
		return err
	}
	flow := auth.NewFlow(
		loginPrompts{
			phone: phone,
			code: func(context.Context, *tg.AuthSentCode) (string, error) {
				return prompt("Code Telegram sent you: ")
			},
			password: func() (string, error) {
				fmt.Fprint(out, "2FA password: ")
				defer fmt.Fprintln(out)
				return readSecret()
			},
		},
		auth.SendCodeOptions{},
	)
	return backend.client.Run(ctx, func(ctx context.Context) error {
		if err := backend.client.Auth().IfNecessary(ctx, flow); err != nil {
			return err
		}
		self, err := backend.client.Self(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Logged in as %s (id %d)\n", self.Username, self.ID)
		return nil
	})
}

// loginPrompts feeds the terminal's answers to gotd's login flow.
type loginPrompts struct {
	phone    string
	code     func(context.Context, *tg.AuthSentCode) (string, error)
	password func() (string, error)
}

func (prompts loginPrompts) Phone(context.Context) (string, error) { return prompts.phone, nil }
func (prompts loginPrompts) Password(context.Context) (string, error) {
	return prompts.password()
}
func (prompts loginPrompts) Code(ctx context.Context, sent *tg.AuthSentCode) (string, error) {
	return prompts.code(ctx, sent)
}
func (prompts loginPrompts) AcceptTermsOfService(context.Context, tg.HelpTermsOfService) error {
	return nil
}
func (prompts loginPrompts) SignUp(context.Context) (auth.UserInfo, error) {
	return auth.UserInfo{}, errors.New("telegram: this phone number has no Telegram account; create the Storage Account first")
}
