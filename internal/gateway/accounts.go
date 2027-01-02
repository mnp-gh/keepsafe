package gateway

import (
	"context"
	"net/http"
	"slices"

	"obsignet/internal/vault"
)

// SignIns is what the routes that sign in to a Storage Account need: the
// Owner starts a sign-in and answers its steps, or changes a password
// account's password (#601). Every body, both ways, is sealed
// for its request.
type SignIns interface {
	StartGoogle(request vault.Request) ([]byte, error)
	AddAccount(ctx context.Context, request vault.Request) ([]byte, error)
	AccountCode(ctx context.Context, request vault.Request, token string) ([]byte, error)
	AccountPassword(ctx context.Context, request vault.Request, token string) ([]byte, error)
	ChangeAccountPassword(ctx context.Context, request vault.Request, account string) ([]byte, error)
}

// Accounts is what the Storage Account routes need: the Owner orders,
// limits, names, drains and removes them, tries one whose login was
// refused again at once, and chooses the archive account.
// Every body, both ways, is sealed for its request.
type Accounts interface {
	RemoveAccount(ctx context.Context, request vault.Request, account string) ([]byte, error)
	RemoveBackend(ctx context.Context, request vault.Request) ([]byte, error)
	SetLimit(ctx context.Context, request vault.Request, account string) ([]byte, error)
	SetAccountName(ctx context.Context, request vault.Request, account string) ([]byte, error)
	SetAccountOrder(ctx context.Context, request vault.Request) ([]byte, error)
	SetDraining(ctx context.Context, request vault.Request, account string) ([]byte, error)
	RetryAccount(ctx context.Context, request vault.Request, account string) ([]byte, error)
	SetArchive(ctx context.Context, request vault.Request) ([]byte, error)
	SetMirrorTarget(ctx context.Context, request vault.Request) ([]byte, error)
	SetColdTier(ctx context.Context, request vault.Request) ([]byte, error)
}

func signInRoutes(handle func(string, http.HandlerFunc), v SignIns) {
	route := func(pattern string, do func(r *http.Request, request vault.Request) ([]byte, error)) {
		handle(pattern, sealed(do))
	}
	route("POST /accounts", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.AddAccount(r.Context(), q)
	})
	route("POST /accounts/{token}/code", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.AccountCode(r.Context(), q, r.PathValue("token"))
	})
	route("POST /accounts/{token}/password", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.AccountPassword(r.Context(), q, r.PathValue("token"))
	})
	route("PUT /accounts/{account}/password", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.ChangeAccountPassword(r.Context(), q, r.PathValue("account"))
	})
	route("POST /accounts/google", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.StartGoogle(q)
	})
}

// AccountExtras are what the account routes outside Accounts need: speed
// tests (#615), and where the drive's Journal is kept (#554).
type AccountExtras interface {
	SpeedTests
	JournalAccounts
}

func accountRoutes(handle func(string, http.HandlerFunc), v Accounts) {
	route := func(pattern string, do func(r *http.Request, request vault.Request) ([]byte, error)) {
		handle(pattern, sealed(do))
	}
	route("POST /accounts/{account}/remove", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.RemoveAccount(r.Context(), q, r.PathValue("account"))
	})
	route("PUT /accounts/{account}/limit", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetLimit(r.Context(), q, r.PathValue("account"))
	})
	route("PUT /accounts/{account}/name", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetAccountName(r.Context(), q, r.PathValue("account"))
	})
	route("PUT /accounts/{account}/draining", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetDraining(r.Context(), q, r.PathValue("account"))
	})
	route("POST /accounts/{account}/retry", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.RetryAccount(r.Context(), q, r.PathValue("account"))
	})
	route("PUT /accounts/order", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetAccountOrder(r.Context(), q)
	})
	route("PUT /archive", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetArchive(r.Context(), q)
	})
	route("PUT /mirror-target", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetMirrorTarget(r.Context(), q)
	})
	route("PUT /cold-tier", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetColdTier(r.Context(), q)
	})
	route("PUT /backend/draining", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetDraining(r.Context(), q, "")
	})
	route("POST /backend/remove", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.RemoveBackend(r.Context(), q)
	})
	route("PUT /backend/name", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetAccountName(r.Context(), q, "")
	})
	route("PUT /backend/limit", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetLimit(r.Context(), q, "")
	})
}

func accountStatus(status vault.Status, at int) map[string]any {
	account := status.Accounts[at]
	each := map[string]any{"id": account.ID, "journal": account.Journal, "room": account.Room, "state": account.State}
	if account.Type != "" {
		each["type"] = account.Type
	}
	if account.Removed {
		each["removed"] = true
	}
	if account.Email != "" {
		each["email"] = account.Email
	}
	if account.Name != "" {
		each["name"] = account.Name
	}
	if account.Limit > 0 {
		each["limit"] = account.Limit
	}
	if status.Held != nil {
		each["used"] = status.Held[account.ID]
	}
	if waits, ok := status.Waits[account.ID]; ok && waits.Count > 0 {
		each["waits"] = map[string]any{"count": waits.Count, "last_seconds": int(waits.Last.Seconds()), "at": waits.At.UnixMilli()}
	}
	speedStatus(each, status, account.ID)
	if status.CompartmentJournals[account.ID] {
		each["compartment_journal"] = true
	}
	if slices.Contains(status.JournalWanted, account.ID) && !account.Journal {
		each["journal_wanted"] = true
	}
	if !account.RetryAt.IsZero() {
		each["retry_at"] = account.RetryAt.UnixMilli()
	}
	if account.TooMany {
		each["too_many"] = true
	}
	if account.Archive {
		each["archive"] = true
	}
	if account.Draining {
		each["draining"] = true
		if status.Held != nil {
			each["left"] = status.Held[account.ID]
		}
	}
	return each
}
