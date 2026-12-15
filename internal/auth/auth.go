// Package auth lets through only requests whose login is verified, and says
// whether each came from the Owner; the Gateway decides what everyone else
// may reach (ADR-0010). It doesn't know who vouches for a request: an
// Identity, from an adapter such as auth/cloudflare, verifies each request
// and names its Login, and the Gateway never trusts a request that an
// Identity didn't verify.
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

type verifiedKey struct{}

type verified struct {
	login Login
	owner bool
}

// RequireLogin passes a request to next only if who verifies its login, and
// records whether that is ownerEmail's. A failed check gets 403 and never
// reaches next.
func RequireLogin(ownerEmail string, who Identity, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login, err := who(r)
		if err != nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		v := verified{login, strings.EqualFold(login.Email, ownerEmail)}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), verifiedKey{}, v)))
	})
}

// Verified is the Login RequireLogin let r through with, its email exactly
// as the identity provider gave it. It is zero for a request that didn't
// pass through RequireLogin.
func Verified(r *http.Request) Login {
	v, _ := r.Context().Value(verifiedKey{}).(verified)
	return v.login
}

// IsOwner says whether RequireLogin let r through as the Owner.
func IsOwner(r *http.Request) bool {
	v, _ := r.Context().Value(verifiedKey{}).(verified)
	return v.owner
}

// ProtectCSRF guards state-changing requests, which identity providers often
// authenticate with a cookie a browser sends on its own. GET /csrf-token
// returns a token bound to the caller's Login; every method other than GET,
// HEAD and OPTIONS must send it in CSRFHeader. It is not an encryption key.
// Put it behind RequireLogin, which supplies the Login.
func ProtectCSRF(next http.Handler) http.Handler {
	secret := make([]byte, 32)
	rand.Read(secret)
	token := func(r *http.Request) string {
		login := Verified(r)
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
