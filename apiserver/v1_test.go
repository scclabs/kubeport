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
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

func TestV1JWKSEndpointIsPublicAndMatchesSTSIssuer(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveNamespaceGet(w, r, map[string]bool{"ws-a": true}) {
			return
		}
		http.NotFound(w, r)
	}))
	defer k8sSrv.Close()

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all", Namespaces: []string{"*"}}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "bob", KeyID: "west", Namespaces: []string{"ws-a"}}, Hash: identity.HashToken(westSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	for _, jwksPath := range []string{"/.well-known/jwks.json", "/v1/.well-known/jwks.json"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+jwksPath, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			t.Fatalf("%s status = %d, want 200", jwksPath, resp.StatusCode)
		}
		var jwks struct {
			Keys []map[string]string `json:"keys"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&jwks); err != nil {
			_ = resp.Body.Close()
			t.Fatalf("decode JWKS: %v", err)
		}
		_ = resp.Body.Close()
		if len(jwks.Keys) != 1 || jwks.Keys[0]["kty"] != "OKP" || jwks.Keys[0]["crv"] != "Ed25519" {
			t.Fatalf("unexpected JWKS: %+v", jwks)
		}
	}

	if st, _ := postJSONStatus(t, srv, "/v1/sts/token", "", map[string]any{"namespace": "ws-a"}); st != http.StatusUnauthorized {
		t.Fatalf("unauthenticated STS status = %d, want 401", st)
	}
	// Arbitrary unapproved audience or scope is rejected (S-09).
	if st, _ := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{"namespace": "ws-a", "audience": "evil-svc"}); st != http.StatusBadRequest {
		t.Fatalf("unapproved STS audience status = %d, want 400", st)
	}
	if st, _ := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{"namespace": "ws-a", "audience": "fileserver", "scope": "admin:root"}); st != http.StatusBadRequest {
		t.Fatalf("unapproved STS scope status = %d, want 400", st)
	}

	st, body := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{
		"namespace":   "ws-a",
		"audience":    "ssh-gateway",
		"scope":       "ssh:connect",
		"ttl_seconds": 300,
	})
	if st != http.StatusOK {
		t.Fatalf("authorized STS status = %d, body = %s", st, body)
	}
	var tokResp sts.TokenResponse
	if err := json.Unmarshal(body, &tokResp); err != nil {
		t.Fatalf("decode STS response: %v", err)
	}
	claims, err := s.sts.Verify(tokResp.AccessToken)
	if err != nil {
		t.Fatalf("Verify minted STS token: %v", err)
	}
	if claims.Audience != "ssh-gateway" || claims.Namespace != "ws-a" || claims.Workspace != "ws-a" || claims.Cluster != "gpu-bj-1" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
}

func TestValidResourceNameAndBoundedBuffer(t *testing.T) {
	for _, ok := range []string{"vol-1", "data.01", "a"} {
		if !validResourceName(ok) {
			t.Fatalf("validResourceName(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", ".", "..", "../etc", "a/b", "-bad"} {
		if validResourceName(bad) {
			t.Fatalf("validResourceName(%q) = true, want false", bad)
		}
	}
	buf := newBoundedBuffer(5)
	_, _ = buf.Write([]byte("abcdef"))
	if got := buf.String(); got != "abcde" || !buf.Truncated() {
		t.Fatalf("bounded buffer = (%q, %v)", got, buf.Truncated())
	}
}

func TestRPCRemovedAndK8sProxyRemoved(t *testing.T) {
	s := newStandaloneTestServer(t, "http://127.0.0.1:1")
	srv := newTestHTTPServer(t, s)
	if st, _ := postJSONStatus(t, srv, "/v1/rpc/kubeport.v1.ClusterService/List", testSecret, map[string]any{}); st == http.StatusOK {
		t.Fatal("ConnectRPC endpoint unexpectedly answered 200")
	}
	if st, _ := getStatus(t, srv, "/k8s/clusters/gpu-bj-1/api/v1/pods", testSecret); st == http.StatusOK {
		t.Fatal("/k8s/clusters/* proxy unexpectedly answered 200")
	}
}

func postJSONStatus(t *testing.T, srv *httptest.Server, path, secret string, payload any) (status int, body []byte) {
	t.Helper()
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, bytes.NewReader(payloadBytes))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("POST %s read: %v", path, err)
	}
	return resp.StatusCode, body
}

func TestV1VersionEndpointReportsBuildIdentity(t *testing.T) {
	s := newStandaloneTestServer(t, "http://127.0.0.1:1")
	srv := newTestHTTPServer(t, s)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/version", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("version status = %d, want 200", resp.StatusCode)
	}
	var body struct {
		Version   string `json:"version"`
		Commit    string `json:"commit"`
		BuildDate string `json:"buildDate"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode version: %v", err)
	}
	// Dev and release builds must both identify themselves; a missing field is
	// what makes a stale `make watch-api` binary indistinguishable from HEAD.
	if body.Version == "" || body.Commit == "" || body.BuildDate == "" {
		t.Fatalf("version response missing build identity: %+v", body)
	}
}
