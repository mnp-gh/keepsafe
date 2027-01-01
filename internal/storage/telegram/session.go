package telegram

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/gotd/td/session"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
)

const (
	sessionFile = "telegram-session"
	removedFile = "telegram-removed"
)

// Remove forgets today's Telegram on the Gateway for good, once the Owner
// has removed it (#545): a note that it is removed is left in dataDir, and
// its sealed session is deleted.
func Remove(dataDir string) error {
	if err := os.WriteFile(filepath.Join(dataDir, removedFile), nil, 0o600); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dataDir, sessionFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Removed says whether Remove has been done in dataDir, so the Gateway
// runs without today's Telegram.
func Removed(dataDir string) bool {
	_, err := os.Stat(filepath.Join(dataDir, removedFile))
	return err == nil
}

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
