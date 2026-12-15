package vault

import (
	"context"

	"keepsafe/internal/journal"
)

// settingsBody is a space's settings, as read and as set.
type settingsBody struct {
	Asking string `json:"asking"` // journal.AskAlways or journal.AskOptional
}

// Settings answers the settings of the drive, or of the Compartment the
// request names.
func (vault *Vault) Settings(request Request) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		return settingsBody{session.files.Asking()}, nil
	})
}

// SetSettings changes them; only the Owner may.
func (vault *Vault) SetSettings(ctx context.Context, request Request) ([]byte, error) {
	var body settingsBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case body.Asking != journal.AskAlways && body.Asking != journal.AskOptional:
			return nil, ErrBadRequest
		}
		return nil, session.files.SetAsking(ctx, body.Asking)
	})
}
