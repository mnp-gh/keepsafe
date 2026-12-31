package vault

import (
	"context"
	"io"
	"sync"
	"testing"

	"keepsafe/internal/accounts"
	"keepsafe/internal/config"
	"keepsafe/internal/keys"
	"keepsafe/internal/storage"
	"keepsafe/internal/storage/rclone"
	"keepsafe/internal/storage/storagetest"
)

type sidecarForTest struct {
	mu      sync.Mutex
	starts  int
	stopped int
}

func (s *sidecarForTest) Start(context.Context, []rclone.Account) (accounts.Pool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	return poolForTest{s, &storagetest.Store{}}, nil
}

type poolForTest struct {
	sidecar *sidecarForTest
	store   *storagetest.Store
}

func (p poolForTest) Store(string, string) storage.Store { return p.store }
func (p poolForTest) Room(context.Context, string, int64, bool) (int64, error) {
	return 5 << 30, nil
}
func (p poolForTest) Options(context.Context, string) (map[string]string, error) { return nil, nil }
func (p poolForTest) Stop(context.Context) error {
	p.sidecar.mu.Lock()
	defer p.sidecar.mu.Unlock()
	p.sidecar.stopped++
	return nil
}

// The Storage Accounts start with the drive at Unlock, take part in its
// Content Stores, show in Status, and are dropped at Lock (#359).
func TestAccountsFollowUnlockAndLock(t *testing.T) {
	v := newVault(t)
	fake := newFakeBackend()
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	sidecar := &sidecarForTest{}
	secrets := rclone.Secrets{DataDir: t.TempDir()}
	v.accountsRunner = &accounts.Runner{Listed: []config.Account{{ID: "gdrive", Type: "drive", Secrets: []string{"token"}, Journal: true}}, Secrets: secrets, Sidecar: sidecar}
	if err := secrets.Login("gdrive", []string{"token"}, v.master.BackendKeys(rclone.BackendName("gdrive")), io.Discard, func() (string, error) { return "t", nil }); err != nil {
		t.Fatal(err)
	}

	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ready", func() bool { return v.Status().Index == "ready" })
	eventually(t, "room read", func() bool {
		states := v.Status().Accounts
		return len(states) == 1 && states[0].State == "ok" && states[0].Room == 5<<30
	})
	v.mu.Lock()
	_, inContent := v.drive.Content.Accounts["gdrive"]
	v.mu.Unlock()
	if !inContent {
		t.Error("the account isn't among the drive's Content Stores")
	}

	v.Lock()
	eventually(t, "dropped at Lock", func() bool {
		sidecar.mu.Lock()
		defer sidecar.mu.Unlock()
		return sidecar.stopped == 1
	})
	if states := v.Status().Accounts; states != nil {
		t.Errorf("Locked, yet Status shows %+v", states)
	}
}
