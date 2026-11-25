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
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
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
				"kid": "cloud-k1",
				"x":   base64.RawURLEncoding.EncodeToString(pub),
			}},
		})
	}))
	defer jwksSrv.Close()

	st, err := New(&Options{
		TrustedJWKSURL:   jwksSrv.URL,
		TrustedJWTIssuer: "https://cloud.kubeport.dev",
	})
	if err != nil {
		t.Fatalf("New auth store with TrustedJWKSURL: %v", err)
	}

	now := time.Now()
	validTok := signTestEdDSAJWT(t, priv, "cloud-k1", map[string]any{
		"iss":        "https://cloud.kubeport.dev",
		"sub":        "alice@acme",
		"groups":     []string{identity.GroupUser},
		"workspaces": []string{"team-a"},
		"exp":        now.Add(time.Minute).Unix(),
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+validTok)
	p, err := st.Authenticate(req)
	if err != nil {
		t.Fatalf("Authenticate valid JWT: %v", err)
	}
	if p.User != "alice@acme" || len(p.Workspaces) != 1 || p.Workspaces[0] != "team-a" {
		t.Fatalf("unexpected principal: %+v", p)
	}

	// Wrong issuer must be rejected.
	wrongIss := signTestEdDSAJWT(t, priv, "cloud-k1", map[string]any{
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
	expired := signTestEdDSAJWT(t, priv, "cloud-k1", map[string]any{
		"iss": "https://cloud.kubeport.dev",
		"sub": "alice@acme",
		"exp": now.Add(-5 * time.Minute).Unix(),
	})
	reqExp := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/overview", http.NoBody)
	reqExp.Header.Set("Authorization", "Bearer "+expired)
	if _, err := st.Authenticate(reqExp); err == nil {
		t.Fatal("expected error for expired JWT")
	}
}
