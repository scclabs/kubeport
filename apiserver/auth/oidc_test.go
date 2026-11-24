// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testClientID = "kp-console"

// fakeProvider is the smallest OIDC provider that exercises the flow: discovery,
// a JWKS with one RSA key, and a token endpoint that signs whatever claims the
// test asked for.
type fakeProvider struct {
	key    *rsa.PrivateKey
	srv    *httptest.Server
	claims map[string]any
	// tamper replaces the signature with garbage, to prove verification runs.
	tamper bool
	// kid is what the JWKS and the token header both name.
	kid string
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	f := &fakeProvider{key: key, kid: "test-key", claims: map[string]any{}}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)

	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 f.srv.URL,
			"authorization_endpoint": f.srv.URL + "/authorize",
			"token_endpoint":         f.srv.URL + "/token",
			"jwks_uri":               f.srv.URL + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{
			"kid": f.kid,
			"kty": "RSA",
			"n":   base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": f.sign(t)})
	})
	return f
}

// sign builds an RS256 JWT over the test's claims.
func (f *fakeProvider) sign(t *testing.T) string {
	t.Helper()
	claims := map[string]any{"iss": f.srv.URL, "aud": testClientID, "exp": time.Now().Add(time.Hour).Unix()}
	for k, v := range f.claims {
		claims[k] = v
	}
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": f.kid})
	payload, _ := json.Marshal(claims)
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if f.tamper {
		sig = []byte("not-a-signature")
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// store wires a Store to the fake provider.
func (f *fakeProvider) store(t *testing.T) *Store {
	t.Helper()
	st, err := New(&Options{OIDC: &OIDCOptions{
		Issuer:      f.srv.URL,
		ClientID:    testClientID,
		RedirectURL: "http://apiserver.test/api/v1/auth/oidc/callback",
	}})
	if err != nil {
		t.Fatalf("build store: %v", err)
	}
	return st
}

// stateFrom pulls the state parameter out of the authorize URL.
func stateFrom(t *testing.T, loc string) string {
	t.Helper()
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse authorize url: %v", err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Fatalf("authorize URL lacks a PKCE challenge: %s", loc)
	}
	if q.Get("client_id") != testClientID {
		t.Fatalf("authorize client_id = %q", q.Get("client_id"))
	}
	return q.Get("state")
}

func TestOIDCLoginIssuesASessionWithTheProvidersScopes(t *testing.T) {
	f := newFakeProvider(t)
	f.claims = map[string]any{
		"preferred_username": "dana",
		"tenant":             "acme",
		"groups":             []string{"platform"},
		"kubeport":           map[string]any{"workspaces": []string{"team-a"}},
	}
	st := f.store(t)

	loc, err := st.OIDCStart()
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if !strings.HasPrefix(loc, f.srv.URL+"/authorize?") {
		t.Fatalf("start returned %q", loc)
	}
	token, p, _, err := st.OIDCFinish(stateFrom(t, loc), "code-1")
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if got, want := p.QualifiedUser(), "dana@acme"; got != want {
		t.Fatalf("principal = %q, want %q", got, want)
	}
	if err := p.Authorize("team-a"); err != nil {
		t.Fatalf("SSO scopes lost: %v", err)
	}
	if err := p.Authorize("team-b"); err == nil {
		t.Fatal("a workspace outside the claim was allowed")
	}

	got, err := st.Authenticate(requestWithToken(token))
	if err != nil {
		t.Fatalf("session from SSO: %v", err)
	}
	if got.QualifiedUser() != "dana@acme" {
		t.Fatalf("session principal = %q", got.QualifiedUser())
	}
}

func TestOIDCDerivesTheTenantFromEmailWhenNoClaimSays(t *testing.T) {
	f := newFakeProvider(t)
	f.claims = map[string]any{"email": "erin@corp.example", "sub": "u-1"}
	st := f.store(t)
	loc, err := st.OIDCStart()
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	_, p, _, err := st.OIDCFinish(stateFrom(t, loc), "code-1")
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if got, want := p.QualifiedUser(), "erin@corp.example"; got != want {
		t.Fatalf("principal = %q, want %q", got, want)
	}
	if p.IsPlatformAdmin() {
		t.Fatal("OIDC login without platform-admin group must never become PlatformAdmin")
	}
}

func TestOIDCSessionStripsWorkspaceGroupsAndBoundsPendingStates(t *testing.T) {
	f := newFakeProvider(t)
	f.claims = map[string]any{
		"preferred_username": "mallory",
		"tenant":             "corp",
		"groups":             []string{"kp:workspace:victim", "system:masters", "eng"},
	}
	st := f.store(t)
	loc, err := st.OIDCStart()
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	_, p, _, err := st.OIDCFinish(stateFrom(t, loc), "code-1")
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if p.IsPlatformAdmin() {
		t.Fatal("OIDC user without kp:platform-admin must not be PlatformAdmin")
	}
	for _, g := range p.Groups {
		if g == "kp:workspace:victim" || g == "system:masters" {
			t.Fatalf("unexpected privileged group %q in %v", g, p.Groups)
		}
	}

	// Verify pending map never grows beyond maxPendingOIDCStates.
	now := time.Now()
	st.oidc.mu.Lock()
	for i := range maxPendingOIDCStates + 10 {
		st.oidc.pending["seed-"+string(rune('a'+i%26))+"-"+time.Duration(i).String()] = pendingLogin{
			verifier: "v",
			expires:  now.Add(time.Duration(i+1) * time.Second),
		}
	}
	st.oidc.mu.Unlock()
	if _, err := st.OIDCStart(); err != nil {
		t.Fatalf("start at capacity: %v", err)
	}
	st.oidc.mu.Lock()
	n := len(st.oidc.pending)
	st.oidc.mu.Unlock()
	if n > maxPendingOIDCStates {
		t.Fatalf("pending OIDC state count = %d, exceeds cap %d", n, maxPendingOIDCStates)
	}
}

func TestOIDCRejectsASignatureThatDoesNotVerify(t *testing.T) {
	f := newFakeProvider(t)
	f.claims = map[string]any{"preferred_username": "dana", "tenant": "acme"}
	f.tamper = true
	st := f.store(t)
	loc, _ := st.OIDCStart()
	if _, _, _, err := st.OIDCFinish(stateFrom(t, loc), "code-1"); err == nil {
		t.Fatal("a forged signature was accepted")
	}
}

func TestOIDCRejectsAnotherClientsToken(t *testing.T) {
	f := newFakeProvider(t)
	// A provider issuing for a different client must not log anyone in: that
	// token was meant for another application.
	f.claims = map[string]any{"preferred_username": "dana", "tenant": "acme", "aud": "someone-else"}
	st := f.store(t)
	loc, _ := st.OIDCStart()
	if _, _, _, err := st.OIDCFinish(stateFrom(t, loc), "code-1"); err == nil {
		t.Fatal("a token for another client was accepted")
	}
}

func TestOIDCRejectsAReplayedCallback(t *testing.T) {
	f := newFakeProvider(t)
	f.claims = map[string]any{"preferred_username": "dana", "tenant": "acme"}
	st := f.store(t)
	loc, _ := st.OIDCStart()
	state := stateFrom(t, loc)
	if _, _, _, err := st.OIDCFinish(state, "code-1"); err != nil {
		t.Fatalf("first finish: %v", err)
	}
	if _, _, _, err := st.OIDCFinish(state, "code-1"); err == nil {
		t.Fatal("the same callback was redeemed twice")
	}
}

func TestOIDCRejectsAnExpiredToken(t *testing.T) {
	f := newFakeProvider(t)
	f.claims = map[string]any{
		"preferred_username": "dana", "tenant": "acme",
		"exp": time.Now().Add(-time.Minute).Unix(),
	}
	st := f.store(t)
	loc, _ := st.OIDCStart()
	if _, _, _, err := st.OIDCFinish(stateFrom(t, loc), "code-1"); err == nil {
		t.Fatal("an expired id_token was accepted")
	}
}

func TestOIDCStartWithoutAProviderSaysSo(t *testing.T) {
	st, err := New(&Options{AllowAnonymous: true})
	if err != nil {
		t.Fatalf("build store: %v", err)
	}
	if _, err := st.OIDCStart(); err == nil {
		t.Fatal("OIDCStart succeeded with no provider configured")
	}
	if st.OIDCEnabled() {
		t.Fatal("OIDCEnabled reported a provider")
	}
}

func TestAudienceMatchesBothSpellings(t *testing.T) {
	if !audienceMatches(json.RawMessage(`"a"`), "a") {
		t.Fatal("string audience rejected")
	}
	if !audienceMatches(json.RawMessage(`["b","a"]`), "a") {
		t.Fatal("array audience rejected")
	}
	if audienceMatches(json.RawMessage(`["b"]`), "a") {
		t.Fatal("a foreign audience matched")
	}
	if audienceMatches(json.RawMessage(`{}`), "a") {
		t.Fatal("a malformed audience matched")
	}
}

func TestOIDCRejectsMissingExpiry(t *testing.T) {
	f := newFakeProvider(t)
	f.claims = map[string]any{"preferred_username": "dana", "tenant": "acme", "exp": 0}
	st := f.store(t)
	loc, _ := st.OIDCStart()
	if _, _, _, err := st.OIDCFinish(stateFrom(t, loc), "code-1"); err == nil {
		t.Fatal("id_token with missing/zero exp was accepted")
	}
}

func TestOIDCJWKSRotationRefreshesOnUnknownKid(t *testing.T) {
	f := newFakeProvider(t)
	f.claims = map[string]any{"preferred_username": "dana", "tenant": "acme"}
	st := f.store(t)

	// First login populates JWKS cache with key-1.
	loc1, err := st.OIDCStart()
	if err != nil {
		t.Fatalf("start 1: %v", err)
	}
	if _, _, _, err := st.OIDCFinish(stateFrom(t, loc1), "code-1"); err != nil {
		t.Fatalf("finish 1: %v", err)
	}

	// Rotate key and kid at the provider; bypass cooldown in test by backdating jwksAt.
	newKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rotated key: %v", err)
	}
	f.key = newKey
	f.kid = "rotated-key-2"
	st.oidc.mu.Lock()
	st.oidc.jwksAt = time.Now().Add(-time.Minute)
	st.oidc.mu.Unlock()

	loc2, err := st.OIDCStart()
	if err != nil {
		t.Fatalf("start 2: %v", err)
	}
	if _, _, _, err := st.OIDCFinish(stateFrom(t, loc2), "code-2"); err != nil {
		t.Fatalf("finish after JWKS rotation failed: %v", err)
	}
}
