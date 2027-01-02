package gateway

import (
	"net/http"

	"obsignet/internal/vault"
)

// JournalAccounts is what the routes choosing where the drive's Journal is
// kept need of the Vault (#554).
type JournalAccounts interface {
	SetJournal(request vault.Request, account string) ([]byte, error)
}

func journalRoutes(handle func(string, http.HandlerFunc), v JournalAccounts) {
	handle("PUT /accounts/{account}/journal", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetJournal(q, r.PathValue("account"))
	}))
	handle("PUT /backend/journal", sealed(func(_ *http.Request, q vault.Request) ([]byte, error) {
		return v.SetJournal(q, "")
	}))
}
