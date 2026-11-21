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

package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/scclabs/kubeport/hub/store"
	"github.com/scclabs/kubeport/hub/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

func TestV1JWKSEndpointIsPublicAndMatchesSTSIssuer(t *testing.T) {
	h := newFleetHub(t,
		[]identity.Key{
			{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
			{Principal: identity.Principal{User: "bob", KeyID: "west", Clusters: []string{"az1"}, Workspaces: []string{"ws-a"}}, Hash: identity.HashToken(westSecret)},
		},
		managedCluster("az1", "North"),
		managedCluster("az2", "East"),
	)
	srv := newTestServer(t, h)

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
	st, _ := postJSONStatus(t, srv, "/v1/sts/token", "", map[string]any{"cluster": "az1", "workspace": "ws-a"})
	if st != http.StatusUnauthorized {
		t.Fatalf("unauthenticated STS status = %d, want 401", st)
	}

	// 3. Out-of-scope cluster or workspace is rejected (403).
	st, _ = postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{"cluster": "az2", "workspace": "ws-a"})
	if st != http.StatusForbidden {
		t.Fatalf("out-of-scope cluster STS status = %d, want 403", st)
	}
	st, _ = postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{"cluster": "az1", "workspace": "ws-b"})
	if st != http.StatusForbidden {
		t.Fatalf("out-of-scope workspace STS status = %d, want 403", st)
	}

	// 4. In-scope request returns a signed Ed25519 JWT verifiable by the issuer.
	st, body := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{
		"cluster":     "az1",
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
	claims, err := h.sts.Verify(tokResp.AccessToken)
	if err != nil {
		t.Fatalf("Verify minted STS token: %v", err)
	}
	if claims.Audience != "ssh-gateway" || claims.Workspace != "ws-a" || claims.Cluster != "az1" || claims.Scope != "ssh:connect" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if tokResp.KeyID != jwks.Keys[0]["kid"] {
		t.Fatalf("kid mismatch: token=%q jwks=%q", tokResp.KeyID, jwks.Keys[0]["kid"])
	}
}

func TestV1RESTRoutesAndWorkloadsStore(t *testing.T) {
	h := newFleetHub(t,
		[]identity.Key{
			{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
			{Principal: identity.Principal{User: "bob", KeyID: "ws", Workspaces: []string{"team-a"}}, Hash: identity.HashToken(westSecret)},
		},
		managedCluster("az1", "North"),
	)
	// Seed workloads in the Hub store (active + archived terminal).
	for _, rec := range []*store.WorkloadRecord{
		{ID: "w-1", Workspace: "team-a", Cluster: "az1", Kind: "TrainJob", Name: "job-1", ObservedPhase: "Running", SyncState: store.SyncSynced},
		{ID: "w-2", Workspace: "team-a", Cluster: "az1", Kind: "TrainJob", Name: "job-2", ObservedPhase: "Succeeded", SyncState: store.SyncArchived},
		{ID: "w-3", Workspace: "team-b", Cluster: "az1", Kind: "TrainJob", Name: "job-3", ObservedPhase: "Running", SyncState: store.SyncSynced},
	} {
		if err := h.store.UpsertWorkload(t.Context(), rec); err != nil {
			t.Fatalf("seed workload: %v", err)
		}
	}
	srv := newTestServer(t, h)

	// /v1/version, /v1/whoami, /v1/clusters work.
	var ver map[string]any
	getJSON(t, srv, "/v1/version", testSecret, &ver)
	if ver["version"] == "" {
		t.Fatalf("expected version in /v1/version, got %+v", ver)
	}

	var me map[string]any
	getJSON(t, srv, "/v1/whoami", testSecret, &me)
	if me["user"] != "alice" {
		t.Fatalf("whoami user = %v, want alice", me["user"])
	}

	// /v1/workspaces/{ws}/workloads supports cursor pagination and enforces workspace scope.
	var page1 store.WorkloadPage
	getJSON(t, srv, "/v1/workspaces/team-a/workloads?page_size=1", westSecret, &page1)
	if len(page1.Items) != 1 || page1.NextPageToken == "" {
		t.Fatalf("page1 = %+v, want 1 item and next_page_token", page1)
	}
	var page2 store.WorkloadPage
	getJSON(t, srv, "/v1/workspaces/team-a/workloads?page_size=1&page_token="+page1.NextPageToken, westSecret, &page2)
	if len(page2.Items) != 1 || page2.NextPageToken != "" {
		t.Fatalf("page2 = %+v, want 1 item and empty next_page_token", page2)
	}

	// Scoped caller cannot read another workspace's workloads.
	if st, _ := getStatus(t, srv, "/v1/workspaces/team-b/workloads", westSecret); st != http.StatusForbidden {
		t.Fatalf("cross-workspace workloads status = %d, want 403", st)
	}
}

func TestV1IdempotencyMiddlewareReplayAndConflict(t *testing.T) {
	h := newFleetHub(t,
		[]identity.Key{
			{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		},
		managedCluster("az1", "North"),
	)
	calls := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.withIdempotency(w, r, func(rw http.ResponseWriter, _ *http.Request) {
			calls++
			writeJSON(rw, http.StatusCreated, map[string]any{"call": calls})
		})
	})

	do := func(body, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/trainjobs", strings.NewReader(body))
		req.Header.Set("Idempotency-Key", key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	r1 := do(`{"name":"job-1"}`, "idem-123")
	if r1.Code != http.StatusCreated || calls != 1 {
		t.Fatalf("first call: code=%d calls=%d", r1.Code, calls)
	}

	// Replay with identical body returns cached response without invoking handler again.
	r2 := do(`{"name":"job-1"}`, "idem-123")
	if r2.Code != http.StatusCreated || calls != 1 {
		t.Fatalf("replay call: code=%d calls=%d", r2.Code, calls)
	}
	if r2.Header().Get("X-Idempotency-Replayed") != "true" {
		t.Fatalf("expected X-Idempotency-Replayed=true header")
	}

	// Same key with different body returns 409 IDEMPOTENCY_CONFLICT.
	r3 := do(`{"name":"job-2"}`, "idem-123")
	if r3.Code != http.StatusConflict || calls != 1 {
		t.Fatalf("conflict call: code=%d calls=%d body=%s", r3.Code, calls, r3.Body.String())
	}
}

func TestRPCRemovedAndK8sProxyRemoved(t *testing.T) {
	h := newFleetHub(t,
		[]identity.Key{
			{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		},
		managedCluster("az1", "North"),
	)
	srv := newTestServer(t, h)

	// ConnectRPC endpoints must NOT be exposed.
	st, _ := postJSONStatus(t, srv, "/api/v1/rpc/kubeport.v1.ClusterService/List", testSecret, map[string]any{})
	if st == http.StatusOK {
		t.Fatalf("ConnectRPC endpoint unexpectedly answered 200")
	}

	// Raw K8s APIServer passthrough (/k8s/clusters/*) must NOT be exposed.
	st, _ = getStatus(t, srv, "/k8s/clusters/az1/api/v1/pods", testSecret)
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
