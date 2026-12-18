package vault

import (
	"errors"
	"strings"

	"keepsafe/internal/guard"
	"keepsafe/internal/keys"
)

// confirmWords is how many words of phrase B the Owner types back before it
// takes effect.
const confirmWords = 3

// ErrNoKeyB means there is no new Master Key B to confirm, or the drive
// already has one.
var ErrNoKeyB = errors.New("vault: no Master Key B waiting to be confirmed")

// keyBBody is a new phrase B, shown once.
type keyBBody struct {
	Phrase string `json:"phrase"`
}

// confirmKeyBBody is the words of phrase B the Owner typed back, by position
// from 1.
type confirmKeyBBody struct {
	Words map[int]string `json:"words"`
}

// NewKeyB makes Master Key B for a drive not yet migrated (#265) and answers
// phrase B, sealed to the Owner's session. It takes effect only once
// ConfirmKeyB has the Owner's words; asking again replaces it.
func (vault *Vault) NewKeyB(request Request) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if session.by != "" || session.compartment {
			return nil, ErrForbidden
		}
		phrase, err := vault.NewKeyBLocal()
		return keyBBody{phrase}, err
	})
}

// ConfirmKeyB makes Master Key B take effect, if the words the Owner typed
// back match phrase B.
func (vault *Vault) ConfirmKeyB(request Request) ([]byte, error) {
	var body confirmKeyBBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if session.by != "" || session.compartment {
			return nil, ErrForbidden
		}
		return nil, vault.ConfirmKeyBLocal(body.Words)
	})
}

// NewKeyBLocal is NewKeyB for `keepsafe migrate` over the control socket.
func (vault *Vault) NewKeyBLocal() (string, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	switch {
	case vault.key == nil:
		return "", ErrLocked
	case vault.keyChecks.Phrases() == 2:
		return "", ErrNoKeyB
	}
	keyB := keys.NewMasterKey()
	defer clear(keyB[:])
	secret, err := guard.NewSecret(keyB[:])
	if err != nil {
		return "", err
	}
	if vault.keyB != nil {
		vault.keyB.Destroy()
	}
	vault.keyB = secret
	return keyB.RecoveryPhrase(), nil
}

// ConfirmKeyBLocal is ConfirmKeyB for `keepsafe migrate`. It writes the key
// checks, so Unlock needs both phrases from now on, and reopens the drive
// under both roots without ending any session: new writes are format 2, and
// what was sealed before still opens under A.
func (vault *Vault) ConfirmKeyBLocal(words map[int]string) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	switch {
	case vault.key == nil:
		return ErrLocked
	case vault.keyB == nil:
		return ErrNoKeyB
	}
	roots := keys.MasterKeysFrom(vault.key.Bytes())
	roots.B, roots.Two = keys.MasterKey(vault.keyB.Bytes()), true
	defer roots.Clear()
	phrase := strings.Fields(roots.B.RecoveryPhrase())
	if len(words) < confirmWords {
		return ErrWrongPhrase
	}
	for position, word := range words {
		if position < 1 || position > len(phrase) || !strings.EqualFold(strings.TrimSpace(word), phrase[position-1]) {
			return ErrWrongPhrase
		}
	}

	checks := keys.SealKeyChecks(roots)
	if err := vault.writeKeyChecks(checks); err != nil {
		return err
	}
	key := roots.Bytes()
	defer clear(key)
	secret, err := guard.NewSecret(key)
	if err != nil {
		return err
	}
	vault.keyChecks = checks
	vault.key.Destroy()
	vault.key = secret
	vault.keyB.Destroy()
	vault.keyB = nil
	vault.closeDrive()
	vault.connect(roots)
	return nil
}
