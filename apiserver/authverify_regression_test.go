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

package apiserver

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/apiserver/sts"
)

func mintTestEdDSAJWT(t *testing.T, priv ed25519.PrivateKey, claims map[string]any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]any{"alg": "EdDSA", "typ": "JWT", "kid": "k1"})
	pay, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pay)
	sig := ed25519.Sign(priv, []byte(input))
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestAuthVerifyFallsThroughFromSTSToTrustedJWKS(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "kid": "k1",
				"x": base64.RawURLEncoding.EncodeToString(pub),
			}},
		})
	}))
	defer jwksSrv.Close()

	keys, err := auth.New(&auth.Options{
		TrustedJWKSURL:    jwksSrv.URL,
		TrustedJWTIssuer:  "https://idp.example.com",
		TrustedHTTPClient: jwksSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	stsIssuer, err := sts.NewIssuer("https://console.example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	k8sSrv := newFakeLocalAPIServer(t)
	srv := newStandaloneTestServer(t, k8sSrv.URL)
	srv.keys = keys
	srv.sts = stsIssuer

	oidcJWT := mintTestEdDSAJWT(t, priv, map[string]any{
		"iss":        "https://idp.example.com",
		"sub":        "alice@example.com",
		"namespaces": []string{"team-a"},
		"exp":        time.Now().Add(time.Hour).Unix(),
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/auth/verify?namespace=team-a", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+oidcJWT)
	rec := httptest.NewRecorder()
	srv.authVerify(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected trusted OIDC JWT to pass /v1/auth/verify via STS fallthrough, got %d: %s", rec.Code, rec.Body.String())
	}

	// Audience mismatch on a real STS JWT must still fail with 403 immediately.
	stsTok, err := stsIssuer.Issue(&sts.TokenRequest{
		Subject: "alice", Namespace: "team-a", Audience: "fileserver", Scope: "files:rw",
	})
	if err != nil {
		t.Fatal(err)
	}
	reqBadAud := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/auth/verify?namespace=team-a&audience=other", http.NoBody)
	reqBadAud.Header.Set("Authorization", "Bearer "+stsTok.AccessToken)
	recBadAud := httptest.NewRecorder()
	srv.authVerify(recBadAud, reqBadAud)
	if recBadAud.Code != http.StatusForbidden {
		t.Fatalf("expected STS audience mismatch to return 403, got %d: %s", recBadAud.Code, recBadAud.Body.String())
	}
}
