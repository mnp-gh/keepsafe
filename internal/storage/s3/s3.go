// Package s3 is a Store on an S3 bucket: each Store is a key prefix, and
// each object's ref is its key within the Store, which is its name
// (ADR-0011). The R2 Mirror and the rclone sidecar's Storage Accounts
// (ADR-0017) both use it.
package s3

import (
	"cmp"
	"context"
	"io"
	"strings"

	"github.com/minio/minio-go/v7"

	"keepsafe/internal/storage"
)

// NewStore is the Store under prefix (with no trailing slash) in bucket.
// A Store needs no creating: it exists once an object is put under it.
func NewStore(client *minio.Client, bucket, prefix string) storage.Store {
	return &store{client: client, bucket: bucket, prefix: prefix + "/"}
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
