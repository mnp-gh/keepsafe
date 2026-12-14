package access

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	team     = "team.cloudflareaccess.com"
	aud      = "app-aud"
	owner    = "me@example.com"
	testKid  = "kid-1"
	baseTime = 1_800_000_000
)

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func b64(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

// mint signs a token with key; claims override the valid defaults.
func mint(t *testing.T, key *rsa.PrivateKey, alg, kid string, claims map[string]any) string {
	t.Helper()
	all := map[string]any{"iss": "https://" + team, "aud": []string{aud}, "exp": baseTime + 600, "email": owner}
	for name, value := range claims {
		if value == nil {
			delete(all, name)
		} else {
			all[name] = value
		}
	}
	header, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid})
	body, _ := json.Marshal(all)
	signed := b64(header) + "." + b64(body)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + b64(signature)
}

func newVerifier(keys map[string]*rsa.PublicKey, fetches *int) *Verifier {
	v := NewVerifier(team, aud, func(context.Context) (map[string]*rsa.PublicKey, error) {
		if fetches != nil {
			*fetches++
		}
		return maps.Clone(keys), nil
	})
	v.now = func() time.Time { return time.Unix(baseTime, 0) }
	return v
}

func request(token string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	if token != "" {
		r.Header.Set(TokenHeader, token)
	}
	return r
}

func TestVerifierEmail(t *testing.T) {
	key, other := newKey(t), newKey(t)
	v := newVerifier(map[string]*rsa.PublicKey{testKid: &key.PublicKey}, nil)

	tests := []struct {
		name  string
		token string
		ok    bool
	}{
		{"valid", mint(t, key, "RS256", testKid, nil), true},
		{"audience as a string", mint(t, key, "RS256", testKid, map[string]any{"aud": aud}), true},
		{"just expired, within leeway", mint(t, key, "RS256", testKid, map[string]any{"exp": baseTime - 10}), true},
		{"expired", mint(t, key, "RS256", testKid, map[string]any{"exp": baseTime - 3600}), false},
		{"no expiry", mint(t, key, "RS256", testKid, map[string]any{"exp": nil}), false},
		{"not yet valid", mint(t, key, "RS256", testKid, map[string]any{"nbf": baseTime + 3600}), false},
		{"wrong audience", mint(t, key, "RS256", testKid, map[string]any{"aud": []string{"other"}}), false},
		{"wrong issuer", mint(t, key, "RS256", testKid, map[string]any{"iss": "https://evil.cloudflareaccess.com"}), false},
		{"no email", mint(t, key, "RS256", testKid, map[string]any{"email": nil}), false},
		{"signed by another key", mint(t, other, "RS256", testKid, nil), false},
		{"unknown key id", mint(t, key, "RS256", "kid-9", nil), false},
		{"alg none", mint(t, key, "none", testKid, nil), false},
		{"alg HS256", mint(t, key, "HS256", testKid, nil), false},
		{"no token", "", false},
		{"garbage", "a.b.c", false},
	}
	for _, test := range tests {
		login, err := v.Login(request(test.token))
		if (err == nil) != test.ok || (test.ok && (login.Email != owner || login.Expires.IsZero())) {
			t.Errorf("%s: login %+v, err %v, want ok=%v", test.name, login, err, test.ok)
		}
	}
}

func TestVerifierTamperedClaims(t *testing.T) {
	key := newKey(t)
	v := newVerifier(map[string]*rsa.PublicKey{testKid: &key.PublicKey}, nil)
	parts := strings.Split(mint(t, key, "RS256", testKid, nil), ".")
	forged, _ := json.Marshal(map[string]any{"iss": "https://" + team, "aud": []string{aud}, "exp": baseTime + 600, "email": "evil@example.com"})
	parts[1] = b64(forged)
	if _, err := v.Login(request(strings.Join(parts, "."))); err == nil {
		t.Error("a token with edited claims was accepted")
	}
}

func TestVerifierKeyRotation(t *testing.T) {
	oldKey, newer := newKey(t), newKey(t)
	keys := map[string]*rsa.PublicKey{"old": &oldKey.PublicKey}
	fetches := 0
	v := newVerifier(keys, &fetches)
	now := time.Unix(baseTime, 0)
	v.now = func() time.Time { return now }

	if _, err := v.Login(request(mint(t, oldKey, "RS256", "old", nil))); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Login(request(mint(t, oldKey, "RS256", "old", nil))); err != nil || fetches != 1 {
		t.Fatalf("second request: err %v, fetches %d, want cached", err, fetches)
	}

	// Cloudflare rotates. An unknown key right after a fetch is not refetched.
	keys["new"] = &newer.PublicKey
	newToken := mint(t, newer, "RS256", "new", map[string]any{"exp": baseTime + 7200})
	if _, err := v.Login(request(newToken)); err == nil || fetches != 1 {
		t.Fatalf("unknown key refetched too soon: err %v, fetches %d", err, fetches)
	}
	now = now.Add(2 * time.Minute)
	if _, err := v.Login(request(newToken)); err != nil || fetches != 2 {
		t.Fatalf("after the refetch window: err %v, fetches %d", err, fetches)
	}
}

func TestVerifierFailsClosedWhenKeysUnavailable(t *testing.T) {
	key := newKey(t)
	v := NewVerifier(team, aud, func(context.Context) (map[string]*rsa.PublicKey, error) { return nil, errors.New("down") })
	v.now = func() time.Time { return time.Unix(baseTime, 0) }
	if _, err := v.Login(request(mint(t, key, "RS256", testKid, nil))); err == nil {
		t.Error("accepted a token with no keys to check it against")
	}
}

func TestFetchKeys(t *testing.T) {
	key := newKey(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kid": testKid, "kty": "RSA", "n": b64(key.N.Bytes()), "e": b64([]byte{1, 0, 1})},
			{"kid": "ec", "kty": "EC"},
		}})
	}))
	defer server.Close()

	keys, err := FetchKeys(server.URL)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[testKid].N.Cmp(key.N) != 0 || keys[testKid].E != 65537 {
		t.Errorf("keys = %v", keys)
	}

	failing := httptest.NewServer(http.NotFoundHandler())
	defer failing.Close()
	if _, err := FetchKeys(failing.URL)(context.Background()); err == nil {
		t.Error("a failed fetch returned no error")
	}
}

func TestRequireOwner(t *testing.T) {
	reached, seen := false, Login{}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached, seen = true, Owner(r) })

	tests := []struct {
		name string
		who  Identity
		want int
	}{
		{"owner", func(*http.Request) (Login, error) { return Login{Email: owner}, nil }, 200},
		{"owner, different case", func(*http.Request) (Login, error) { return Login{Email: "Me@Example.com"}, nil }, 200},
		{"someone else", func(*http.Request) (Login, error) { return Login{Email: "other@example.com"}, nil }, 403},
		{"failed check", func(*http.Request) (Login, error) { return Login{}, errors.New("bad token") }, 403},
	}
	for _, test := range tests {
		reached = false
		rec := httptest.NewRecorder()
		RequireOwner(owner, test.who, next).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != test.want || reached != (test.want == 200) {
			t.Errorf("%s: code %d reached %v, want code %d", test.name, rec.Code, reached, test.want)
		}
	}
	if seen.Email != "Me@Example.com" {
		t.Errorf("Owner = %q, want the token's email as given", seen)
	}
}

func TestRequireOwnerWithRealVerifier(t *testing.T) {
	key := newKey(t)
	v := newVerifier(map[string]*rsa.PublicKey{testKid: &key.PublicKey}, nil)
	handler := RequireOwner(owner, v.Login, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	for token, want := range map[string]int{
		mint(t, key, "RS256", testKid, nil):                                          200,
		mint(t, key, "RS256", testKid, map[string]any{"email": "other@example.com"}): 403,
		"": 403,
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, request(token))
		if rec.Code != want {
			t.Errorf("code %d, want %d", rec.Code, want)
		}
	}

	// The identity header alone proves nothing.
	r := request("")
	r.Header.Set("Cf-Access-Authenticated-User-Email", owner)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if rec.Code != 403 {
		t.Errorf("forged identity header: code %d, want 403", rec.Code)
	}
}

func TestProtectCSRF(t *testing.T) {
	reached := 0
	handler := ProtectCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached++ }))
	do := func(method, path, accessToken, csrf string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set(TokenHeader, accessToken)
		if csrf != "" {
			r.Header.Set(CSRFHeader, csrf)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}

	token := do("GET", "/csrf-token", "session-a", "").Body.String()
	if token == "" || reached != 0 {
		t.Fatalf("token %q, handler reached %d times", token, reached)
	}
	if do("GET", "/status", "session-a", "").Code != 200 {
		t.Error("GET needs no token")
	}
	if do("POST", "/unlock", "session-a", token).Code != 200 {
		t.Error("POST with the right token was refused")
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"no token":                do("POST", "/unlock", "session-a", ""),
		"wrong token":             do("POST", "/unlock", "session-a", "nope"),
		"another session's token": do("POST", "/unlock", "session-b", token),
		"DELETE without a token":  do("DELETE", "/x", "session-a", ""),
	} {
		if rec.Code != 403 {
			t.Errorf("%s: code %d, want 403", name, rec.Code)
		}
	}
	if reached != 2 {
		t.Errorf("handler reached %d times, want 2", reached)
	}
}

func TestServe(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	}()

	response, err := http.Get("http://" + listener.Addr().String())
	if err != nil || response.StatusCode != 204 {
		t.Fatalf("response %v, err %v", response, err)
	}
	response.Body.Close()
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Serve returned %v after cancel", err)
	}
}
