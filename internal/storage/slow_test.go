package storage_test

import (
	"context"
	"errors"
	"io"
	"time"

	"obsignet/internal/storage/storagetest"
)

type slow struct {
	*storagetest.Named
	takes time.Duration
	fails bool
}

func (store slow) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	time.Sleep(store.takes)
	if store.fails {
		return "", errors.New("refused")
	}
	return store.Named.Put(ctx, name, data, size)
}
