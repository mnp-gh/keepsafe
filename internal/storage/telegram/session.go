package telegram

import (
	"context"
	"errors"
	"os"

	"github.com/gotd/td/session"

	"keepsafe/internal/atomicfile"
	"keepsafe/internal/keys"
	"keepsafe/internal/seal"
)

// sealedSession keeps the Telegram session on disk sealed under this
// backend's credential key, so it is unreadable while the Gateway is Locked
// (ADR-0005).
type sealedSession struct {
	path string
	key  seal.Keys
}

var sessionContext = seal.Context("telegram-session")

func (storage sealedSession) LoadSession(ctx context.Context) ([]byte, error) {
	sealed, err := os.ReadFile(storage.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, session.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	data, err := seal.OpenBytes(storage.key, sessionContext, sealed)
	if err == nil && storage.key.Outdated(sealed) {
		err = storage.StoreSession(ctx, data) // sealed again in the drive's newer format (#266)
	}
	return data, err
}

func (storage sealedSession) StoreSession(_ context.Context, data []byte) error {
	sealed, err := seal.Seal(storage.key, keys.Epoch, sessionContext, data)
	if err != nil {
		return err
	}
	return atomicfile.Write(storage.path, sealed)
}
