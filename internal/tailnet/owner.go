// Package tailnet puts the Gateway on the owner's tailnet and lets only the
// Owner's tailnet login through (ADR-0003).
package tailnet

import "net/http"

// WhoIs names the tailnet login behind a request.
type WhoIs func(r *http.Request) (login string, err error)

// RequireOwner passes a request to next only if whoIs says it came from
// ownerLogin. Anyone else, or a failed lookup, gets 403 and never reaches next.
func RequireOwner(ownerLogin string, whoIs WhoIs, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login, err := whoIs(r)
		if err != nil || login != ownerLogin {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
