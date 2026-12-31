// Package rclone drives the rclone sidecar (ADR-0017): a `rclone rcd`
// container beside the Gateway that holds no config of its own. At Unlock
// the Gateway gives it each Storage Account as a remote, puts a combine
// remote over them and serves that over S3 under a key made for this
// Unlocked period; each account is then a bucket. At Lock all of it goes.
package rclone

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"obsignet/internal/storage"
	"obsignet/internal/storage/s3"
)

// Sidecar is where the sidecar listens and its rc password, from the
// compose `.env`.
type Sidecar struct {
	RC       string // the rc API's base URL, such as http://rclone:5572
	S3       string // host:port its S3 server listens on, such as rclone:8080
	User     string
	Password string
	Client   *http.Client // nil for http.DefaultClient
}

// Account is one Storage Account: an rclone backend type and its options,
// secrets included, as `rclone config create` takes them.
type Account struct {
	ID      string
	Type    string
	Options map[string]string
}

// An account ID names its bucket, so it follows S3's bucket-name rules.
var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

// ValidID says whether id can name an account.
func ValidID(id string) bool { return validID.MatchString(id) }

const (
	poolRemote    = "pool"  // the combine remote served over S3
	accountPrefix = "acct-" // before each account's remote, so none is called pool
)

// Pool is the sidecar serving the Storage Accounts for one Unlocked period.
type Pool struct {
	sidecar    Sidecar
	client     *minio.Client
	serveID    string
	keyID, key string // the S3 server's credentials, kept when it restarts
	accounts   []string
	mu         sync.Mutex // one Add at a time
}

// Start gives the sidecar these accounts and serves them over S3. Whatever
// the sidecar still held, from a Gateway that stopped without Locking, is
// cleared first.
func (sidecar Sidecar) Start(ctx context.Context, accounts []Account) (*Pool, error) {
	if len(accounts) == 0 {
		return nil, errors.New("rclone: no accounts")
	}
	for _, account := range accounts {
		if !validID.MatchString(account.ID) {
			return nil, fmt.Errorf("rclone: account ID %q: use 3 to 63 lowercase letters, digits and hyphens", account.ID)
		}
	}
	if err := sidecar.clear(ctx); err != nil {
		return nil, err
	}
	pool := &Pool{sidecar: sidecar}
	started := false
	defer func() {
		if !started {
			_ = pool.Stop(context.WithoutCancel(ctx)) // the next Start clears whatever is left
		}
	}()
	for _, account := range accounts {
		pool.accounts = append(pool.accounts, account.ID)
		if err := sidecar.call(ctx, "config/create", createRequest(accountPrefix+account.ID, account.Type, account.Options), nil); err != nil {
			return nil, fmt.Errorf("rclone: account %s: %w", account.ID, err)
		}
	}
	if err := pool.combine(ctx); err != nil {
		return nil, err
	}
	// rclone's S3 server takes a key ID like AWS's, 20 characters, and
	// rejects very short ones.
	pool.keyID, pool.key = rand.Text()[:20], rand.Text()+rand.Text()[:14]
	if err := pool.serve(ctx); err != nil {
		return nil, err
	}
	var err error
	pool.client, err = minio.New(sidecar.S3, &minio.Options{
		Creds:        credentials.NewStaticV4(pool.keyID, pool.key, ""),
		Region:       "us-east-1",
		BucketLookup: minio.BucketLookupPath,
		Transport:    transport(sidecar.Client),
	})
	if err != nil {
		return nil, err
	}
	started = true
	return pool, nil
}

func createRequest(name, kind string, options map[string]string) map[string]any {
	if options == nil {
		options = map[string]string{}
	}
	return map[string]any{
		"name":       name,
		"type":       kind,
		"parameters": options,
		// obscure: secrets are given plain and rclone obscures them as its
		// config needs; nonInteractive: no questions back.
		"opt": map[string]bool{"obscure": true, "nonInteractive": true},
	}
}

func port(hostport string) string {
	return hostport[strings.LastIndex(hostport, ":")+1:]
}

func transport(client *http.Client) http.RoundTripper {
	if client == nil || client.Transport == nil {
		return nil
	}
	return client.Transport
}

// clear stops every server and deletes every remote the sidecar holds.
func (sidecar Sidecar) clear(ctx context.Context) error {
	if err := sidecar.call(ctx, "serve/stopall", map[string]any{}, nil); err != nil {
		return err
	}
	var listed struct {
		Remotes []string `json:"remotes"`
	}
	if err := sidecar.call(ctx, "config/listremotes", map[string]any{}, &listed); err != nil {
		return err
	}
	for _, name := range listed.Remotes {
		if err := sidecar.call(ctx, "config/delete", map[string]string{"name": name}, nil); err != nil {
			return err
		}
	}
	return nil
}

// Store is the Store called name on an account: a key prefix in its bucket.
func (pool *Pool) Store(account, name string) storage.Store {
	return s3.NewStore(pool.client, account, name)
}

// Names are the names of the Stores on an account.
func (pool *Pool) Names(ctx context.Context, account string) ([]string, error) {
	return s3.Names(ctx, pool.client, account)
}

// Options reads an account's options back from the sidecar, which keeps an
// OAuth token it refreshes in memory only: the Gateway seals it again so a
// restart doesn't start from a stale one.
func (pool *Pool) Options(ctx context.Context, account string) (map[string]string, error) {
	var options map[string]string
	if err := pool.sidecar.call(ctx, "config/get", map[string]string{"name": accountPrefix + account}, &options); err != nil {
		return nil, err
	}
	delete(options, "type")
	return options, nil
}

// combine (re)creates the remote served over S3, combining every account's.
func (pool *Pool) combine(ctx context.Context) error {
	var upstreams []string
	for _, account := range pool.accounts {
		upstreams = append(upstreams, account+"="+accountPrefix+account+":")
	}
	return pool.sidecar.call(ctx, "config/create", createRequest(poolRemote, "combine", map[string]string{"upstreams": strings.Join(upstreams, " ")}), nil)
}

// serve starts the S3 server over the combined remote.
func (pool *Pool) serve(ctx context.Context) error {
	var served struct {
		ID string `json:"id"`
	}
	err := pool.sidecar.call(ctx, "serve/start", map[string]any{
		"type":     "s3",
		"fs":       poolRemote + ":",
		"addr":     ":" + port(pool.sidecar.S3),
		"auth_key": []string{pool.keyID + "," + pool.key},
	}, &served)
	pool.serveID = served.ID
	return err
}

// Add gives the sidecar one more account while it serves (#431): its
// remote joins the combined one, and the S3 server restarts on it under the
// same key, so the Stores already made go on working.
func (pool *Pool) Add(ctx context.Context, account Account) error {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if !validID.MatchString(account.ID) || slices.Contains(pool.accounts, account.ID) {
		return fmt.Errorf("rclone: account ID %q is invalid or taken", account.ID)
	}
	if err := pool.sidecar.call(ctx, "config/create", createRequest(accountPrefix+account.ID, account.Type, account.Options), nil); err != nil {
		return fmt.Errorf("rclone: account %s: %w", account.ID, err)
	}
	pool.accounts = append(pool.accounts, account.ID)
	if err := pool.combine(ctx); err != nil {
		return err
	}
	if err := pool.sidecar.call(ctx, "serve/stop", map[string]string{"id": pool.serveID}, nil); err != nil {
		return err
	}
	pool.serveID = ""
	if err := pool.sidecar.call(ctx, "fscache/clear", map[string]any{}, nil); err != nil {
		return err // the S3 server would serve the old combined remote
	}
	return pool.serve(ctx)
}

// Stop ends the S3 server and deletes the remotes, at Lock. It goes on
// past a failure, so as much as can be is gone, and returns the first.
func (pool *Pool) Stop(ctx context.Context) error {
	var failed []error
	if pool.serveID != "" {
		failed = append(failed, pool.sidecar.call(ctx, "serve/stop", map[string]string{"id": pool.serveID}, nil))
	}
	for _, name := range append([]string{poolRemote}, prefixed(pool.accounts)...) {
		failed = append(failed, pool.sidecar.call(ctx, "config/delete", map[string]string{"name": name}, nil))
	}
	return errors.Join(failed...)
}

func prefixed(accounts []string) []string {
	var names []string
	for _, account := range accounts {
		names = append(names, accountPrefix+account)
	}
	return names
}

// call posts one rc command and decodes its answer into out, if not nil.
func (sidecar Sidecar) call(ctx context.Context, command string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(sidecar.RC, "/")+"/"+command, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.SetBasicAuth(sidecar.User, sidecar.Password)
	client := sidecar.Client
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("rclone: %s: %w", command, err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("rclone: %s: %w", command, err)
	}
	if response.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(answer, &failure) != nil || failure.Error == "" {
			failure.Error = response.Status
		}
		return fmt.Errorf("rclone: %s: %s", command, failure.Error)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer, out)
}
