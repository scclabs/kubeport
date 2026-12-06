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
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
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
