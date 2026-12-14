// Package access lets only the Owner through, by verifying the Cloudflare
// Access token on every request (ADR-0006). The Gateway never trusts the
// identity headers alone: anything that reaches its listener without going
// through Cloudflare has no valid token and gets 403.
package access

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

// TokenHeader carries the signed Access token Cloudflare adds to each request.
const TokenHeader = "Cf-Access-Jwt-Assertion"

// CSRFHeader carries the CSRF token on state-changing requests.
const CSRFHeader = "X-CSRF-Token"

// Login is a verified Access login: who, and when the Access session behind
// its token ends.
type Login struct {
	Email   string
	Expires time.Time
}

// Identity names the Access login behind a request, or says why it has none.
type Identity func(r *http.Request) (Login, error)

type ownerKey struct{}

// RequireOwner passes a request to next only if who says it came from
// ownerLogin. Anyone else, or a failed check, gets 403 and never reaches next.
func RequireOwner(ownerLogin string, who Identity, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login, err := who(r)
		if err != nil || !strings.EqualFold(login.Email, ownerLogin) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ownerKey{}, login)))
	})
}

// Owner is the verified Access login RequireOwner let r through with, its
// email exactly as the token gave it. It is zero for a request that didn't
// pass through RequireOwner.
func Owner(r *http.Request) Login {
	login, _ := r.Context().Value(ownerKey{}).(Login)
	return login
}

// ProtectCSRF guards state-changing requests, which Access authenticates with a
// cookie a browser sends on its own. GET /csrf-token returns a token bound to
// the caller's Access token; every method other than GET, HEAD and OPTIONS must
// send it in CSRFHeader. It is not an encryption key. Put it behind
// RequireOwner, which has already checked the Access token.
func ProtectCSRF(next http.Handler) http.Handler {
	secret := make([]byte, 32)
	rand.Read(secret)
	token := func(r *http.Request) string {
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte(r.Header.Get(TokenHeader)))
		return hex.EncodeToString(mac.Sum(nil))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			if r.Method == http.MethodGet && r.URL.Path == "/csrf-token" {
				w.Header().Set("Cache-Control", "no-store")
				w.Write([]byte(token(r)))
				return
			}
		default:
			if !hmac.Equal([]byte(r.Header.Get(CSRFHeader)), []byte(token(r))) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
