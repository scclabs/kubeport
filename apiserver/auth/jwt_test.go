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
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scclabs/kubeport/pkg/identity"
)

func signTestEdDSAJWT(t *testing.T, priv ed25519.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "EdDSA", "typ": "JWT", "kid": kid})
	payJSON, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sig := ed25519.Sign(priv, []byte(input))
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestTrustedJWKSAuthentication(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "OKP",
				"crv": "Ed25519",
				"alg": "EdDSA",
				"use": "sig",
				"kid": "idp-k1",
				"x":   base64.RawURLEncoding.EncodeToString(pub),
			}},
		})
	}))
	defer jwksSrv.Close()

	st, err := New(&Options{
		TrustedJWKSURL:   jwksSrv.URL,
		TrustedJWTIssuer: "https://auth.example.com",
	})
	if err != nil {
		t.Fatalf("New auth store with TrustedJWKSURL: %v", err)
	}

	now := time.Now()
	validTok := signTestEdDSAJWT(t, priv, "idp-k1", map[string]any{
		"iss":        "https://auth.example.com",
		"sub":        "alice@acme",
		"namespaces": []string{"team-a"},
		"exp":        now.Add(time.Minute).Unix(),
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+validTok)
	p, err := st.Authenticate(req)
	if err != nil {
		t.Fatalf("Authenticate valid JWT: %v", err)
	}
	if p.User != "alice@acme" {
		t.Fatalf("unexpected principal: %+v", p)
	}
	if !p.AllowsNamespace("team-a") || p.AllowsNamespace("team-b") {
		t.Fatalf("unexpected namespace scope on JWT principal: %+v", p)
	}

	// Missing namespace claims fail closed instead of granting cluster admin.
	// (No kid: the verifier falls back to the unique EdDSA key.)
	bare := signTestEdDSAJWT(t, priv, "", map[string]any{
		"iss": "https://auth.example.com",
		"sub": "bob@acme",
		"exp": now.Add(time.Minute).Unix(),
	})
	reqBare := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
	reqBare.Header.Set("Authorization", "Bearer "+bare)
	if bp, err := st.Authenticate(reqBare); err == nil {
		t.Fatalf("JWT without namespaces must be rejected, got %+v", bp)
	}

	// A cluster-admin JWT is rejected unless the gateway opts in.
	platform := signTestEdDSAJWT(t, priv, "idp-k1", map[string]any{
		"iss":        "https://auth.example.com",
		"sub":        "platform",
		"namespaces": []string{"*"},
		"exp":        now.Add(time.Minute).Unix(),
	})
	reqPlat := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
	reqPlat.Header.Set("Authorization", "Bearer "+platform)
	// A JWT may not grant cluster admin unless the gateway opts in.
	if pp, err := st.Authenticate(reqPlat); err == nil {
		t.Fatalf(`JWT with namespaces ["*"] must be rejected by default, got %+v`, pp)
	}
	adminSt, err := New(&Options{
		TrustedJWKSURL:       jwksSrv.URL,
		TrustedJWTIssuer:     "https://auth.example.com",
		TrustedJWTAllowAdmin: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if pp, err := adminSt.Authenticate(reqPlat); err != nil || !pp.IsClusterAdmin() || !pp.AllowsNamespace("team-a") || !pp.AllowsNamespace("acme") {
		t.Fatalf("opted-in admin JWT: %+v err=%v", pp, err)
	}

	// Wrong issuer must be rejected.
	wrongIss := signTestEdDSAJWT(t, priv, "idp-k1", map[string]any{
		"iss": "https://evil.example",
		"sub": "alice@acme",
		"exp": now.Add(time.Minute).Unix(),
	})
	reqBad := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
	reqBad.Header.Set("Authorization", "Bearer "+wrongIss)
	if _, err := st.Authenticate(reqBad); err == nil {
		t.Fatal("expected error for untrusted issuer")
	}

	// Expired JWT must be rejected.
	expired := signTestEdDSAJWT(t, priv, "idp-k1", map[string]any{
		"iss": "https://auth.example.com",
		"sub": "alice@acme",
		"exp": now.Add(-5 * time.Minute).Unix(),
	})
	reqExp := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
	reqExp.Header.Set("Authorization", "Bearer "+expired)
	if _, err := st.Authenticate(reqExp); err == nil {
		t.Fatal("expected error for expired JWT")
	}
}

func TestTrustedJWTGroupMapping(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig", "kid": "idp-k1",
				"x": base64.RawURLEncoding.EncodeToString(pub),
			}},
		})
	}))
	defer jwksSrv.Close()

	st, err := New(&Options{
		TrustedJWKSURL:            jwksSrv.URL,
		TrustedJWTIssuer:          "https://auth.example.com",
		TrustedJWTGroupsClaim:     "groups",
		TrustedJWTNamespacePrefix: "kp-ns-",
		TrustedJWTAdminGroup:      "kp-admins",
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	claims := func(extra map[string]any) map[string]any {
		base := map[string]any{
			"iss": "https://auth.example.com",
			"sub": "alice@acme",
			"exp": now.Add(time.Minute).Unix(),
		}
		for k, v := range extra {
			base[k] = v
		}
		return base
	}
	authenticate := func(extra map[string]any) (*identity.Principal, error) {
		tok := signTestEdDSAJWT(t, priv, "idp-k1", claims(extra))
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+tok)
		return st.Authenticate(req)
	}

	got, err := authenticate(map[string]any{"groups": []string{"kp-ns-team-a", "kp-ns-team-b", "everyone"}})
	if err != nil {
		t.Fatalf("group-mapped JWT rejected: %v", err)
	}
	if !got.AllowsNamespace("team-a") || !got.AllowsNamespace("team-b") || got.AllowsNamespace("everyone") {
		t.Fatalf("unexpected group-derived namespaces: %+v", got)
	}

	// An explicit namespaces claim wins over group membership.
	got, err = authenticate(map[string]any{"namespaces": []string{"explicit"}, "groups": []string{"kp-ns-team-a"}})
	if err != nil {
		t.Fatalf("explicit namespace JWT rejected: %v", err)
	}
	if !got.AllowsNamespace("explicit") || got.AllowsNamespace("team-a") {
		t.Fatalf("explicit namespaces must win over groups: %+v", got)
	}

	// Admin-group membership is an explicit operator grant.
	got, err = authenticate(map[string]any{"groups": []string{"kp-admins", "kp-ns-team-a"}})
	if err != nil {
		t.Fatalf("admin-group JWT rejected: %v", err)
	}
	if !got.IsClusterAdmin() {
		t.Fatalf("kp-admins member must be cluster admin: %+v", got)
	}

	// Groups without a mapped prefix fail closed.
	if _, err := authenticate(map[string]any{"groups": []string{"everyone"}}); err == nil {
		t.Fatal("groups without a mapped namespace must be rejected")
	}
}

func signTestRS256JWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid})
	payJSON, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestJWKSHardeningAlgExponentAndAmbiguousKid(t *testing.T) {
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	var keys []map[string]any
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	}))
	defer jwksSrv.Close()

	now := time.Now()
	claims := map[string]any{
		"iss":        "https://auth.example.com",
		"sub":        "alice@acme",
		"namespaces": []string{"team-a"},
		"exp":        now.Add(time.Minute).Unix(),
	}

	// 1. Multiple matching keys with empty kid in JWT must be rejected as ambiguous.
	keys = []map[string]any{
		{"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig", "kid": "k1", "x": base64.RawURLEncoding.EncodeToString(pub1)},
		{"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig", "kid": "k2", "x": base64.RawURLEncoding.EncodeToString(pub2)},
	}
	st, err := New(&Options{TrustedJWKSURL: jwksSrv.URL, TrustedJWTIssuer: "https://auth.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	noKidTok := signTestEdDSAJWT(t, priv1, "", claims)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+noKidTok)
	if _, err := st.Authenticate(req); err == nil {
		t.Fatal("empty kid with multiple matching keys must fail deterministically")
	}

	// 2. RSA JWK with non-RS256 alg, even/small e, or oversized e must be skipped; valid RS256 works.
	keys = []map[string]any{
		{
			"kty": "RSA", "alg": "RS512", "use": "sig", "kid": "bad-alg",
			"n": base64.RawURLEncoding.EncodeToString(rsaPriv.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(rsaPriv.E)).Bytes()),
		},
		{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "bad-even-e",
			"n": base64.RawURLEncoding.EncodeToString(rsaPriv.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString([]byte{2}),
		},
		{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "bad-big-e",
			"n": base64.RawURLEncoding.EncodeToString(rsaPriv.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString([]byte{1, 0, 0, 0, 1}),
		},
		{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "good-rsa",
			"n": base64.RawURLEncoding.EncodeToString(rsaPriv.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(rsaPriv.E)).Bytes()),
		},
	}
	st2, err := New(&Options{TrustedJWKSURL: jwksSrv.URL, TrustedJWTIssuer: "https://auth.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	for _, badKid := range []string{"bad-alg", "bad-even-e", "bad-big-e"} {
		tok := signTestRS256JWT(t, rsaPriv, badKid, claims)
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
		r.Header.Set("Authorization", "Bearer "+tok)
		if _, err := st2.Authenticate(r); err == nil {
			t.Fatalf("RSA key %q must be rejected", badKid)
		}
	}
	goodTok := signTestRS256JWT(t, rsaPriv, "good-rsa", claims)
	rGood := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
	rGood.Header.Set("Authorization", "Bearer "+goodTok)
	if p, err := st2.Authenticate(rGood); err != nil || p.User != "alice@acme" {
		t.Fatalf("valid RS256 key failed: p=%+v err=%v", p, err)
	}
}

func TestJWKSKeyRotationAndUnknownKidThrottling(t *testing.T) {
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, priv2, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	keys := []map[string]any{{
		"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig", "kid": "k1",
		"x": base64.RawURLEncoding.EncodeToString(pub1),
	}}
	var fetchCount atomic.Int32
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetchCount.Add(1)
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	}))
	defer jwksSrv.Close()

	clock := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clock
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		clock = clock.Add(d)
		clockMu.Unlock()
	}

	jv, err := newJWKSVerifier(&TrustedJWTOptions{
		JWKSURL: jwksSrv.URL,
		Issuer:  "https://auth.example.com",
		Now:     nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	emptyKeys, _ := identity.NewStore(nil, false)
	st := &Store{jwt: jv, keys: emptyKeys}

	authWith := func(ctx context.Context, tok string) (*identity.Principal, error) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/overview", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+tok)
		return st.Authenticate(req)
	}

	claims := func() map[string]any {
		return map[string]any{
			"iss":        "https://auth.example.com",
			"sub":        "alice@acme",
			"namespaces": []string{"team-a"},
			"exp":        nowFn().Add(time.Hour).Unix(),
		}
	}

	// 1. Initial authentication warms JWKS cache with k1.
	if p, err := authWith(t.Context(), signTestEdDSAJWT(t, priv1, "k1", claims())); err != nil || p.User != "alice@acme" {
		t.Fatalf("initial k1 auth failed: p=%+v err=%v", p, err)
	}
	if got := fetchCount.Load(); got != 1 {
		t.Fatalf("initial JWKS fetches = %d, want 1", got)
	}

	// 2. Mid-TTL IdP key rotation (30s < 5m TTL, >= 10s unknown-kid gap):
	// adding k2 must succeed immediately without waiting 5 minutes.
	advance(30 * time.Second)
	mu.Lock()
	keys = append(keys, map[string]any{
		"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig", "kid": "k2",
		"x": base64.RawURLEncoding.EncodeToString(pub2),
	})
	mu.Unlock()

	if p, err := authWith(t.Context(), signTestEdDSAJWT(t, priv2, "k2", claims())); err != nil || p.User != "alice@acme" {
		t.Fatalf("rotated k2 mid-TTL auth failed: p=%+v err=%v", p, err)
	}
	if got := fetchCount.Load(); got != 2 {
		t.Fatalf("post-rotation JWKS fetches = %d, want 2", got)
	}

	// 3. Unknown-kid storm within minUnknownKeyRefreshGap (10s) must be throttled
	// and never hit the upstream JWKS endpoint.
	advance(2 * time.Second)
	for _, bogusKid := range []string{"unknown-1", "unknown-2", "unknown-3"} {
		if _, err := authWith(t.Context(), signTestEdDSAJWT(t, priv2, bogusKid, claims())); err == nil {
			t.Fatalf("unknown kid %q must be rejected", bogusKid)
		}
	}
	if got := fetchCount.Load(); got != 2 {
		t.Fatalf("throttled unknown kids must not fetch JWKS: got %d, want 2", got)
	}

	// 4. Once minUnknownKeyRefreshGap elapses, an unknown kid may refresh once more.
	advance(minUnknownKeyRefreshGap)
	if _, err := authWith(t.Context(), signTestEdDSAJWT(t, priv2, "still-unknown", claims())); err == nil {
		t.Fatal("still-unknown kid must be rejected")
	}
	if got := fetchCount.Load(); got != 3 {
		t.Fatalf("post-gap unknown kid JWKS fetches = %d, want 3", got)
	}
}

func TestJWKSRefreshDetachesCancelledCallerContext(t *testing.T) {
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		select {
		case <-release:
		case <-r.Context().Done():
			http.Error(w, "upstream aborted", http.StatusRequestTimeout)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig", "kid": "k1",
				"x": base64.RawURLEncoding.EncodeToString(pub1),
			}},
		})
	}))
	defer jwksSrv.Close()

	st, err := New(&Options{
		TrustedJWKSURL:   jwksSrv.URL,
		TrustedJWTIssuer: "https://auth.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	tok := signTestEdDSAJWT(t, priv1, "k1", map[string]any{
		"iss":        "https://auth.example.com",
		"sub":        "alice@acme",
		"namespaces": []string{"team-a"},
		"exp":        time.Now().Add(time.Hour).Unix(),
	})

	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()
	errCh1 := make(chan error, 1)
	go func() {
		req := httptest.NewRequestWithContext(ctx1, http.MethodGet, "/v1/overview", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+tok)
		_, err := st.Authenticate(req)
		errCh1 <- err
	}()

	<-entered
	errCh2 := make(chan error, 1)
	go func() {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+tok)
		_, err := st.Authenticate(req)
		errCh2 <- err
	}()
	time.Sleep(20 * time.Millisecond)

	// Cancelling caller 1 must not abort the singleflight JWKS fetch for caller 2.
	cancel1()
	close(release)

	if err := <-errCh2; err != nil {
		t.Fatalf("coalesced caller 2 failed after caller 1 cancelled: %v", err)
	}
	<-errCh1
}

func TestTrustedJWTRoleAndAudienceFailClosed(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig", "kid": "cloud-k1",
				"x": base64.RawURLEncoding.EncodeToString(pub),
			}},
		})
	}))
	defer jwksSrv.Close()

	st, err := New(&Options{
		TrustedJWKSURL:     jwksSrv.URL,
		TrustedJWTIssuer:   "https://cloud.example.com",
		TrustedJWTAudience: "kp-console:bz1-dev1",
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	auth := func(claims map[string]any) (*identity.Principal, error) {
		tok := signTestEdDSAJWT(t, priv, "cloud-k1", claims)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/whoami", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+tok)
		return st.Authenticate(req)
	}

	// workspace-viewer must stay strictly read-only (never escalate to workspace-member).
	pViewer, err := auth(map[string]any{
		"iss":        "https://cloud.example.com",
		"aud":        "kp-console:bz1-dev1",
		"sub":        "carol@acme",
		"role":       "workspace-viewer",
		"namespaces": []string{"team-a"},
		"exp":        now.Add(15 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("viewer JWT failed: %v", err)
	}
	if pViewer.EffectiveRole() != identity.RoleWorkspaceViewer || pViewer.CanWriteNamespace("team-a") || !pViewer.AllowsNamespace("team-a") {
		t.Fatalf("viewer JWT principal = %+v, want read-only workspace-viewer", pViewer)
	}

	// workspace-admin maps cleanly and stays scoped to its namespace.
	pAdmin, err := auth(map[string]any{
		"iss":        "https://cloud.example.com",
		"aud":        "kp-console:bz1-dev1",
		"sub":        "alice@acme",
		"role":       "workspace-admin",
		"namespaces": []string{"team-a"},
		"exp":        now.Add(15 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("workspace-admin JWT failed: %v", err)
	}
	if !pAdmin.IsWorkspaceAdmin("team-a") || pAdmin.IsClusterAdmin() {
		t.Fatalf("workspace-admin JWT principal = %+v", pAdmin)
	}

	// Cross-cluster replay (wrong aud) must be rejected.
	if _, err := auth(map[string]any{
		"iss":        "https://cloud.example.com",
		"aud":        "kp-console:other-cluster",
		"sub":        "alice@acme",
		"role":       "workspace-admin",
		"namespaces": []string{"team-a"},
		"exp":        now.Add(15 * time.Minute).Unix(),
	}); err == nil {
		t.Fatal("expected JWT with mismatched cluster audience to be rejected")
	}

	// Unknown role fails closed.
	if _, err := auth(map[string]any{
		"iss":        "https://cloud.example.com",
		"aud":        "kp-console:bz1-dev1",
		"sub":        "mallory@acme",
		"role":       "superadmin",
		"namespaces": []string{"team-a"},
		"exp":        now.Add(15 * time.Minute).Unix(),
	}); err == nil {
		t.Fatal("expected unknown role claim to fail closed")
	}

	// cluster-admin role on tenant namespace or without opt-in fails closed.
	if _, err := auth(map[string]any{
		"iss":        "https://cloud.example.com",
		"aud":        "kp-console:bz1-dev1",
		"sub":        "mallory@acme",
		"role":       "cluster-admin",
		"namespaces": []string{"team-a"},
		"exp":        now.Add(15 * time.Minute).Unix(),
	}); err == nil {
		t.Fatal("expected cluster-admin role with tenant namespace to fail closed")
	}
	if _, err := auth(map[string]any{
		"iss":        "https://cloud.example.com",
		"aud":        "kp-console:bz1-dev1",
		"sub":        "mallory@acme",
		"role":       "cluster-admin",
		"namespaces": []string{"*"},
		"exp":        now.Add(15 * time.Minute).Unix(),
	}); err == nil {
		t.Fatal("expected cluster-admin JWT to fail closed when AllowAdmin is false")
	}

	// Omitting role on an audience-bound delegated jump-link JWT must fail closed
	// rather than silently escalating a viewer to writable workspace-member.
	if _, err := auth(map[string]any{
		"iss":        "https://cloud.example.com",
		"aud":        "kp-console:bz1-dev1",
		"sub":        "carol@acme",
		"namespaces": []string{"team-a"},
		"exp":        now.Add(15 * time.Minute).Unix(),
	}); err == nil {
		t.Fatal("expected delegated jump-link JWT without role claim to fail closed")
	}

	// Prefix-wildcard namespace bypass (["a*", ..., "9*"]) and system-namespace
	// grants must be rejected outright.
	for _, badNS := range [][]string{
		{"a*", "b*", "k*", "t*"},
		{"team-*"},
		{"kube-system"},
		{"kubeport-system"},
		{"workspace-accounts"},
	} {
		if _, err := auth(map[string]any{
			"iss":        "https://cloud.example.com",
			"aud":        "kp-console:bz1-dev1",
			"sub":        "mallory@acme",
			"role":       "workspace-admin",
			"namespaces": badNS,
			"exp":        now.Add(15 * time.Minute).Unix(),
		}); err == nil {
			t.Fatalf("expected JWT namespaces %v to be rejected", badNS)
		}
	}
}

func TestSingleflightLeaderPanicFailsClosed(t *testing.T) {
	var g callGroup[*identity.Principal]
	entered := make(chan struct{})
	release := make(chan struct{})
	waiterErr := make(chan error, 1)

	go func() {
		defer func() { _ = recover() }()
		_, _ = g.Do("k", func() (*identity.Principal, error) {
			close(entered)
			<-release
			panic("boom")
		})
	}()

	<-entered
	go func() {
		p, err := g.Do("k", func() (*identity.Principal, error) {
			return &identity.Principal{User: "unexpected"}, nil
		})
		if p != nil && err == nil {
			waiterErr <- nil
			return
		}
		waiterErr <- err
	}()
	time.Sleep(15 * time.Millisecond)
	close(release)

	if err := <-waiterErr; err == nil {
		t.Fatal("coalesced waiter observed nil error after leader panic")
	}
}
