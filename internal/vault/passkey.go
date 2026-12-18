package vault

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"keepsafe/internal/atomicfile"
	"keepsafe/internal/keys"
)

// passkeyRecord is the Recovery Phrase sealed in the browser under a
// passkey's PRF secret (ADR-0013). The Gateway can't open it.
type passkeyRecord struct {
	Version    int    `json:"v,omitempty"` // 3: both Recovery Phrases (#246); 2: bound to identity and drive too (#206); 0: credential ID only
	Credential []byte `json:"credential"`  // the passkey's credential ID
	Salt       []byte `json:"salt"`        // the PRF input
	Sealed     []byte `json:"sealed"`      // AES-256-GCM nonce, then ciphertext
}

// setPasskeyBody is a new record, with the phrase it seals so the Gateway
// can check it opens this drive.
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
		checks := vault.keyChecks // Master Key B may change it (#265)
		vault.mu.Unlock()
		switch {
		case session.by != "" || session.compartment:
			return nil, ErrForbidden
		case record.Version != 1+checks.Phrases() || len(record.Credential) == 0 || len(record.Credential) > 1023 || len(record.Salt) != 32 || len(record.Sealed) < 12+16 || len(record.Sealed) > 1024:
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
