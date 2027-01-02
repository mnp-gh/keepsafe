package vault

import (
	"context"
	"testing"

	"obsignet/internal/accounts"
	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/mirror"
	"obsignet/internal/placement"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// A restore puts the drive's Journal on the accounts the Owner chose,
// Telegram too, where the next Unlock looks for it (#554).
func TestARestoreGoesToTheChosenJournalAccounts(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)
	ctx, key := t.Context(), v.master
	bucket := &storagetest.Backend{}
	from := bucket.Named(key.JournalStoreName())
	built := index.New()
	source, err := drive.OpenStores(ctx, content.Stores{Store: bucket.Named(key.ContentStoreName())}, from, "", key.JournalKeys(), built, built, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Record(ctx, journal.Change{Kind: journal.Create, Entry: "f", Name: "Photos", Folder: true}); err != nil {
		t.Fatal(err)
	}

	open := v.accountsRunner.Start(ctx, key)
	open.Refresh(ctx)
	if err := open.ChooseJournal(func(choice *accounts.JournalChoice) error {
		choice.Accounts = []string{"jb", placement.Overflow}
		choice.Wanted = choice.Accounts
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fresh := &storagetest.Backend{}
	onto := mirror.Onto{Backend: fresh, Accounts: open, Bucket: true, Stores: func(context.Context, string, string) (storage.Store, storage.Store, error) {
		return bucket.Named(key.ContentStoreName()), from, nil
	}}
	if _, err := onto.Restore(ctx, key); err != nil {
		t.Fatal(err)
	}
	home, err := newDriveJournal(ctx, open, fresh, key, false).home(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state := index.New()
	if _, err := journal.Open(ctx, home, key.JournalKeys(), state); err != nil {
		t.Fatal(err)
	}
	if entry, ok := state.Entry("f"); !ok || entry.Name != "Photos" {
		t.Errorf("the restored Journal holds %+v", entry)
	}
	if listed, _ := open.Stores(key.JournalStoreName()).Store("ja").List(ctx); len(listed) != 0 {
		t.Errorf("ja, not chosen, holds %v", listed)
	}
}
