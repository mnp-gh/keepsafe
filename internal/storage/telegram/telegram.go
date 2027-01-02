// Package telegram is a Storage Backend on a dedicated Telegram account,
// through gotd. Each Store is a private channel, and each object a document
// message. All of its traffic goes through a SOCKS5 proxy unless its config
// section says insecure_direct.
package telegram

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"obsignet/internal/seal"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"golang.org/x/net/proxy"

	"obsignet/internal/storage"
)

// ErrNotLoggedIn means `obsignet login` has not been run for this drive.
var ErrNotLoggedIn = errors.New("telegram: Storage Account not logged in; run `obsignet login`")

// Config is the "telegram" section of the Gateway's storage config.
type Config struct {
	// Proxy is the SOCKS5 address all Telegram traffic goes through.
	Proxy string `json:"proxy"`
	// InsecureDirect allows a direct connection without Proxy, for local
	// development only.
	InsecureDirect bool `json:"insecure_direct"`
}

// Settings is a checked config, ready to connect on each Unlock.
type Settings struct {
	dataDir, proxy string
	appID          int
	appHash        string
}

// Configure checks the config section and the app credentials, which come
// from the environment, when the Gateway starts. It fails closed: without a
// proxy, Telegram traffic would go out directly.
func Configure(dataDir string, section json.RawMessage) (Settings, error) {
	var cfg Config
	if err := json.Unmarshal(section, &cfg); err != nil {
		return Settings{}, fmt.Errorf("telegram: config: %w", err)
	}
	if cfg.Proxy == "" && !cfg.InsecureDirect {
		return Settings{}, errors.New("telegram: config: proxy is required (set insecure_direct for local development only)")
	}
	appID, appHash, err := credentialsFromEnv()
	if err != nil {
		return Settings{}, err
	}
	return Settings{dataDir: dataDir, proxy: cfg.Proxy, appID: appID, appHash: appHash}, nil
}

// Backend is a Telegram connection for one Unlocked period.
type Backend struct {
	client *telegram.Client

	mu    sync.Mutex
	waits storage.Waits
}

var (
	_ storage.Backend     = (*Backend)(nil)
	_ storage.Interactive = (*Backend)(nil)
	_ storage.Sharing     = (*Backend)(nil)
	_ storage.Throttled   = (*Backend)(nil)
)

// New prepares a connection whose session on disk is sealed under
// credentialKey.
func (settings Settings) New(credentialKey seal.Keys) (*Backend, error) {
	return settings.backend(sealedSession{filepath.Join(settings.dataDir, sessionFile), credentialKey})
}

func (settings Settings) backend(sessions session.Storage) (*Backend, error) {
	backend := &Backend{}
	options := telegram.Options{
		SessionStorage: sessions,
		Middlewares:    []telegram.Middleware{retryTimedOutReads(sleep), waitOutFloodWait(sleep, backend.noted)},
	}
	if settings.proxy != "" {
		dialer, err := proxy.SOCKS5("tcp", settings.proxy, nil, proxy.Direct)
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
	backend.client = telegram.NewClient(settings.appID, settings.appHash, options)
	return backend, nil
}

func (backend *Backend) noted(call string, wait time.Duration) {
	log.Printf("Telegram: asked to wait %s (FLOOD_WAIT) on %s", wait, call)
	backend.mu.Lock()
	defer backend.mu.Unlock()
	backend.waits.Count++
	backend.waits.Last, backend.waits.At = wait, time.Now()
}

// Waits implements storage.Throttled.
func (backend *Backend) Waits() storage.Waits {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	return backend.waits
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
func (backend *Backend) Run(ctx context.Context, connected func(account, user string)) error {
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
		connected(shown(self), strconv.FormatInt(self.ID, 10))
		<-ctx.Done()
		return nil
	})
}

// Login implements storage.Interactive: the one-time phone, code and 2FA login, prompting on in/out, and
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

func shown(self *tg.User) string {
	if self.Username != "" {
		return "@" + self.Username
	}
	if self.Phone != "" {
		return "+" + self.Phone
	}
	return strconv.FormatInt(self.ID, 10)
}
