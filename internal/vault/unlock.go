package vault

import (
	"crypto/hpke"
	"errors"
	"fmt"
	"slices"
	"time"

	"obsignet/internal/guard"
	"obsignet/internal/keys"
	"obsignet/internal/session"
	"obsignet/internal/transport"
)

const (
	firstBackoff = time.Second
	maxBackoff   = 15 * time.Minute
)

var (
	// ErrNotInitialised means `obsignet init` has not been run.
	ErrNotInitialised = errors.New("vault: not initialised; run `obsignet init` first")
	// ErrAlreadyUnlocked means Unlock was called while Unlocked.
	ErrAlreadyUnlocked = errors.New("vault: already Unlocked")
	// ErrWrongPhrase means a well-formed Recovery Phrase of another drive. On
	// a two-root drive it names which phrase, A or B.
	ErrWrongPhrase = keys.ErrWrongKey
	// ErrMalformedPhrase means what was sent is not a Recovery Phrase, or not
	// one wrapped to the current Unlock Key.
	ErrMalformedPhrase = errors.New("vault: malformed Recovery Phrase")
	// ErrNoUnlockKey means the Unlock Key can't be read from disk.
	ErrNoUnlockKey = errors.New("vault: cannot read the Unlock Key")
)

// TooManyAttempts means the caller must wait before guessing again.
type TooManyAttempts struct{ Wait time.Duration }

func (err *TooManyAttempts) Error() string {
	return fmt.Sprintf("vault: too many failed attempts; wait %s", err.Wait.Round(time.Second))
}

// failure tracks one caller's wrong guesses.
type failure struct {
	count int
	until time.Time
}

// UnlockPublicKey is the Unlock Keys' public halves, A's then B's, which
// browsers wrap the Recovery Phrases to (ADR-0008, #247). They are read from
// disk each time, so `obsignet unlock-key rotate` takes effect at once.
func (vault *Vault) UnlockPublicKey() ([]byte, error) {
	unlockKeys, err := vault.unlockKeys()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoUnlockKey, err)
	}
	return transport.PublicKeys(unlockKeys), nil
}

// UnlockWrapped Unlocks with the Recovery Phrases wrapped to the Unlock Key for
// identity, the only form that passes through the reverse proxy (ADR-0008).
// caller names who is guessing, for the backoff.
func (vault *Vault) UnlockWrapped(wrapped []byte, identity, caller string) error {
	unlockKeys, err := vault.unlockKeys()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNoUnlockKey, err)
	}
	return vault.unlock(caller, func() ([]byte, error) {
		return transport.UnwrapRecoveryPhrases(unlockKeys, wrapped, identity)
	})
}

// Unlock Unlocks with the plain Recovery Phrases, A then B, as typed at `obsignet unlock`
// on the Gateway host.
func (vault *Vault) Unlock(phrase []byte, caller string) error {
	return vault.unlock(caller, func() ([]byte, error) { return phrase, nil })
}

// unlock Unlocks with the phrase phraseFrom gives. A phrase that can't be
// recovered counts as a wrong guess, like a wrong phrase. After each one the
// caller waits 1s, then 2s, 4s and so on up to 15 minutes.
func (vault *Vault) unlock(caller string, phraseFrom func() ([]byte, error)) error {
	if vault.keyChecks.Empty() {
		return ErrNotInitialised
	}
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.key != nil {
		return ErrAlreadyUnlocked
	}
	if wait := vault.waitFor(caller); wait > 0 {
		return &TooManyAttempts{wait}
	}

	var roots keys.MasterKeys
	phrase, err := phraseFrom()
	if err == nil {
		roots, err = keys.ParseRecoveryPhrases(phrase)
	}
	clear(phrase)
	if err == nil {
		err = vault.keyChecks.Verify(roots)
	}
	if err != nil {
		roots.Clear()
		vault.fail(caller)
		if errors.Is(err, keys.ErrWrongKey) {
			return err
		}
		return fmt.Errorf("%w: %v", ErrMalformedPhrase, err)
	}

	key := roots.Bytes()
	seedBytes, err := vault.transportSeeds(roots)
	var transportPairs []hpke.PrivateKey
	if err == nil {
		transportPairs, err = transportKeys(seedBytes)
	}
	var secret, seed *guard.Secret
	var sessions *session.Store
	if err == nil {
		secret, err = guard.NewSecret(key)
	}
	if err == nil {
		if seed, err = guard.NewSecret(seedBytes); err != nil {
			secret.Destroy()
		}
	}
	clear(seedBytes)
	if err == nil {
		if sessions, err = session.New(); err != nil {
			secret.Destroy()
			seed.Destroy()
		}
	}
	if err == nil {
		vault.connect(roots)
	}
	clear(key)
	roots.Clear()
	if err != nil {
		return fmt.Errorf("vault: cannot Unlock: %w", err)
	}
	delete(vault.failures, caller)
	vault.key, vault.seed = secret, seed
	vault.transport = transport.PublicKeys(transportPairs)
	vault.sessions = sessions
	return nil
}

// waitFor says how long caller must wait before guessing again. Callers hold mu.
func (vault *Vault) waitFor(caller string) time.Duration {
	if f := vault.failures[caller]; f != nil {
		return f.until.Sub(vault.now())
	}
	return 0
}

// fail doubles caller's wait after each wrong guess. Callers hold mu.
func (vault *Vault) fail(caller string) {
	f := vault.failures[caller]
	if f == nil {
		f = &failure{}
		vault.failures[caller] = f
	}
	wait := maxBackoff
	if f.count < 30 {
		wait = min(firstBackoff<<f.count, maxBackoff)
	}
	f.count++
	f.until = vault.now().Add(wait)
}

// transportSeeds are a drive's transport key pairs' seeds: derived from
// Master Key A on a drive not yet migrated, random and kept on disk on a
// two-root one (#247).
func (vault *Vault) transportSeeds(roots keys.MasterKeys) ([]byte, error) {
	if !roots.Two() || vault.twoRootKeys == nil {
		return roots.TransportSeed(), nil
	}
	return vault.twoRootKeys(roots)
}

// transportKeys are the key pairs from seeds, 32 bytes each.
func transportKeys(seeds []byte) ([]hpke.PrivateKey, error) {
	var pairs []hpke.PrivateKey
	for seed := range slices.Chunk(seeds, 32) {
		pair, err := keys.TransportKeyFrom(seed)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, pair)
	}
	return pairs, nil
}
