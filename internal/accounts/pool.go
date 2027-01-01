package accounts

import (
	"context"

	"obsignet/internal/storage"
)

// Sidecar serves the Storage Accounts for one Unlocked period.
type Sidecar interface {
	Start(ctx context.Context, accounts []Account) (Pool, error)
	ValidID(id string) bool
	// Check signs in to an account and reads its free room, without
	// starting it (#555).
	Check(ctx context.Context, account Account) error
}

// Pool is the Storage Accounts a Sidecar serves.
type Pool interface {
	Store(account, name string) storage.Store
	Room(ctx context.Context, account string, size int64, journal bool) (int64, error)
	Options(ctx context.Context, account string) (map[string]string, error)
	Names(ctx context.Context, account string) ([]string, error)
	Add(ctx context.Context, account Account) error
	// Renew gives a started account new secrets, such as a changed
	// password (#601).
	Renew(ctx context.Context, account Account) error
	// Left are the accounts Start left out, with why: their Stores couldn't
	// all move into the Obsignet folder (#436).
	Left() map[string]error
	// Note puts a small file at the top of an account's bucket: its
	// Obsignet folder, for a drive-like account (#452).
	Note(ctx context.Context, account, name string, text []byte) error
	// DeleteAll deletes everything of Obsignet's on an account, when it is
	// removed (#545): its Obsignet folder, its Stores, or its channels.
	DeleteAll(ctx context.Context, account string) error
	Stop(ctx context.Context) error
}
