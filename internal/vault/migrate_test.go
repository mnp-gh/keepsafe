package vault

import (
	"context"
	"errors"
	"obsignet/internal/keys/keystest"
	"strings"
	"testing"

	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// reopenedBackend is one in-memory Storage Account that can be connected to
// again, as the drive is when it gets Master Key B.
type reopenedBackend struct {
	*storagetest.Backend
	opened chan struct{}
}

func (backend reopenedBackend) Run(ctx context.Context, connected func(account string)) error {
	connected("storage_account")
	backend.opened <- struct{}{}
	<-ctx.Done()
	return nil
}

func TestKeyBMigratesAnOldDrive(t *testing.T) {
	v := newVault(t)
	v.master = keys.MasterKeys{A: v.master.A, Roots: 1}
	v1, _ := keystest.SealKeyCheckV1(v.master.A)
	v.keyChecks = keys.KeyChecks{V1: v1}
	var written keys.KeyChecks
	v.writeKeyChecks = func(checks keys.KeyChecks) error { written = checks; return nil }
	backend := reopenedBackend{&storagetest.Backend{}, make(chan struct{}, 2)}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return backend }
	if err := v.unlock(v.master.A.RecoveryPhrase(), "a"); err != nil {
		t.Fatal(err)
	}
	<-backend.opened
	before := v.storeFile(t, "before", "sealed in format 1")

	b := v.browser(t)
	newKeyB := func() (keyB keyBBody, err error) {
		return keyB, b.call(t, "POST", "/key-b", nil, func(r Request) ([]byte, error) { return v.NewKeyB(r) }, &keyB)
	}
	confirm := func(words map[int]string) error {
		return b.call(t, "POST", "/key-b/confirm", confirmKeyBBody{words}, func(r Request) ([]byte, error) { return v.ConfirmKeyB(r) }, nil)
	}
	if err := v.browserAs(t, "guest@example.com").call(t, "POST", "/key-b", nil, func(r Request) ([]byte, error) { return v.NewKeyB(r) }, nil); err == nil {
		t.Error("a Guest made Master Key B")
	}
	if err := confirm(map[int]string{1: "abandon", 2: "abandon", 3: "abandon"}); !errors.Is(err, ErrNoKeyB) {
		t.Errorf("confirm before asking = %v", err)
	}
	keyB, err := newKeyB()
	if err != nil {
		t.Fatal(err)
	}
	words := strings.Fields(keyB.Phrase)
	for name, typed := range map[string]map[int]string{
		"too few":  {1: words[0], 2: words[1]},
		"wrong":    {1: words[0], 2: words[1], 3: "notaword"},
		"position": {0: words[0], 2: words[1], 3: words[2]},
	} {
		if err := confirm(typed); !errors.Is(err, ErrWrongPhrase) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if written.B != nil || v.Status().Phrases != 1 {
		t.Fatal("took effect before it was confirmed")
	}
	if err := confirm(map[int]string{1: strings.ToUpper(words[0]), 12: words[11], 24: words[23]}); err != nil {
		t.Fatal(err)
	}
	<-backend.opened
	if written.A == nil || written.B == nil || v.Status().Phrases != 2 {
		t.Fatalf("key checks %+v, Phrases %d", written, v.Status().Phrases)
	}
	if _, err := newKeyB(); !errors.Is(err, ErrNoKeyB) {
		t.Errorf("the session ended, or a second Master Key B: %v", err)
	}

	roots, err := keys.ParseRecoveryPhrases([]byte(v.master.A.RecoveryPhrase() + "\n" + keyB.Phrase))
	if err != nil {
		t.Fatal(err)
	}
	v.master = roots
	after := v.storeFile(t, "after", "sealed in format 2")
	if before.WrappedKey[0] == 2 || after.WrappedKey[0] != 2 {
		t.Errorf("wrapped Data Keys start %d then %d; want format 1, then 2", before.WrappedKey[0], after.WrappedKey[0])
	}
	if v.read(t, before) != "sealed in format 1" || v.read(t, after) != "sealed in format 2" {
		t.Error("content changed")
	}

	v.Lock()
	if err := v.unlock(roots.A.RecoveryPhrase(), "c"); err == nil {
		t.Error("Unlocked with phrase A alone")
	}
	if err := v.unlock(roots.RecoveryPhrases(), "d"); err != nil {
		t.Errorf("Unlock with both = %v", err)
	}
}
