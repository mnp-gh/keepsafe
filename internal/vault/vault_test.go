package vault

import (
	"bytes"
	"context"
	"crypto/hpke"
	"errors"
	"io"
	"obsignet/internal/keys/keystest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
	"obsignet/internal/transport"
)

// owner is the identity every test browser wraps for.
const owner = "Owner@Example.com"

type testVault struct {
	*Vault
	master     keys.MasterKeys
	unlockKey  hpke.PrivateKey
	unlockKeyB hpke.PrivateKey // made, with the transport seeds, at the first two-root Unlock
	seeds      []byte          // the transport key pairs' seeds kept "on disk" (#247)
	clock      time.Time
	staging    string // the staging directory
}

func newVault(t *testing.T) *testVault {
	t.Helper()
	key := keys.NewMasterKeys()
	unlockKey, err := keys.NewUnlockKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := stagingDir(t)
	v := &testVault{master: key, unlockKey: unlockKey, clock: time.Unix(1_000_000, 0), staging: filepath.Join(dir, "staging")}
	v.Vault = New(Config{
		KeyChecks: keys.SealKeyChecks(key),
		UnlockKeys: func() ([]hpke.PrivateKey, error) {
			if v.unlockKeyB == nil {
				return []hpke.PrivateKey{v.unlockKey}, nil
			}
			return []hpke.PrivateKey{v.unlockKey, v.unlockKeyB}, nil
		},
		TwoRootKeys: func(keys.MasterKeys) ([]byte, error) {
			if v.seeds == nil {
				a, b := keys.NewTransportSeeds()
				v.seeds = append(a, b...)
				v.unlockKeyB, _ = keys.NewUnlockKey()
			}
			return bytes.Clone(v.seeds), nil
		},
		NewStaging: func(key keys.MasterKeys, compartment string) (*staging.Staging, error) {
			if compartment != "" {
				return staging.Open(filepath.Join(dir, "compartments", compartment, "staging"), 1<<30, key)
			}
			return staging.Open(filepath.Join(dir, "staging"), 1<<30, key)
		},
		CompartmentsDir: filepath.Join(dir, "compartments"),
	})
	v.now = func() time.Time { return v.clock }
	t.Cleanup(v.Lock)
	return v
}

// stagingDir is a staging directory removed after the test. Background work
// may still be finishing when the test Locks, so removing it retries for a
// moment, where t.TempDir would fail.
func stagingDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "staging-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 100 {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Errorf("cannot remove %s", dir)
	})
	return dir
}

// unlock Unlocks as a browser does: the phrase wrapped to the Unlock Key for
// the Owner's identity, from caller.
func (v *testVault) unlock(phrase, caller string) error {
	return v.unlockAs(owner, phrase, caller)
}

// unlockAs wraps the phrase for wrappedFor, as a browser would, and sends it
// in a request from the Owner.
func (v *testVault) unlockAs(wrappedFor, phrase, caller string) error {
	public, _ := v.UnlockPublicKey()
	wrapped, err := transport.WrapRecoveryPhrases(public, phrase, wrappedFor)
	if err != nil {
		panic(err)
	}
	return v.UnlockWrapped(wrapped, owner, caller)
}

func TestStartsLocked(t *testing.T) {
	v := newVault(t)
	if status := v.Status(); !status.Locked || status.Storage != "disconnected" || status.Index != "not loaded" {
		t.Errorf("Status = %+v", status)
	}
	if _, err := v.TransportPublicKey(); !errors.Is(err, ErrLocked) {
		t.Errorf("transport key while Locked: %v", err)
	}
}

func TestUnlockThenLock(t *testing.T) {
	v := newVault(t)
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	if v.Status().Locked {
		t.Error("still Locked")
	}
	pairs, _ := transportKeys(v.seeds)
	if got, err := v.TransportPublicKey(); err != nil || len(pairs) != 2 || !bytes.Equal(got, transport.PublicKeys(pairs)) {
		t.Errorf("transport keys while Unlocked: not the two random pairs, %v", err)
	}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); !errors.Is(err, ErrAlreadyUnlocked) {
		t.Errorf("second Unlock: %v", err)
	}

	v.Lock()
	if v.key != nil || v.sessions != nil || !v.Status().Locked {
		t.Error("Master Key or sessions kept after Lock")
	}
	if _, err := v.TransportPublicKey(); !errors.Is(err, ErrLocked) {
		t.Errorf("transport key after Lock: %v", err)
	}
}

func TestUnlockRefuses(t *testing.T) {
	v := newVault(t)
	wrongDrive := keys.NewMasterKeys().RecoveryPhrases()
	for name, test := range map[string]struct {
		attempt func() error
		want    error
	}{
		"another drive's phrase": {func() error { return v.unlock(wrongDrive, "a") }, keys.ErrWrongKey},
		"malformed phrase":       {func() error { return v.unlock("abandon abandon", "b") }, ErrMalformedPhrase},
		"plain phrase":           {func() error { return v.UnlockWrapped([]byte(v.master.RecoveryPhrases()), owner, "c") }, ErrMalformedPhrase},
		"wrong identity":         {func() error { return v.unlockAs("someone@example.com", v.master.RecoveryPhrases(), "d") }, ErrMalformedPhrase},
	} {
		if err := test.attempt(); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
	if !v.Status().Locked {
		t.Error("Unlocked by a bad attempt")
	}
}

func TestFailedUnlocksBackOffPerCaller(t *testing.T) {
	v := newVault(t)
	wrong := keys.NewMasterKeys().RecoveryPhrases()
	var tooMany *TooManyAttempts

	v.unlock(wrong, "a") // wait is now 1s
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); !errors.As(err, &tooMany) || tooMany.Wait != time.Second {
		t.Errorf("right phrase during backoff: %v", err)
	}
	v.clock = v.clock.Add(1100 * time.Millisecond)
	v.unlock(wrong, "a") // wait is now 2s
	v.clock = v.clock.Add(1100 * time.Millisecond)
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); !errors.As(err, &tooMany) {
		t.Errorf("backoff did not double: %v", err)
	}
	if err := v.unlock(v.master.RecoveryPhrases(), "b"); err != nil {
		t.Errorf("another caller was held back: %v", err)
	}
}

func TestUnlockBeforeInit(t *testing.T) {
	v := New(Config{UnlockKeys: func() ([]hpke.PrivateKey, error) { return nil, os.ErrNotExist }})
	if err := v.Unlock([]byte("x"), "a"); !errors.Is(err, ErrNotInitialised) {
		t.Errorf("Unlock = %v", err)
	}
	if _, err := v.UnlockPublicKey(); !errors.Is(err, ErrNoUnlockKey) {
		t.Errorf("UnlockPublicKey = %v", err)
	}
}

func TestUnlockKeyRotatesAtOnce(t *testing.T) {
	v := newVault(t)
	if got, _ := v.UnlockPublicKey(); !bytes.Equal(got, v.unlockKey.PublicKey().Bytes()) {
		t.Fatal("not the Unlock Key")
	}
	old := v.unlockKey.PublicKey().Bytes()
	v.unlockKey, _ = keys.NewUnlockKey() // what `obsignet unlock-key rotate` does on disk
	if got, _ := v.UnlockPublicKey(); bytes.Equal(got, old) {
		t.Error("still the replaced key")
	}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Errorf("Unlock with the new key: %v", err)
	}
}

func TestUnlockWithAPlainPhrase(t *testing.T) {
	v := newVault(t)
	if err := v.Unlock([]byte(v.master.RecoveryPhrases()), "local"); err != nil || v.Status().Locked {
		t.Errorf("Unlock = %v", err)
	}
}

// fakeBackend is an in-memory Storage Account that says when it connects
// and disconnects.
type fakeBackend struct {
	storagetest.Backend
	connected chan struct{}
	stopped   chan struct{}
	hold      atomic.Pointer[chan struct{}] // if set, uploads wait until it is closed
}

func (fake *fakeBackend) Store(ctx context.Context, name string) (storage.Store, error) {
	store, err := fake.Backend.Store(ctx, name)
	return heldStore{store, fake}, err
}

// heldStore keeps Versions Staged while the test holds uploads.
type heldStore struct {
	storage.Store
	fake *fakeBackend
}

func (store heldStore) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	if hold := store.fake.hold.Load(); hold != nil {
		<-*hold
	}
	return store.Store.Put(ctx, name, data, size)
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{connected: make(chan struct{}), stopped: make(chan struct{})}
}

func (fake *fakeBackend) Run(ctx context.Context, connected func(account string)) error {
	connected("storage_account")
	close(fake.connected)
	<-ctx.Done()
	close(fake.stopped)
	return nil
}

func TestConnectsOnUnlockAndDisconnectsOnLock(t *testing.T) {
	v := newVault(t)
	fake := newFakeBackend()
	var madeWith keys.MasterKeys
	v.newBackend = func(key keys.MasterKeys) storage.Backend {
		madeWith = key
		return fake
	}

	v.unlock(v.master.RecoveryPhrases(), "a")
	<-fake.connected
	if madeWith != v.master {
		t.Error("backend not made with the Master Key")
	}
	if status := v.Status(); status.Storage != "connected as storage_account" || status.Index != "ready" {
		t.Errorf("Unlocked Status = %+v", status)
	}
	if names := fake.Names(); len(names) != 2 {
		t.Errorf("Stores %v; want the Content and Journal Stores made on the first Unlock", names)
	}

	v.Lock()
	<-fake.stopped
	if status := v.Status(); status.Storage != "disconnected" || v.current().drive != nil {
		t.Errorf("after Lock: %+v, drive kept: %v", status, v.current().drive != nil)
	}
}

func TestStagedVersionsAreStoredAfterTheNextUnlock(t *testing.T) {
	v := newVault(t)
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	v.unlock(v.master.RecoveryPhrases(), "a")
	<-fake.connected
	stopped := fake.stopped

	// Stage a file the worker can't reach: Lock first, then commit to a
	// Staging opened on the same disk, as a restart leaves it.
	withStaging := v.current().files
	v.Lock()
	<-stopped
	if _, err := withStaging.NewFile(v.master, "", "a.txt", 1, nil, false, ""); !errors.Is(err, staging.ErrClosed) {
		t.Fatalf("Staging after Lock: %v, want ErrClosed", err)
	}
	offline, err := v.newStaging(v.master, "")
	if err != nil {
		t.Fatal(err)
	}
	upload, _ := offline.Begin(v.master, staging.Version{Entry: "f", New: true, Name: "a.txt"}, 5, nil)
	upload.Write([]byte("hello"))
	if err := upload.Commit(); err != nil {
		t.Fatal(err)
	}
	offline.Close()

	fake.connected, fake.stopped = make(chan struct{}), make(chan struct{})
	v.unlock(v.master.RecoveryPhrases(), "a")
	<-fake.connected
	deadline := time.Now().Add(5 * time.Second)
	for {
		v.mu.Lock()
		opened := v.current().drive
		v.mu.Unlock()
		left, _ := os.ReadDir(v.staging)
		if entry, ok := opened.Index.Entry("f"); ok && len(entry.Versions) == 1 && len(left) == 1 { // only the manifest
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Staged Version was not Stored after Unlock")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUnlockTwoRootDrive(t *testing.T) {
	v := newVault(t)
	roots := keys.NewMasterKeys()
	v.keyChecks = keys.SealKeyChecks(roots)
	a, b := roots.A.RecoveryPhrase(), roots.B.RecoveryPhrase()
	other := keys.NewMasterKey().RecoveryPhrase()
	if v.Status().Phrases != 2 {
		t.Errorf("Phrases = %d", v.Status().Phrases)
	}
	for name, test := range map[string]struct {
		phrases string
		want    error
	}{
		"wrong A": {other + "\n" + b, keys.ErrWrongKeyA},
		"wrong B": {a + "\n" + other, keys.ErrWrongKeyB},
		"A alone": {a, ErrMalformedPhrase},
	} {
		if err := v.unlock(test.phrases, name); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
	if err := v.unlock(a+"\n"+b, "right"); err != nil || v.Status().Locked {
		t.Fatalf("Unlock = %v", err)
	}
}

func TestOldDriveRefusesTwoPhrases(t *testing.T) {
	v := newVault(t)
	v1, _ := keystest.SealKeyCheckV1(v.master.A)
	v.keyChecks = keys.KeyChecks{V1: v1}
	if v.Status().Phrases != 1 {
		t.Errorf("Phrases = %d", v.Status().Phrases)
	}
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); !errors.Is(err, ErrMalformedPhrase) {
		t.Errorf("Unlock = %v", err)
	}
	if err := v.unlock(v.master.A.RecoveryPhrase(), "b"); err != nil {
		t.Errorf("Unlock with A alone = %v", err)
	}
}

// throttledBackend is a fake Backend that Telegram has slowed down.
type throttledBackend struct{ *fakeBackend }

func (throttledBackend) Waits() storage.Waits { return storage.Waits{Count: 3} }

// Status passes on the Backend's slow-downs while Unlocked (#474).
func TestStatusSaysHowOftenTheBackendWaited(t *testing.T) {
	v := newVault(t)
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKeys) storage.Backend { return throttledBackend{fake} }
	v.unlock(v.master.RecoveryPhrases(), "a")
	<-fake.connected
	if got := v.Status().Waits[""]; got.Count != 3 {
		t.Errorf("Telegram's waits %+v, want 3", got)
	}
	v.Lock()
	if got := v.Status().Waits; len(got) != 0 {
		t.Errorf("after Lock: %+v", got)
	}
}
