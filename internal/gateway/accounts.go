package gateway

import (
	"context"
	"net/http"

	"obsignet/internal/vault"
)

// Accounts is what the Storage Account routes need: the Owner adds,
// orders, limits, names, drains and removes them, and chooses the archive
// account. Every body, both ways,
// is sealed for its request.
type Accounts interface {
	StartGoogle(request vault.Request) ([]byte, error)
	AddAccount(ctx context.Context, request vault.Request) ([]byte, error)
	RemoveAccount(ctx context.Context, request vault.Request, account string) ([]byte, error)
	SetLimit(ctx context.Context, request vault.Request, account string) ([]byte, error)
	SetAccountName(ctx context.Context, request vault.Request, account string) ([]byte, error)
	SetAccountOrder(ctx context.Context, request vault.Request) ([]byte, error)
	SetBackendDraining(ctx context.Context, request vault.Request) ([]byte, error)
	SetArchive(ctx context.Context, request vault.Request) ([]byte, error)
	SetMirrorTarget(ctx context.Context, request vault.Request) ([]byte, error)
}

func accountRoutes(handle func(string, http.HandlerFunc), v Accounts) {
	route := func(pattern string, do func(r *http.Request, request vault.Request) ([]byte, error)) {
		handle(pattern, sealed(do))
	}
	route("POST /accounts", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.AddAccount(r.Context(), q)
	})
	route("POST /accounts/google", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.StartGoogle(q)
	})
	route("POST /accounts/{account}/remove", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.RemoveAccount(r.Context(), q, r.PathValue("account"))
	})
	route("PUT /accounts/{account}/limit", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetLimit(r.Context(), q, r.PathValue("account"))
	})
	route("PUT /accounts/{account}/name", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetAccountName(r.Context(), q, r.PathValue("account"))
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
	route("PUT /backend/draining", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetBackendDraining(r.Context(), q)
	})
	route("PUT /backend/name", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetAccountName(r.Context(), q, "")
	})
	route("PUT /backend/limit", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetLimit(r.Context(), q, "")
	})
}
