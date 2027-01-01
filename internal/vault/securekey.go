package vault

import (
	"context"
	"crypto/hpke"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"obsignet/internal/compartment"
	"obsignet/internal/guard"
	"obsignet/internal/keys"
	"obsignet/internal/seal"
	"obsignet/internal/transport"
)

var (
	// ErrNoKeyC means there is no new Master Key C to confirm, the drive
	// already has one, or it has none yet to open secure Compartments with.
	ErrNoKeyC = errors.New("vault: no Master Key C for this")
	// ErrNeedsKeyB means a drive not yet migrated asked for Master Key C,
	// which only a two-root drive can have.
	ErrNeedsKeyB = errors.New("vault: add Recovery Phrase B before phrase C")
	// ErrSecureClosed means a secure Compartment was asked for while phrase
	// C has not been given since the last Unlock, or was closed.
	ErrSecureClosed = errors.New("vault: the secure Compartments are closed; type phrase C to open them")
	// ErrNeedsSecure means a request about a secure Compartment came sealed
	// with the Session Secret, or its session has no secure transport
	// secret yet: the browser runs the secure handoff and asks again (#310).
	ErrNeedsSecure = errors.New("vault: seal this with a secure transport secret")
)

// keyCBody carries phrase C between the browser and the Gateway: the
// handoff's encapsulations when the browser asks for a new phrase, and the
// phrase sealed with seal suite 2 either way (#250).
type keyCBody struct {
	Handoff []byte `json:"handoff,omitempty"`
	Phrase  []byte `json:"phrase,omitempty"`
}

// NewKeyC makes Master Key C, with the drive's first secure Compartment
// (#299), and answers phrase C sealed under a fresh handoff with the
// transport key pairs, inside the session's sealing. It takes effect only
// once ConfirmKeyC has the Owner's words; asking again replaces it.
func (vault *Vault) NewKeyC(request Request) ([]byte, error) {
	var body keyCBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if session.by != "" || session.compartment {
			return nil, ErrForbidden
		}
		handoff, err := vault.receivePhraseC(body.Handoff, request.Email)
		if err != nil {
			return nil, err
		}
		defer handoff.Clear()
		phrase, err := vault.NewKeyCLocal()
		if err != nil {
			return nil, err
		}
		sealed, err := transport.SealPhraseC(handoff, request.Email, transport.Download, []byte(phrase))
		return keyCBody{Phrase: sealed}, err
	})
}

// receivePhraseC is the Gateway's end of a phrase C handoff.
func (vault *Vault) receivePhraseC(encs []byte, identity string) (keysOut seal.Keys, err error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.seed == nil {
		return seal.Keys{}, ErrLocked
	}
	pairs, err := transportKeys(vault.seed.Bytes())
	if err != nil {
		return seal.Keys{}, err
	}
	keysOut, err = transport.ReceivePhraseCHandoff(pairs, encs, identity)
	if errors.Is(err, transport.ErrKeys) {
		return seal.Keys{}, ErrNeedsKeyB
	}
	if err != nil {
		return seal.Keys{}, ErrBadRequest
	}
	return keysOut, nil
}

// ConfirmKeyC makes Master Key C take effect, if the words the Owner typed
// back match phrase C. The secure Compartments are then open.
func (vault *Vault) ConfirmKeyC(request Request) ([]byte, error) {
	var body confirmKeyBBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if session.by != "" || session.compartment {
			return nil, ErrForbidden
		}
		return nil, vault.ConfirmKeyCLocal(body.Words)
	})
}

// OpenSecure opens the secure Compartments with phrase C, wrapped by the
// browser with transport.WrapPhraseC. Wrong guesses wait as at Unlock.
func (vault *Vault) OpenSecure(request Request) ([]byte, error) {
	var body keyCBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if session.by != "" || session.compartment {
			return nil, ErrForbidden
		}
		err := vault.openSecure(request.Email, func(pairs []hpke.PrivateKey) ([]byte, error) {
			return transport.UnwrapPhraseC(pairs, body.Phrase, request.Email)
		})
		if err == nil {
			vault.openClosed(vault.periodNow())
		}
		return nil, err
	})
}

// SecureKeys keeps a secure transport secret for the session, the Owner's or
// a Guest's, handed off with transport.NewSecureHandoff while the secure
// Compartments are open (#310). Each session runs its own; none is given
// while closed.
func (vault *Vault) SecureKeys(request Request) ([]byte, error) {
	var body keyCBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if session.compartment {
			return nil, ErrForbidden
		}
		vault.mu.Lock()
		seed, open, sessions := vault.seed, vault.keyC != nil, vault.sessions
		var pairs []hpke.PrivateKey
		var err error
		if seed != nil {
			pairs, err = transportKeys(seed.Bytes())
		}
		vault.mu.Unlock()
		switch {
		case seed == nil || sessions == nil:
			return nil, ErrLocked
		case !open:
			return nil, ErrSecureClosed
		case err != nil:
			return nil, err
		}
		secret, err := transport.OpenSecureHandoff(pairs, body.Handoff, request.Email)
		if errors.Is(err, transport.ErrKeys) {
			return nil, ErrNeedsKeyB
		}
		if err != nil {
			return nil, ErrBadRequest
		}
		defer clear(secret)
		return nil, sessions.SetSecure(request.Session, request.Email, secret)
	})
}

// CloseSecure closes the secure Compartments and wipes Master Key C.
func (vault *Vault) CloseSecure(request Request) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		if session.by != "" || session.compartment {
			return nil, ErrForbidden
		}
		vault.CloseSecureLocal()
		return nil, nil
	})
}

// NewKeyCLocal makes Master Key C for `obsignet key-c` over the control
// socket, so phrase C never passes through Cloudflare, and answers it as
// C1 and C2, one per line.
func (vault *Vault) NewKeyCLocal() (string, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	switch {
	case vault.key == nil:
		return "", ErrLocked
	case vault.keyChecks.Phrases() != 2:
		return "", ErrNeedsKeyB
	case vault.keyChecks.C != nil:
		return "", ErrNoKeyC
	}
	keyC := keys.NewMasterKeyC()
	defer keyC.Clear()
	secret, err := guard.NewSecret(keyC[:])
	if err != nil {
		return "", err
	}
	if vault.newKeyC != nil {
		vault.newKeyC.Destroy()
	}
	vault.newKeyC = secret
	return keyC.RecoveryPhrases(), nil
}

// ConfirmKeyCLocal is ConfirmKeyC for `obsignet key-c`. It writes
// key-check-c and leaves the secure Compartments open with C.
func (vault *Vault) ConfirmKeyCLocal(words map[int]string) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	switch {
	case vault.key == nil:
		return ErrLocked
	case vault.newKeyC == nil:
		return ErrNoKeyC
	}
	keyC := keys.MasterKeyC(vault.newKeyC.Bytes())
	defer keyC.Clear()
	if !typedBack(keyC.Words(), words) {
		return ErrWrongPhrase
	}
	check, err := keys.SealKeyCheckC(keyC)
	if err != nil {
		return err
	}
	if err := vault.writeKeyCheckC(check); err != nil {
		return err
	}
	vault.keyChecks.C = check
	vault.closeSecure()
	vault.keyC, vault.newKeyC = vault.newKeyC, nil
	return nil
}

// typedBack says the Owner typed back at least confirmWords words of
// phrase, all right, by position from 1.
func typedBack(phrase []string, words map[int]string) bool {
	if len(words) < confirmWords {
		return false
	}
	for position, word := range words {
		if position < 1 || position > len(phrase) || !strings.EqualFold(strings.TrimSpace(word), phrase[position-1]) {
			return false
		}
	}
	return true
}

// OpenSecureLocal is OpenSecure for `obsignet open-secure`, with the plain
// phrase C typed on the Gateway host. Clear phrase after.
func (vault *Vault) OpenSecureLocal(phrase []byte, caller string) error {
	err := vault.openSecure(caller, func([]hpke.PrivateKey) ([]byte, error) { return phrase, nil })
	if err == nil {
		vault.openClosed(vault.periodNow())
	}
	return err
}

// openSecure checks phrase C against key-check-c and keeps it, so the
// secure Compartments open. After a wrong guess caller waits, as at Unlock.
func (vault *Vault) openSecure(caller string, phraseFrom func([]hpke.PrivateKey) ([]byte, error)) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	switch {
	case vault.key == nil:
		return ErrLocked
	case vault.keyChecks.C == nil:
		return ErrNoKeyC
	}
	if wait := vault.waitFor(caller); wait > 0 {
		return &TooManyAttempts{wait}
	}
	pairs, err := transportKeys(vault.seed.Bytes())
	if err != nil {
		return err
	}
	phrase, err := phraseFrom(pairs)
	var keyC keys.MasterKeyC
	if err == nil {
		keyC, err = keys.ParseRecoveryPhraseC(phrase)
	}
	clear(phrase)
	defer keyC.Clear()
	if err == nil {
		err = keys.VerifyKeyCheckC(keyC, vault.keyChecks.C)
	}
	if err != nil {
		vault.fail(caller)
		if errors.Is(err, keys.ErrWrongKey) {
			return err
		}
		return fmt.Errorf("%w: %v", ErrMalformedPhrase, err)
	}
	delete(vault.failures, caller)
	if vault.keyC != nil {
		return nil // already open
	}
	secret, err := guard.NewSecret(keyC[:])
	if err != nil {
		return err
	}
	vault.keyC = secret
	return nil
}

// periodNow is this Unlocked period, or nil while Locked.
func (vault *Vault) periodNow() context.Context {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	return vault.current().period
}

// openClosed opens the secure Compartments found Closed, once Master Key C
// is given. One that won't open is logged and stays Closed.
func (vault *Vault) openClosed(ctx context.Context) {
	vault.mu.Lock()
	u := vault.current()
	closed, period := u.closed, u.period
	if vault.keyC == nil || ctx == nil || period != ctx || len(closed) == 0 {
		vault.mu.Unlock()
		return
	}
	key := vault.masterKey().WithC(keys.MasterKeyC(vault.keyC.Bytes()))
	u.closed = nil
	vault.mu.Unlock()
	defer key.Clear()
	var still []compartment.Closed
	for _, each := range closed {
		opened, err := compartment.OpenClosed(ctx, key, vault.local(key), each)
		if err != nil {
			log.Printf("secure Compartment %s: %v", each.ID, err)
			still = append(still, each)
			continue
		}
		each := vault.openSpace(ctx, opened) // until Lock, or closeSecure
		vault.mu.Lock()
		if u = vault.current(); u.period == ctx {
			u.compartments = append(u.compartments, each)
		}
		vault.mu.Unlock()
		go vault.placeJournals(ctx, []*space{each})
	}
	vault.mu.Lock()
	if u = vault.current(); u.period == ctx {
		u.closed = append(u.closed, still...)
	}
	vault.mu.Unlock()
}

// CloseSecureLocal closes the secure Compartments and wipes Master Key C.
// It is safe to call when they are closed.
func (vault *Vault) CloseSecureLocal() {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	vault.closeSecure()
}

// closeSecure wipes Master Key C and closes the secure Compartments: their
// background work and Staging stop, and they are listed Closed again.
// Callers hold mu.
func (vault *Vault) closeSecure() {
	if vault.sessions != nil {
		vault.sessions.CloseSecure()
	}
	if vault.keyC != nil {
		vault.keyC.Destroy()
		vault.keyC = nil
	}
	vault.current().closeSecure()
}

func (u *unlocked) closeSecure() {
	u.compartments = slices.DeleteFunc(u.compartments, func(each *space) bool {
		if !each.Secure() {
			return false
		}
		each.stop()
		each.Staging.Close()
		u.closed = append(u.closed, each.Closed())
		return true
	})
}

// secureState is what Status says of the secure Compartments: "" on a drive
// without Master Key C, else "open" or "closed". Callers hold mu.
func (vault *Vault) secureState() string {
	switch {
	case vault.keyChecks.C == nil:
		return ""
	case vault.keyC != nil:
		return "open"
	}
	return "closed"
}
