package vault

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"obsignet/internal/atomicfile"
	"obsignet/internal/keys"
)

type passkeyRecord struct {
	Version    int    `json:"v"`
	Secret     string `json:"secret"`
	Credential []byte `json:"credential"`
	Salt       []byte `json:"salt,omitempty"`
	Sealed     []byte `json:"sealed"`
}

const passkeyVersion = 4

type setPasskeyBody struct {
	passkeyRecord
	Phrase secretText `json:"phrase"`
}

// UnlockPasskey returns the stored record as JSON, Locked or not.
func (vault *Vault) UnlockPasskey() ([]byte, error) {
	saved, err := os.ReadFile(vault.passkeyPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return saved, err
}

// SetUnlockPasskey replaces the record, if its phrase opens this drive.
func (vault *Vault) SetUnlockPasskey(request Request) ([]byte, error) {
	var body setPasskeyBody
	defer func() { clear(body.Phrase) }()
	return vault.respond(request, &body, func(session opened) (any, error) {
		record := body.passkeyRecord
		vault.mu.Lock()
		checks := vault.keyChecks
		vault.mu.Unlock()
		switch {
		case session.by != "" || session.compartment:
			return nil, ErrForbidden
		case record.Version != passkeyVersion || len(record.Credential) == 0 || len(record.Credential) > 1023 || len(record.Sealed) < 22+32 || len(record.Sealed) > 1024,
			record.Secret == "prf" && len(record.Salt) != 32,
			record.Secret == "user-id" && len(record.Salt) != 0,
			record.Secret != "prf" && record.Secret != "user-id":
			return nil, ErrBadRequest
		}
		roots, err := keys.ParseRecoveryPhrases(body.Phrase)
		if err != nil {
			return nil, ErrBadRequest
		}
		err = checks.Verify(roots)
		roots.Clear()
		if err != nil {
			return nil, ErrWrongPhrase
		}
		saved, err := json.Marshal(record)
		if err != nil {
			return nil, err
		}
		return nil, atomicfile.Write(vault.passkeyPath, saved)
	})
}

// RemoveUnlockPasskey deletes the record, so only the typed phrase Unlocks.
func (vault *Vault) RemoveUnlockPasskey(request Request) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if session.by != "" || session.compartment {
			return nil, ErrForbidden
		}
		if err := os.Remove(vault.passkeyPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, nil
	})
}
