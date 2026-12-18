// Package r2 is a Storage Backend on a Cloudflare R2 bucket, through its S3
// API. Each Store is a key prefix, and each object's ref is its key within
// the Store, which is its name (ADR-0011).
package r2

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"keepsafe/internal/atomicfile"
	"keepsafe/internal/keys"
	"keepsafe/internal/seal"
	"keepsafe/internal/storage"
)

// ErrNotLoggedIn means `keepsafe login mirror` has not been run for this drive.
var ErrNotLoggedIn = errors.New("r2: access key not entered; run `keepsafe login mirror`")

// Config is the "r2" section of the Gateway's config.
type Config struct {
	// AccountID is the Cloudflare account that owns Bucket.
	AccountID string `json:"account_id"`
	Bucket    string `json:"bucket"`
}

// Settings is a checked config, ready to connect on each Unlock.
type Settings struct {
	dataDir, endpoint, bucket string
	secure                    bool
}

// Configure checks the config section when the Gateway starts.
func Configure(dataDir string, section json.RawMessage) (Settings, error) {
	var cfg Config
	if err := json.Unmarshal(section, &cfg); err != nil {
		return Settings{}, fmt.Errorf("r2: config: %w", err)
	}
	if cfg.AccountID == "" || cfg.Bucket == "" {
		return Settings{}, errors.New("r2: config: account_id and bucket are required")
	}
	return Settings{dataDir: dataDir, endpoint: cfg.AccountID + ".r2.cloudflarestorage.com", bucket: cfg.Bucket, secure: true}, nil
}

// Backend is an R2 connection for one Unlocked period.
type Backend struct {
	settings Settings
	key      seal.Keys

	mu     sync.Mutex
	client *minio.Client // set while Run is connected
}

var (
	_ storage.Backend     = (*Backend)(nil)
	_ storage.Interactive = (*Backend)(nil)
)

// New prepares a connection whose access key on disk is sealed under
// credentialKey.
func (settings Settings) New(credentialKey seal.Keys) (*Backend, error) {
	return &Backend{settings: settings, key: credentialKey}, nil
}

// accessKey is what `keepsafe login mirror` seals on disk.
type accessKey struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

var accessKeyContext = seal.Context("r2-access-key")

func (backend *Backend) accessKeyPath() string {
	return filepath.Join(backend.settings.dataDir, "r2-access-key")
}

func (backend *Backend) connect(key accessKey) (*minio.Client, error) {
	return minio.New(backend.settings.endpoint, &minio.Options{
		Creds:        credentials.NewStaticV4(key.ID, key.Secret, ""),
		Secure:       backend.settings.secure,
		Region:       "auto",
		BucketLookup: minio.BucketLookupPath,
	})
}

// Run implements storage.Backend.
func (backend *Backend) Run(ctx context.Context, connected func(account string)) error {
	sealed, err := os.ReadFile(backend.accessKeyPath())
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotLoggedIn
	}
	if err != nil {
		return err
	}
	plain, err := seal.OpenBytes(backend.key, accessKeyContext, sealed)
	if err != nil {
		return err
	}
	if backend.key.Outdated(sealed) { // sealed again in the drive's newer format (#266)
		if sealed, err = seal.Seal(backend.key, keys.Epoch, accessKeyContext, plain); err == nil {
			err = atomicfile.Write(backend.accessKeyPath(), sealed)
		}
		if err != nil {
			return err
		}
	}
	var key accessKey
	if err := json.Unmarshal(plain, &key); err != nil {
		return err
	}
	client, err := backend.connect(key)
	if err != nil {
		return err
	}
	if err := checkBucket(ctx, client, backend.settings.bucket); err != nil {
		return err
	}
	backend.mu.Lock()
	backend.client = client
	backend.mu.Unlock()
	defer func() {
		backend.mu.Lock()
		backend.client = nil
		backend.mu.Unlock()
	}()
	connected(backend.settings.bucket)
	<-ctx.Done()
	return nil
}

func checkBucket(ctx context.Context, client *minio.Client, bucket string) error {
	exists, err := client.BucketExists(ctx, bucket)
	if err == nil && !exists {
		err = fmt.Errorf("r2: bucket %q not found", bucket)
	}
	return err
}

// Login implements storage.Interactive: it asks for an access key scoped to
// the bucket, checks it reaches the bucket, and leaves it sealed on disk.
func (backend *Backend) Login(ctx context.Context, in io.Reader, out io.Writer, readSecret func() (string, error)) error {
	fmt.Fprint(out, "R2 access key ID: ")
	id, err := bufio.NewReader(in).ReadString('\n')
	if err != nil {
		return err
	}
	fmt.Fprint(out, "R2 secret access key: ")
	secret, err := readSecret()
	fmt.Fprintln(out)
	if err != nil {
		return err
	}
	key := accessKey{ID: strings.TrimSpace(id), Secret: strings.TrimSpace(secret)}
	client, err := backend.connect(key)
	if err != nil {
		return err
	}
	if err := checkBucket(ctx, client, backend.settings.bucket); err != nil {
		return err
	}
	plain, err := json.Marshal(key)
	if err != nil {
		return err
	}
	sealed, err := seal.Seal(backend.key, keys.Epoch, accessKeyContext, plain)
	if err != nil {
		return err
	}
	return atomicfile.Write(backend.accessKeyPath(), sealed)
}

// Store implements storage.Backend. A Store needs no creating: it is a
// prefix, and exists once an object is put under it.
func (backend *Backend) Store(_ context.Context, name string) (storage.Store, error) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.client == nil {
		return nil, errors.New("r2: not connected")
	}
	return &store{client: backend.client, bucket: backend.settings.bucket, prefix: name + "/"}, nil
}

type store struct {
	client         *minio.Client
	bucket, prefix string
}

// Put implements storage.Store. Names are unique in a bucket, so putting a
// name again replaces that object.
func (store *store) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	_, err := store.client.PutObject(ctx, store.bucket, store.prefix+name, data, size, minio.PutObjectOptions{ContentType: "application/octet-stream"})
	return name, err
}

func (store *store) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, io.ErrUnexpectedEOF
	}
	if length == 0 {
		return []byte{}, nil
	}
	var options minio.GetObjectOptions
	if err := options.SetRange(offset, offset+length-1); err != nil {
		return nil, err
	}
	object, err := store.client.GetObject(ctx, store.bucket, store.prefix+ref, options)
	if err != nil {
		return nil, notFound(err)
	}
	defer object.Close()
	data := make([]byte, length)
	if _, err := io.ReadFull(object, data); err != nil {
		return nil, notFound(err)
	}
	return data, nil
}

func notFound(err error) error {
	if minio.ToErrorResponse(err).Code == minio.NoSuchKey {
		return storage.ErrNotFound
	}
	return err
}

// Delete implements storage.Store. Deleting a missing key succeeds in S3.
// shortcut: one request per object; use DeleteObjects if purges get large.
func (store *store) Delete(ctx context.Context, refs ...string) error {
	for _, ref := range refs {
		if err := store.client.RemoveObject(ctx, store.bucket, store.prefix+ref, minio.RemoveObjectOptions{}); err != nil {
			return err
		}
	}
	return nil
}

func (store *store) List(ctx context.Context) ([]storage.Object, error) {
	var list []storage.Object
	var failed error
	for object := range store.client.ListObjects(ctx, store.bucket, minio.ListObjectsOptions{Prefix: store.prefix, Recursive: true}) {
		if object.Err != nil {
			failed = cmp.Or(failed, object.Err) // keep draining, as minio-go requires
			continue
		}
		name := strings.TrimPrefix(object.Key, store.prefix)
		list = append(list, storage.Object{Ref: name, Name: name, Size: object.Size, Created: object.LastModified})
	}
	return list, failed
}
