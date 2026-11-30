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
	"strings"
	"sync"
	"testing"

	"github.com/scclabs/kubeport/apiserver/raw"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

func TestV1JWKSEndpointIsPublicAndMatchesSTSIssuer(t *testing.T) {
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "bob", KeyID: "west"}, Hash: identity.HashToken(westSecret)},
	})
	s := newStandaloneTestServer(t, "http://127.0.0.1:1", func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/.well-known/jwks.json", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("JWKS status = %d, want 200", resp.StatusCode)
	}
	var jwks struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&jwks); err != nil {
		t.Fatalf("decode JWKS: %v", err)
	}
	if len(jwks.Keys) != 1 || jwks.Keys[0]["kty"] != "OKP" || jwks.Keys[0]["crv"] != "Ed25519" {
		t.Fatalf("unexpected JWKS: %+v", jwks)
	}

	if st, _ := postJSONStatus(t, srv, "/v1/sts/token", "", map[string]any{"cluster": "gpu-bj-1", "namespace": "ws-a"}); st != http.StatusUnauthorized {
		t.Fatalf("unauthenticated STS status = %d, want 401", st)
	}
	if st, _ := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{"cluster": "az2", "namespace": "ws-a"}); st != http.StatusNotFound {
		t.Fatalf("unknown cluster STS status = %d, want 404", st)
	}

	st, body := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{
		"cluster":     "gpu-bj-1",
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

func TestV1IdempotencyMiddlewareReplayAndConflict(t *testing.T) {
	var mu sync.Mutex
	var store map[string]any
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveNamespaceGet(w, r, nil) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box-1":
			if store == nil {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
				return
			}
			_ = json.NewEncoder(w).Encode(store)
		case r.Method == http.MethodPost && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes":
			rawBody, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(rawBody, &store)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write(rawBody)
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
	})
	s1 := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	s2 := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv1 := newTestHTTPServer(t, s1)
	srv2 := newTestHTTPServer(t, s2)

	do := func(srv *httptest.Server, secret, path, body, key string) (int, http.Header, []byte) {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, b
	}

	if st0, _, _ := do(srv1, "", "/v1/raw/namespaces/team-a/devboxes", `{"name":"box-1","image":"ubuntu"}`, "idem-123"); st0 != http.StatusUnauthorized {
		t.Fatalf("unauthenticated call: code=%d, want 401", st0)
	}
	st1, _, b1 := do(srv1, testSecret, "/v1/raw/namespaces/team-a/devboxes", `{"name":"box-1","image":"ubuntu"}`, "idem-123")
	if st1 != http.StatusCreated {
		t.Fatalf("first call: code=%d body=%s", st1, b1)
	}
	// Replay hits a completely separate replica (srv2) using persisted K8s annotations.
	st2, h2, b2 := do(srv2, testSecret, "/v1/raw/namespaces/team-a/devboxes", `{"name":"box-1","image":"ubuntu"}`, "idem-123")
	if st2 != http.StatusOK || h2.Get("X-Idempotency-Replayed") != "true" {
		t.Fatalf("replica-2 replay failed: code=%d hdr=%v body=%s", st2, h2, b2)
	}
	st3, _, b3 := do(srv2, testSecret, "/v1/raw/namespaces/team-a/devboxes", `{"name":"box-1","image":"python:3.12"}`, "idem-123")
	if st3 != http.StatusConflict {
		t.Fatalf("conflict call: code=%d body=%s", st3, b3)
	}
	huge := strings.Repeat("a", raw.MaxBody+1)
	if stHuge, _, _ := do(srv1, testSecret, "/v1/raw/namespaces/team-a/devboxes", huge, "idem-huge"); stHuge != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", stHuge)
	}
}

func TestApplyMultiDocNamespaceIsolationAndDryRun(t *testing.T) {
	var patchedPaths []string
	var lastDryRun []string
	var lastPatchBody []byte
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveNamespaceGet(w, r, nil) {
			return
		}
		if r.Method == http.MethodPatch {
			lastPatchBody, _ = io.ReadAll(r.Body)
			patchedPaths = append(patchedPaths, r.URL.Path)
			lastDryRun = r.URL.Query()["dryRun"]
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer apiSrv.Close()

	s := newStandaloneTestServer(t, apiSrv.URL)
	srv := newTestHTTPServer(t, s)

	// Cross-namespace header vs metadata.namespace mismatch -> 400.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/apply",
		strings.NewReader(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-b"}}`))
	req.Header.Set("Authorization", "Bearer "+westSecret)
	req.Header.Set("X-Kubeport-Namespace", "team-a")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("cross-namespace apply status = %d, want 400", resp.StatusCode)
	}

	// Multi-document YAML applies cleanly and strips status/managedFields.
	multiYAML := "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: team-a\n---\napiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: box-1\n  namespace: team-a\n  managedFields:\n    - manager: kubectl\nstatus:\n  phase: Running\nspec:\n  image: ubuntu:24.04\n"
	st, body := postJSONStatus(t, srv, "/v1/apply?dryRun=true", westSecret, map[string]any{"manifest": multiYAML})
	if st != http.StatusOK {
		t.Fatalf("multi-doc dryRun apply = %d body=%s", st, body)
	}
	var out struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Total != 2 {
		t.Fatalf("expected 2 apply results, got %s", body)
	}
	if len(lastDryRun) != 1 || lastDryRun[0] != "All" || len(patchedPaths) != 2 {
		t.Fatalf("unexpected dryRun=%v paths=%v", lastDryRun, patchedPaths)
	}
	if strings.Contains(string(lastPatchBody), `"status"`) || strings.Contains(string(lastPatchBody), `"managedFields"`) {
		t.Fatalf("expected status/managedFields stripped, got %s", lastPatchBody)
	}

	// Canonical namespaced apply route (/v1/namespaces/{ns}/apply) and workspace alias
	// accept raw YAML, inject the URL namespace when metadata.namespace is omitted,
	// and reject conflicting metadata.namespace or X-Kubeport-Namespace headers.
	devboxYAML := "apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: box-1\nspec:\n  image: ubuntu:24.04\n"
	for _, path := range []string{"/v1/namespaces/team-a/apply", "/v1/workspaces/team-a/apply"} {
		before := len(patchedPaths)
		nsReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader(devboxYAML))
		nsReq.Header.Set("Authorization", "Bearer "+westSecret)
		nsReq.Header.Set("Content-Type", "application/yaml")
		nsResp, err := http.DefaultClient.Do(nsReq)
		if err != nil {
			t.Fatal(err)
		}
		nsBody, _ := io.ReadAll(nsResp.Body)
		_ = nsResp.Body.Close()
		if nsResp.StatusCode != http.StatusOK {
			t.Fatalf("POST %s = %d (%s), want 200", path, nsResp.StatusCode, nsBody)
		}
		if len(patchedPaths) != before+1 || !strings.Contains(patchedPaths[len(patchedPaths)-1], "/namespaces/team-a/devboxes/box-1") {
			t.Fatalf("POST %s patched unexpected path %v", path, patchedPaths)
		}
	}

	mismatchReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/namespaces/team-a/apply",
		strings.NewReader("apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: box-1\n  namespace: team-b\n"))
	mismatchReq.Header.Set("Authorization", "Bearer "+westSecret)
	mismatchReq.Header.Set("Content-Type", "application/yaml")
	mismatchResp, err := http.DefaultClient.Do(mismatchReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = mismatchResp.Body.Close()
	if mismatchResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("namespaced apply metadata mismatch = %d, want 400", mismatchResp.StatusCode)
	}

	hdrMismatchReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/namespaces/team-a/apply",
		strings.NewReader(devboxYAML))
	hdrMismatchReq.Header.Set("Authorization", "Bearer "+westSecret)
	hdrMismatchReq.Header.Set("Content-Type", "application/yaml")
	hdrMismatchReq.Header.Set("X-Kubeport-Namespace", "team-b")
	hdrMismatchResp, err := http.DefaultClient.Do(hdrMismatchReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = hdrMismatchResp.Body.Close()
	if hdrMismatchResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("namespaced apply header mismatch = %d, want 400", hdrMismatchResp.StatusCode)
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
