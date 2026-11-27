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
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"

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

	// 1. /.well-known/jwks.json must be accessible without Authorization.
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

	// 2. Unauthenticated POST /v1/sts/token is rejected (401).
	st, _ := postJSONStatus(t, srv, "/v1/sts/token", "", map[string]any{"cluster": "gpu-bj-1", "workspace": "ws-a"})
	if st != http.StatusUnauthorized {
		t.Fatalf("unauthenticated STS status = %d, want 401", st)
	}

	// 3. Unknown cluster (404) is rejected.
	st, _ = postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{"cluster": "az2", "workspace": "ws-a"})
	if st != http.StatusNotFound {
		t.Fatalf("unknown cluster STS status = %d, want 404", st)
	}

	// 4. In-scope request returns a signed Ed25519 JWT verifiable by the issuer.
	st, body := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{
		"cluster":     "gpu-bj-1",
		"workspace":   "ws-a",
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
	if claims.Audience != "ssh-gateway" || claims.Workspace != "ws-a" || claims.Cluster != "gpu-bj-1" || claims.Scope != "ssh:connect" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if tokResp.KeyID != jwks.Keys[0]["kid"] {
		t.Fatalf("kid mismatch: token=%q jwks=%q", tokResp.KeyID, jwks.Keys[0]["kid"])
	}
}

func TestV1IdempotencyMiddlewareReplayAndConflict(t *testing.T) {
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "bob", KeyID: "west"}, Hash: identity.HashToken(westSecret)},
	})
	s := newStandaloneTestServer(t, "http://127.0.0.1:1", func(cfg *Config) { cfg.KeysFile = keysPath })
	calls := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.withIdempotency(w, r, func(rw http.ResponseWriter, _ *http.Request) {
			calls++
			writeJSON(rw, http.StatusCreated, map[string]any{"call": calls})
		})
	})

	do := func(secret, path, body, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Idempotency-Key", key)
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if unauth := do("", "/v1/workspaces/team-a/trainjobs", `{"name":"job-1"}`, "idem-123"); unauth.Code != http.StatusUnauthorized || calls != 0 {
		t.Fatalf("unauthenticated call: code=%d calls=%d, want 401/0", unauth.Code, calls)
	}

	r1 := do(testSecret, "/v1/workspaces/team-a/trainjobs", `{"name":"job-1"}`, "idem-123")
	if r1.Code != http.StatusCreated || calls != 1 {
		t.Fatalf("first call: code=%d calls=%d", r1.Code, calls)
	}

	r2 := do(testSecret, "/v1/workspaces/team-a/trainjobs", `{"name":"job-1"}`, "idem-123")
	if r2.Code != http.StatusCreated || calls != 1 {
		t.Fatalf("replay call: code=%d calls=%d", r2.Code, calls)
	}
	if r2.Header().Get("X-Idempotency-Replayed") != "true" {
		t.Fatalf("expected X-Idempotency-Replayed=true header")
	}

	if leak := do("", "/v1/workspaces/team-a/trainjobs", `{"name":"job-1"}`, "idem-123"); leak.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated replay leaked: code=%d", leak.Code)
	}

	rBob := do(westSecret, "/v1/workspaces/team-a/trainjobs", `{"name":"bob-job"}`, "idem-123")
	if rBob.Code != http.StatusCreated || calls != 2 {
		t.Fatalf("different principal call: code=%d calls=%d, want 201/2", rBob.Code, calls)
	}
	if rBob.Header().Get("X-Idempotency-Replayed") != "" {
		t.Fatalf("different principal unexpectedly got replayed response")
	}

	rOtherPath := do(testSecret, "/v1/workspaces/team-b/trainjobs", `{"name":"job-other"}`, "idem-123")
	if rOtherPath.Code != http.StatusCreated || calls != 3 {
		t.Fatalf("different path call: code=%d calls=%d, want 201/3", rOtherPath.Code, calls)
	}

	r3 := do(testSecret, "/v1/workspaces/team-a/trainjobs", `{"name":"job-2"}`, "idem-123")
	if r3.Code != http.StatusConflict || calls != 3 {
		t.Fatalf("conflict call: code=%d calls=%d body=%s", r3.Code, calls, r3.Body.String())
	}

	huge := strings.Repeat("a", maxBody+1)
	rHuge := do(testSecret, "/v1/workspaces/team-a/trainjobs", huge, "idem-huge")
	if rHuge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", rHuge.Code)
	}
}

func TestSTSMultiScope(t *testing.T) {
	multiSecret := "secret-multi"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "multi", KeyID: "m1"}, Hash: identity.HashToken(multiSecret)},
	})
	s := newStandaloneTestServer(t, "http://127.0.0.1:1", func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	st, body := postJSONStatus(t, srv, "/v1/sts/token", multiSecret, map[string]any{
		"workspace": "ws-a",
		"scope":     "ssh:connect infer:read",
	})
	if st != http.StatusOK {
		t.Fatalf("STS mint: status=%d body=%s", st, body)
	}
	var tokResp sts.TokenResponse
	if err := json.Unmarshal(body, &tokResp); err != nil {
		t.Fatalf("decode STS response: %v", err)
	}
	claims, err := s.sts.Verify(tokResp.AccessToken)
	if err != nil {
		t.Fatalf("verify STS token: %v", err)
	}
	if claims.Cluster != "gpu-bj-1" || claims.Workspace != "ws-a" {
		t.Fatalf("claims = (%q,%q), want (gpu-bj-1,ws-a)", claims.Cluster, claims.Workspace)
	}
}

func TestApplyNamespaceIsolationAndBareJSON(t *testing.T) {
	var appliedBody []byte
	var appliedNS string
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveWorkspaceGet(w, r, nil) {
			return
		}
		if r.Method == http.MethodPatch {
			appliedBody, _ = io.ReadAll(r.Body)
			appliedNS = r.URL.Path
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a","generation":1}}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(apiSrv.Close)

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "bob", KeyID: "ws"}, Hash: identity.HashToken(westSecret)},
	})
	s := newStandaloneTestServer(t, apiSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/apply",
		strings.NewReader(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-b"}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+westSecret)
	req.Header.Set("X-Kubeport-Workspace", "team-a")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("cross-workspace apply status = %d, want 400", resp.StatusCode)
	}

	req2, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/apply",
		strings.NewReader(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a"}}`))
	if err != nil {
		t.Fatal(err)
	}
	req2.Header.Set("Authorization", "Bearer "+westSecret)
	req2.Header.Set("Idempotency-Key", "idem-apply-1")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("bare JSON apply status = %d, body = %s", resp2.StatusCode, body2)
	}
	if !strings.Contains(appliedNS, "/namespaces/team-a/") {
		t.Fatalf("applied path = %q, want team-a namespace", appliedNS)
	}
	if !strings.Contains(string(appliedBody), "idem-apply-1") {
		t.Fatalf("expected Idempotency-Key annotation in SSA patch body, got %s", appliedBody)
	}

	req3, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/apply",
		strings.NewReader(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a","uid":"u-1","resourceVersion":"42","generation":3,"creationTimestamp":"2026-01-01T00:00:00Z","selfLink":"/x","managedFields":[{"manager":"kubectl"}]},"status":{"phase":"Running"},"spec":{"image":"pytorch:24.10"}}`))
	if err != nil {
		t.Fatal(err)
	}
	req3.Header.Set("Authorization", "Bearer "+westSecret)
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	body3, _ := io.ReadAll(resp3.Body)
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("apply with server fields status = %d, body = %s", resp3.StatusCode, body3)
	}
	var patched map[string]any
	if err := json.Unmarshal(appliedBody, &patched); err != nil {
		t.Fatalf("decode SSA patch body: %v", err)
	}
	if _, hasStatus := patched["status"]; hasStatus {
		t.Fatalf("expected status stripped from SSA patch body, got %v", patched["status"])
	}
	metaMap, _ := patched["metadata"].(map[string]any)
	for _, k := range []string{"managedFields", "resourceVersion", "uid", "generation", "creationTimestamp", "selfLink"} {
		if _, exists := metaMap[k]; exists {
			t.Fatalf("expected metadata.%s stripped from SSA patch body, got %v", k, metaMap[k])
		}
	}

	// Verify ?dryRun=true bypasses idempotency cache, sends dryRun=All, and ?workspace= resolves namespace.
	var lastDryRun []string
	drySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveWorkspaceGet(w, r, nil) {
			return
		}
		if r.Method == http.MethodPatch {
			lastDryRun = r.URL.Query()["dryRun"]
			appliedNS = r.URL.Path
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-dry","namespace":"team-q"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer drySrv.Close()
	sDry := newStandaloneTestServer(t, drySrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srvDry := newTestHTTPServer(t, sDry)
	for i := range 2 {
		reqDry, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srvDry.URL+"/v1/apply?dryRun=true&workspace=team-q",
			strings.NewReader(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-dry"}}`))
		reqDry.Header.Set("Authorization", "Bearer "+westSecret)
		reqDry.Header.Set("Idempotency-Key", "dry-same-key")
		respDry, err := http.DefaultClient.Do(reqDry)
		if err != nil {
			t.Fatal(err)
		}
		rawDry, _ := io.ReadAll(respDry.Body)
		_ = respDry.Body.Close()
		if respDry.StatusCode != http.StatusOK {
			t.Fatalf("dry-run apply #%d = %d %s", i, respDry.StatusCode, rawDry)
		}
		if respDry.Header.Get("X-Idempotency-Replayed") != "" {
			t.Fatalf("dry-run apply #%d must not replay idempotency cache", i)
		}
		var out applyResult
		if err := json.Unmarshal(rawDry, &out); err != nil || !out.DryRun {
			t.Fatalf("expected dryRun=true in response, got %s", rawDry)
		}
		if len(lastDryRun) != 1 || lastDryRun[0] != "All" || !strings.Contains(appliedNS, "/namespaces/team-q/") {
			t.Fatalf("expected dryRun=All and namespace=team-q, got dryRun=%v path=%s", lastDryRun, appliedNS)
		}
	}
}

func TestValidVolumeNameAndBoundedBuffer(t *testing.T) {
	for _, ok := range []string{"vol-1", "data.01", "a"} {
		if !validVolumeName(ok) {
			t.Fatalf("validVolumeName(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", ".", "..", "../etc", "a/b", "a\\b", "-bad"} {
		if validVolumeName(bad) {
			t.Fatalf("validVolumeName(%q) = true, want false", bad)
		}
	}

	buf := newBoundedBuffer(5)
	if _, err := buf.Write([]byte("abcdef")); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "abcde" || !buf.Truncated() {
		t.Fatalf("bounded buffer = (%q, truncated=%v), want (abcde, true)", got, buf.Truncated())
	}
}

func TestRPCRemovedAndK8sProxyRemoved(t *testing.T) {
	s := newStandaloneTestServer(t, "http://127.0.0.1:1")
	srv := newTestHTTPServer(t, s)

	st, _ := postJSONStatus(t, srv, "/v1/rpc/kubeport.v1.ClusterService/List", testSecret, map[string]any{})
	if st == http.StatusOK {
		t.Fatalf("ConnectRPC endpoint unexpectedly answered 200")
	}

	st, _ = getStatus(t, srv, "/k8s/clusters/gpu-bj-1/api/v1/pods", testSecret)
	if st == http.StatusOK {
		t.Fatalf("/k8s/clusters/* proxy unexpectedly answered 200")
	}
}

func postJSONStatus(t *testing.T, srv *httptest.Server, path, secret string, payload any) (status int, body []byte) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, bytes.NewReader(raw))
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

func TestV1WorkspaceCapacityEndpoint(t *testing.T) {
	s := newStandaloneTestServer(t, "http://127.0.0.1:1")

	odPool := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "ResourcePool",
		"metadata":   map[string]any{"name": "h800-rdma-ondemand"},
		"spec": map[string]any{
			"gpuModel":     "h800",
			"rdmaEnabled":  true,
			"provisioning": "ondemand",
		},
		"status": map[string]any{
			"phase":          "Running",
			"schedulableGPU": int64(32),
			"hotSpareGPU":    int64(8), // usable = 24; 24 - 8 guaranteed = 16 elastic & sellable
		},
	}}
	ws := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "alpha"},
		"spec": map[string]any{
			"displayName":   "Alpha",
			"computeQuotas": []any{map[string]any{"gpuModel": "h800", "rdma": true, "guaranteedGPUs": int64(8)}},
		},
	}}
	capListKinds := map[schema.GroupVersionResource]string{
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes"}: "InstanceTypeList",
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools"}: "ResourcePoolList",
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces"}:    "WorkspaceList",
	}
	srvDyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), capListKinds, odPool, ws)
	s.inv.Subscribe(s.cfg.ClusterName, 99, srvDyn)
	if !s.inv.WaitForSync(t.Context(), s.cfg.ClusterName, 5*time.Second) {
		t.Fatalf("inventory cache did not sync")
	}

	srv := newTestHTTPServer(t, s)

	st404, _ := getStatus(t, srv, "/v1/workspaces/nonexistent/capacity", westSecret)
	if st404 != http.StatusNotFound {
		t.Fatalf("missing workspace capacity status = %d, want 404", st404)
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/workspaces/alpha/capacity", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+westSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/workspaces/alpha/capacity status = %d, want 200", resp.StatusCode)
	}
	var out struct {
		Workspace   string `json:"workspace"`
		Cohort      string `json:"cohort"`
		CohortPhase string `json:"cohortPhase"`
		Flavors     []struct {
			Flavor                string `json:"flavor"`
			GuaranteedGPUs        int32  `json:"guaranteedGPUs"`
			CohortElasticGPUs     int32  `json:"cohortElasticGPUs"`
			SellableGuaranteeGPUs int32  `json:"sellableGuaranteeGPUs"`
		} `json:"flavors"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode capacity: %v", err)
	}
	if out.Workspace != "alpha" || out.Cohort != "root-gpu-pool" || out.CohortPhase != "Ready" ||
		len(out.Flavors) != 1 || out.Flavors[0].Flavor != "h800-rdma" ||
		out.Flavors[0].GuaranteedGPUs != 8 || out.Flavors[0].CohortElasticGPUs != 16 || out.Flavors[0].SellableGuaranteeGPUs != 16 {
		t.Fatalf("unexpected /v1/workspaces/alpha/capacity payload: %+v", out)
	}

	// Verify GET /v1/inventory?workspace=alpha succeeds cleanly too.
	invReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/inventory?workspace=alpha", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	invReq.Header.Set("Authorization", "Bearer "+westSecret)
	invResp, err := http.DefaultClient.Do(invReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = invResp.Body.Close() }()
	if invResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/inventory?workspace=alpha status = %d, want 200", invResp.StatusCode)
	}
}
