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
	key  []byte
}

var sessionContext = seal.Context("telegram-session")

func (storage sealedSession) LoadSession(context.Context) ([]byte, error) {
	sealed, err := os.ReadFile(storage.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, session.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return seal.OpenBytes(seal.Keys{V1: storage.key}, sessionContext, sealed)
}

func (storage sealedSession) StoreSession(_ context.Context, data []byte) error {
	sealed, err := seal.Seal(seal.Keys{V1: storage.key}, keys.Epoch, sessionContext, data)
	if err != nil {
		return err
	}
	return atomicfile.Write(storage.path, sealed)
}
