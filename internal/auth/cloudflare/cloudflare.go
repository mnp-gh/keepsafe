// Package cloudflare is an auth.Identity for a Gateway behind Cloudflare
// Access (ADR-0006). It verifies the signed Access token Cloudflare adds to
// every request, and never trusts Cloudflare's identity headers alone:
// anything that reaches the Gateway without going through Cloudflare has no
// valid token and gets 403.
package cloudflare

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"keepsafe/internal/auth"
)

// TokenHeader carries the signed Access token Cloudflare adds to each request.
const TokenHeader = "Cf-Access-Jwt-Assertion"

// Config is the "cloudflare" section of the Gateway's auth config.
type Config struct {
	// TeamDomain is the Access team domain that signs the tokens, such as
	// "myteam.cloudflareaccess.com".
	TeamDomain string `json:"team_domain"`
	// Audience is the Access application's audience (AUD) tag.
	Audience string `json:"audience"`
}

// New verifies tokens as cfg describes, fetching the team's signing keys
// from Cloudflare.
func New(section json.RawMessage) (*Verifier, error) {
	var cfg Config
	if err := json.Unmarshal(section, &cfg); err != nil {
		return nil, fmt.Errorf("cloudflare: config: %w", err)
	}
	switch {
	case cfg.TeamDomain == "":
		return nil, errors.New("cloudflare: config: team_domain is required")
	case cfg.Audience == "":
		return nil, errors.New("cloudflare: config: audience is required")
	}
	return NewVerifier(cfg.TeamDomain, cfg.Audience, FetchKeys("https://"+cfg.TeamDomain+"/cdn-cgi/access/certs")), nil
}

const (
	keyTTL      = time.Hour
	minRefetch  = time.Minute
	clockLeeway = 30 * time.Second
)

// KeyFetcher returns the team's token-signing keys by key id. It is injected so
// tests need no real Cloudflare.
type KeyFetcher func(ctx context.Context) (map[string]*rsa.PublicKey, error)

// Verifier checks Cloudflare Access tokens: RS256 signature against the team's
// keys, issuer, audience, expiry and a non-empty email.
type Verifier struct {
	issuer, audience string
	fetch            KeyFetcher
	now              func() time.Time

	mu       sync.Mutex
	keys     map[string]*rsa.PublicKey
	fetched  time.Time
	fetching chan struct{} // closed when the fetch in progress ends; nil if none
}

// NewVerifier accepts tokens issued by teamDomain (such as
// "myteam.cloudflareaccess.com") for the Access application audience.
func NewVerifier(teamDomain, audience string, fetch KeyFetcher) *Verifier {
	return &Verifier{issuer: "https://" + teamDomain, audience: audience, fetch: fetch, now: time.Now}
}

// Login is an auth.Identity: the verified email and expiry in the request's
// Access token.
func (v *Verifier) Login(r *http.Request) (auth.Login, error) {
	parts := strings.Split(r.Header.Get(TokenHeader), ".")
	if len(parts) != 3 {
		return auth.Login{}, errors.New("cloudflare: missing or malformed token")
	}
	var header struct{ Alg, Kid string }
	if err := decodePart(parts[0], &header); err != nil {
		return auth.Login{}, err
	}
	if header.Alg != "RS256" {
		return auth.Login{}, fmt.Errorf("cloudflare: unexpected algorithm %q", header.Alg)
	}
	key, err := v.key(r.Context(), header.Kid)
	if err != nil {
		return auth.Login{}, err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return auth.Login{}, errors.New("cloudflare: malformed signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature); err != nil {
		return auth.Login{}, errors.New("cloudflare: bad signature")
	}

	var claims struct {
		Iss   string   `json:"iss"`
		Aud   audience `json:"aud"`
		Exp   int64    `json:"exp"`
		Nbf   int64    `json:"nbf"`
		Email string   `json:"email"`
	}
	if err := decodePart(parts[1], &claims); err != nil {
		return auth.Login{}, err
	}
	now := v.now()
	switch {
	case claims.Iss != v.issuer:
		return auth.Login{}, errors.New("cloudflare: wrong issuer")
	case !claims.Aud.has(v.audience):
		return auth.Login{}, errors.New("cloudflare: wrong audience")
	case claims.Exp == 0 || now.After(time.Unix(claims.Exp, 0).Add(clockLeeway)):
		return auth.Login{}, errors.New("cloudflare: token expired")
	case claims.Nbf != 0 && now.Add(clockLeeway).Before(time.Unix(claims.Nbf, 0)):
		return auth.Login{}, errors.New("cloudflare: token not yet valid")
	case claims.Email == "":
		return auth.Login{}, errors.New("cloudflare: token has no email")
	}
	return auth.Login{Email: claims.Email, Expires: time.Unix(claims.Exp, 0)}, nil
}

// key returns the signing key for kid, refetching when the cache is stale or
// the key is unknown (a rotation), but at most once a minute. The fetch runs
// without the lock, so tokens whose key is cached don't wait for it (#207);
// only callers that need it do, and one fetch runs at a time.
func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	for {
		v.mu.Lock()
		age := v.now().Sub(v.fetched)
		key, ok := v.keys[kid]
		if ok && age < keyTTL || age < minRefetch {
			v.mu.Unlock()
			if !ok {
				return nil, errors.New("cloudflare: unknown signing key")
			}
			return key, nil
		}
		if fetching := v.fetching; fetching != nil {
			v.mu.Unlock()
			select {
			case <-fetching:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		v.fetching = done
		v.mu.Unlock()

		keys, err := v.fetch(ctx)
		v.mu.Lock()
		if err == nil {
			v.keys, v.fetched = keys, v.now()
		}
		v.fetching = nil
		close(done)
		v.mu.Unlock()
		if err != nil {
			return nil, fmt.Errorf("cloudflare: fetch keys: %w", err)
		}
	}
}

func decodePart(part string, into any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return errors.New("cloudflare: malformed token")
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return errors.New("cloudflare: malformed token")
	}
	return nil
}

// audience is the "aud" claim, which is a string or a list of strings.
type audience []string

func (a *audience) UnmarshalJSON(raw []byte) error {
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		*a = many
		return nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err != nil {
		return err
	}
	*a = audience{one}
	return nil
}

func (a audience) has(want string) bool {
	for _, got := range a {
		if got == want {
			return true
		}
	}
	return false
}

// FetchKeys reads the team's signing keys from its certs URL,
// https://<team domain>/cdn-cgi/access/certs.
func FetchKeys(certsURL string) KeyFetcher {
	client := &http.Client{Timeout: 10 * time.Second}
	return func(ctx context.Context) (map[string]*rsa.PublicKey, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, certsURL, nil)
		if err != nil {
			return nil, err
		}
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s", response.Status)
		}
		var body struct {
			Keys []struct{ Kid, Kty, N, E string } `json:"keys"`
		}
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			return nil, err
		}
		keys := map[string]*rsa.PublicKey{}
		for _, jwk := range body.Keys {
			n, errN := base64.RawURLEncoding.DecodeString(jwk.N)
			e, errE := base64.RawURLEncoding.DecodeString(jwk.E)
			if jwk.Kty != "RSA" || errN != nil || errE != nil {
				continue
			}
			keys[jwk.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		}
		if len(keys) == 0 {
			return nil, errors.New("no usable keys")
		}
		return keys, nil
	}
}
