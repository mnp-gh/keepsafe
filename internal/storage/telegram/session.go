package telegram

import (
	"context"
	"errors"
	"os"

	"github.com/gotd/td/session"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
)

const sessionFile = "telegram-session"

type sealedSession struct {
	path string
	key  seal.Keys
}

var sessionContext = seal.Context("telegram-session")

func (storage sealedSession) LoadSession(_ context.Context) ([]byte, error) {
	data, err := seal.ReadFile(storage.path, storage.key, keys.Epoch, sessionContext)
	if errors.Is(err, os.ErrNotExist) {
		return nil, session.ErrNotFound
	}
	return data, err
}

func (storage sealedSession) StoreSession(_ context.Context, data []byte) error {
	return seal.WriteFile(storage.path, storage.key, keys.Epoch, sessionContext, data)
}
