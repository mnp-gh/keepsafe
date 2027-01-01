package rclone

import (
	"context"
	"errors"
	"fmt"

	"github.com/minio/minio-go/v7"
)

// JournalReserve is kept free on each Journal Account, so the Journal can
// always be written even once files have filled the rest.
const JournalReserve = 1 << 30

// Room is how much more the Gateway may put on an account. A service that
// reports its free room says it (operations/about). A bucket that doesn't
// is given size, its free-tier size in bytes, less what is stored in it.
// A Journal Account keeps JournalReserve back.
func (pool *Pool) Room(ctx context.Context, account string, size int64, journal bool) (int64, error) {
	var free int64
	if size > 0 {
		used, err := pool.used(ctx, account)
		if err != nil {
			return 0, err
		}
		free = size - used
	} else {
		var about struct {
			Free *int64 `json:"free"`
		}
		if err := pool.sidecar.call(ctx, "operations/about", map[string]string{"fs": accountPrefix + account + ":"}, &about); err != nil {
			return 0, err
		}
		if about.Free == nil {
			return 0, fmt.Errorf("rclone: account %s reports no free room; give it a size_gb", account)
		}
		free = *about.Free
	}
	if journal {
		free -= JournalReserve
	}
	return max(free, 0), nil
}

// used adds up everything in the account's bucket.
func (pool *Pool) used(ctx context.Context, account string) (int64, error) {
	var used int64
	var failed error
	for object := range pool.client.ListObjects(ctx, account, minio.ListObjectsOptions{Recursive: true}) {
		if object.Err != nil {
			failed = errors.Join(failed, object.Err) // keep draining, as minio-go requires
			continue
		}
		used += object.Size
	}
	return used, failed
}
