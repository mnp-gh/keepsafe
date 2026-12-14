// Package auth lets only the Owner through. It doesn't know who vouches for
// a request: an Identity, from an adapter such as auth/cloudflare, verifies
// each request and names its Login, and the Gateway never trusts a request
// that an Identity didn't verify.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// CSRFHeader carries the CSRF token on state-changing requests.
const CSRFHeader = "X-CSRF-Token"

// Login is a verified login: who, and when the identity provider's session
// behind it ends.
type Login struct {
	Email   string
	Expires time.Time
}

// Identity verifies the login behind a request, or says why it has none.
type Identity func(r *http.Request) (Login, error)

type ownerKey struct{}

// RequireOwner passes a request to next only if who says it came from
// ownerEmail. Anyone else, or a failed check, gets 403 and never reaches next.
func RequireOwner(ownerEmail string, who Identity, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login, err := who(r)
		if err != nil || !strings.EqualFold(login.Email, ownerEmail) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ownerKey{}, login)))
	})
}

// Owner is the verified Login RequireOwner let r through with, its email
// exactly as the identity provider gave it. It is zero for a request that
// didn't pass through RequireOwner.
func Owner(r *http.Request) Login {
	login, _ := r.Context().Value(ownerKey{}).(Login)
	return login
}

// ProtectCSRF guards state-changing requests, which identity providers often
// authenticate with a cookie a browser sends on its own. GET /csrf-token
// returns a token bound to the caller's Login; every method other than GET,
// HEAD and OPTIONS must send it in CSRFHeader. It is not an encryption key.
// Put it behind RequireOwner, which supplies the Login.
func ProtectCSRF(next http.Handler) http.Handler {
	secret := make([]byte, 32)
	rand.Read(secret)
	token := func(r *http.Request) string {
		login := Owner(r)
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte(login.Email + "\n" + strconv.FormatInt(login.Expires.Unix(), 10)))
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
