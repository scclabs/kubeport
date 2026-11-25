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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

func TestRegularUserWithZeroWorkspacesIsNotPlatformAdmin(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// Create a regular user with NO workspaces assigned.
	st, body := postJSONStatus(t, srv, "/v1/users", testSecret, map[string]any{
		"username":   "unassigned",
		"role":       "user",
		"workspaces": []string{},
		"password":   "SecurePass123!",
	})
	if st != http.StatusCreated {
		t.Fatalf("create user status = %d, body = %s", st, body)
	}

	// Log in as that user.
	st, body = postJSONStatus(t, srv, "/v1/auth/login", "", map[string]any{
		"user":     "unassigned",
		"password": "SecurePass123!",
	})
	if st != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", st, body)
	}
	var lr struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &lr); err != nil || lr.Token == "" {
		t.Fatalf("decode login response: %v (%s)", err, body)
	}

	// Must NOT be classified as platformAdmin.
	var who struct {
		PlatformAdmin bool `json:"platformAdmin"`
	}
	getJSON(t, srv, "/v1/whoami", lr.Token, &who)
	if who.PlatformAdmin {
		t.Fatal("regular user with zero workspaces must NEVER be classified as platformAdmin")
	}

	// Must be rejected on admin endpoints.
	if st, _ := getStatus(t, srv, "/v1/users", lr.Token); st != http.StatusForbidden {
		t.Fatalf("GET /v1/users as unassigned user = %d, want 403", st)
	}
	if st, _ := postJSONStatus(t, srv, "/v1/pricing", lr.Token, map[string]any{
		"instanceType": "gpu-h100",
		"metric":       "gpu_hours",
		"unitPrice":    "10.00",
	}); st != http.StatusForbidden {
		t.Fatalf("POST /v1/pricing as unassigned user = %d, want 403", st)
	}

	// Must be rejected when targeting a workspace they do not belong to, and must require workspace for namespaced/metering queries.
	if st, _ := getStatus(t, srv, "/v1/workspaces/team-a/devboxes", lr.Token); st != http.StatusForbidden {
		t.Fatalf("GET /v1/workspaces/team-a/devboxes as unassigned user = %d, want 403", st)
	}
	if st, body := getStatus(t, srv, "/api/v1/devboxes", lr.Token); st != http.StatusBadRequest {
		t.Fatalf("GET /api/v1/devboxes without workspace as unassigned user = %d %s, want 400", st, body)
	}
	if st, body := getStatus(t, srv, "/api/v1/metering", lr.Token); st != http.StatusBadRequest {
		t.Fatalf("GET /api/v1/metering without workspace as unassigned user = %d %s, want 400", st, body)
	}
}

func TestDisablingAndDemotingManagedUserTakesEffectImmediatelyOnActiveSession(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// Create a platform_admin user and log them in.
	st, body := postJSONStatus(t, srv, "/v1/users", testSecret, map[string]any{
		"username": "ops-admin",
		"role":     "platform_admin",
		"password": "AdminPass123!",
	})
	if st != http.StatusCreated {
		t.Fatalf("create ops-admin: %d %s", st, body)
	}
	st, body = postJSONStatus(t, srv, "/v1/auth/login", "", map[string]any{
		"user":     "ops-admin",
		"password": "AdminPass123!",
	})
	if st != http.StatusOK {
		t.Fatalf("login ops-admin: %d %s", st, body)
	}
	var lr struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &lr); err != nil {
		t.Fatal(err)
	}

	// Initially allowed on /v1/users.
	if st, _ := getStatus(t, srv, "/v1/users", lr.Token); st != http.StatusOK {
		t.Fatalf("admin GET /v1/users = %d, want 200", st)
	}

	// Demote ops-admin -> user while their session is still active.
	st, body = postJSONStatus(t, srv, "/v1/users", testSecret, map[string]any{
		"username":   "ops-admin",
		"role":       "user",
		"workspaces": []string{"team-a"},
	})
	if st != http.StatusOK {
		t.Fatalf("demote ops-admin: %d %s", st, body)
	}
	if st, _ := getStatus(t, srv, "/v1/users", lr.Token); st != http.StatusForbidden {
		t.Fatalf("demoted user active session GET /v1/users = %d, want 403", st)
	}

	// Disable ops-admin while their session is still active.
	st, body = postJSONStatus(t, srv, "/v1/users/ops-admin:disable", testSecret, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("disable ops-admin: %d %s", st, body)
	}
	if st, _ := getStatus(t, srv, "/v1/whoami", lr.Token); st != http.StatusUnauthorized {
		t.Fatalf("disabled user active session GET /v1/whoami = %d, want 401", st)
	}
}

func TestLoginRateLimiterEnforcesLimit(t *testing.T) {
	lim := newLoginRateLimiter(3, time.Minute)
	now := time.Now()
	for i := range 3 {
		if !lim.allow("10.0.0.1", now) {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
	}
	if lim.allow("10.0.0.1", now) {
		t.Fatal("4th attempt within window must be rate limited")
	}
	// Different IP is unaffected.
	if !lim.allow("10.0.0.2", now) {
		t.Fatal("different IP should be allowed")
	}
	// After window elapses, IP is allowed again.
	if !lim.allow("10.0.0.1", now.Add(time.Minute+time.Second)) {
		t.Fatal("IP should be allowed after window expires")
	}
}

func TestIdempotencyCacheEnforcesBounds(t *testing.T) {
	c := newIdempotencyCache()
	now := time.Now()

	// Oversized body must not be cached.
	c.save("scope", "huge", idempotencyRecord{
		requestHash:  "h",
		statusCode:   http.StatusOK,
		responseBody: make([]byte, maxIdempotencyBodyBytes+1),
		expiresAt:    now.Add(time.Hour),
	}, now)
	if _, ok := c.get("scope", "huge", now); ok {
		t.Fatal("oversized response body should not be cached")
	}

	// Hard cap on entries prevents unbounded memory growth.
	for i := range maxIdempotencyEntries + 25 {
		c.save("scope", "k-"+strconv.Itoa(i), idempotencyRecord{
			requestHash:  "h",
			statusCode:   http.StatusOK,
			responseBody: []byte(`{"ok":true}`),
			expiresAt:    now.Add(time.Duration(i+1) * time.Second),
		}, now)
	}
	if len(c.entries) > maxIdempotencyEntries {
		t.Fatalf("cache size = %d, exceeds hard cap %d", len(c.entries), maxIdempotencyEntries)
	}
}

func TestProxyVolumeFileRejectsWorkspacePathTraversal(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/v1/volumes/data/fs/ls?path=/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testSecret)
	req.Header.Set("X-Kubeport-Workspace", "../../secrets")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("path traversal workspace status = %d, want 400", resp.StatusCode)
	}
}

func TestSanitizeWorkspaceUpdatePreservesProtectedMetadata(t *testing.T) {
	existing := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "Workspace",
			"metadata": map[string]any{
				"name":       "team-a",
				"labels":     map[string]any{"kubeport.scclabs.dev/managed": "true"},
				"finalizers": []any{"workspace.scclabs.dev/finalizer"},
			},
			"spec": map[string]any{
				"displayName": "Team A",
				"members":     []any{map[string]any{"name": "owner-user", "role": "owner"}},
			},
		},
	}
	existing.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "Node", Name: "n1", UID: "u1"}})

	incoming := existing.DeepCopy()
	incoming.SetLabels(map[string]string{"forged": "yes"})
	incoming.SetFinalizers(nil)
	incoming.SetOwnerReferences(nil)

	if err := sanitizeWorkspaceUpdateForAdmin(existing, incoming, "owner"); err != nil {
		t.Fatalf("sanitizeWorkspaceUpdateForAdmin: %v", err)
	}
	if incoming.GetLabels()["kubeport.scclabs.dev/managed"] != "true" || incoming.GetLabels()["forged"] != "" {
		t.Fatalf("labels not preserved: %+v", incoming.GetLabels())
	}
	if len(incoming.GetFinalizers()) != 1 || incoming.GetFinalizers()[0] != "workspace.scclabs.dev/finalizer" {
		t.Fatalf("finalizers not preserved: %+v", incoming.GetFinalizers())
	}
	if len(incoming.GetOwnerReferences()) != 1 {
		t.Fatalf("ownerReferences not preserved: %+v", incoming.GetOwnerReferences())
	}
}

func TestSecurityHeadersMiddleware(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := httptest.NewServer(newTestHTTPServer(t, s).Config.Handler)
	defer srv.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/version", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := resp.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", got)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func TestResourcePoolAdminMutationAndTenantViewIsolation(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/workspaces":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"WorkspaceList","items":[]}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/resourcepools":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"ResourcePoolList","items":[` +
				`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"ResourcePool","metadata":{"name":"elastic-h800"},"spec":{"displayName":"Elastic H800","billingMode":"elastic"}},` +
				`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"ResourcePool","metadata":{"name":"vip-team-a"},"spec":{"displayName":"Team A Dedicated","billingMode":"subscription","reservedForWorkspaces":["team-a"]}},` +
				`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"ResourcePool","metadata":{"name":"vip-team-b"},"spec":{"displayName":"Team B Dedicated","billingMode":"subscription","reservedForWorkspaces":["team-b"]}}` +
				`]}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/resourcepools/elastic-h800":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"ResourcePool","metadata":{"name":"elastic-h800"},"spec":{"displayName":"Elastic H800","billingMode":"elastic"}}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/resourcepools/vip-team-a":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"ResourcePool","metadata":{"name":"vip-team-a"},"spec":{"displayName":"Team A Dedicated","reservedForWorkspaces":["team-a"]}}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/resourcepools/vip-team-b":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"ResourcePool","metadata":{"name":"vip-team-b"},"spec":{"displayName":"Team B Dedicated","reservedForWorkspaces":["team-b"]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL) // testSecret = alice (platform admin), westSecret = bob (team-a)
	srv := newTestHTTPServer(t, s)

	// 1. Non-admin cannot create, delete, or apply ResourcePools.
	if st, _ := postJSONStatus(t, srv, "/v1/resourcepools", westSecret, map[string]any{
		"name":        "rogue-pool",
		"displayName": "Rogue",
	}); st != http.StatusForbidden {
		t.Fatalf("non-admin POST /v1/resourcepools = %d, want 403", st)
	}
	delReq, _ := http.NewRequestWithContext(t.Context(), http.MethodDelete, srv.URL+"/v1/resourcepools/vip-team-a", http.NoBody)
	delReq.Header.Set("Authorization", "Bearer "+westSecret)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin DELETE /v1/resourcepools = %d, want 403", delResp.StatusCode)
	}
	if st, _ := postJSONStatus(t, srv, "/api/v1/apply", westSecret, map[string]any{
		"manifest": "apiVersion: workspace.scclabs.dev/v1alpha1\nkind: ResourcePool\nmetadata:\n  name: rogue-apply\nspec:\n  displayName: Rogue\n",
	}); st != http.StatusForbidden {
		t.Fatalf("non-admin POST /api/v1/apply ResourcePool = %d, want 403", st)
	}

	// 2. Non-admin list sees shared elastic-h800 and own vip-team-a, never vip-team-b.
	var bobList struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
		Total int `json:"total"`
	}
	getJSON(t, srv, "/v1/resourcepools", westSecret, &bobList)
	if bobList.Total != 2 {
		t.Fatalf("bob resourcepools total = %d (%+v), want 2", bobList.Total, bobList.Items)
	}
	for _, it := range bobList.Items {
		if it.Name == "vip-team-b" {
			t.Fatalf("bob should not see team-b dedicated pool: %+v", bobList.Items)
		}
	}

	// 3. Single GET returns 200 for shared/own pool and 403 for other workspace's dedicated pool.
	if st, _ := getStatus(t, srv, "/v1/resourcepools/elastic-h800", westSecret); st != http.StatusOK {
		t.Fatalf("bob GET shared pool = %d, want 200", st)
	}
	if st, _ := getStatus(t, srv, "/v1/resourcepools/vip-team-a", westSecret); st != http.StatusOK {
		t.Fatalf("bob GET own dedicated pool = %d, want 200", st)
	}
	if st, _ := getStatus(t, srv, "/v1/resourcepools/vip-team-b", westSecret); st != http.StatusForbidden {
		t.Fatalf("bob GET other dedicated pool = %d, want 403", st)
	}

	// 4. Platform admin still sees all 3 pools.
	var adminList struct {
		Total int `json:"total"`
	}
	getJSON(t, srv, "/v1/resourcepools", testSecret, &adminList)
	if adminList.Total != 3 {
		t.Fatalf("admin resourcepools total = %d, want 3", adminList.Total)
	}
}

func TestAuthVerifyEdgeExtAuthEndpoint(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL) // testSecret = alice (admin), westSecret = bob (team-a)
	srv := newTestHTTPServer(t, s)

	// 1. Unauthenticated returns 401.
	if st, _ := getStatus(t, srv, "/v1/auth/verify?workspace=team-a", ""); st != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /v1/auth/verify = %d, want 401", st)
	}

	// 2. Authorized API key via X-Api-Key succeeds and echoes identity headers.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/auth/verify?workspace=team-a", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", westSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("X-Api-Key /v1/auth/verify = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("X-Kubeport-Workspace") != "team-a" || resp.Header.Get("X-Kubeport-User") == "" {
		t.Fatalf("missing identity headers: user=%q ws=%q", resp.Header.Get("X-Kubeport-User"), resp.Header.Get("X-Kubeport-Workspace"))
	}

	// 3. Wrong workspace returns 403.
	if st, _ := getStatus(t, srv, "/v1/auth/verify?workspace=team-b", westSecret); st != http.StatusForbidden {
		t.Fatalf("wrong workspace /v1/auth/verify = %d, want 403", st)
	}

	// 4. Scoped Ed25519 STS JWT succeeds for its workspace and is rejected for another.
	st, body := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{
		"workspace": "team-a",
		"scope":     "infer:read",
	})
	if st != http.StatusOK {
		t.Fatalf("mint STS token = %d %s", st, body)
	}
	var tokResp struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &tokResp); err != nil || tokResp.AccessToken == "" {
		t.Fatalf("decode STS token: %v (%s)", err, body)
	}
	if st, _ := getStatus(t, srv, "/v1/auth/verify?workspace=team-a", tokResp.AccessToken); st != http.StatusOK {
		t.Fatalf("STS JWT /v1/auth/verify team-a = %d, want 200", st)
	}
	if st, _ := getStatus(t, srv, "/v1/auth/verify?workspace=team-b", tokResp.AccessToken); st != http.StatusForbidden {
		t.Fatalf("STS JWT /v1/auth/verify team-b = %d, want 403", st)
	}

	// 5. Missing workspace fails closed for multi-workspace/empty STS or clears X-Kubeport-Workspace.
	if st, _ := getStatus(t, srv, "/v1/auth/verify", testSecret); st != http.StatusOK {
		t.Fatalf("admin /v1/auth/verify without workspace = %d, want 200", st)
	}
	reqSpoof, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/auth/verify", http.NoBody)
	reqSpoof.Header.Set("Authorization", "Bearer "+testSecret)
	respSpoof, err := http.DefaultClient.Do(reqSpoof)
	if err != nil {
		t.Fatal(err)
	}
	_ = respSpoof.Body.Close()
	if got := respSpoof.Header.Values("X-Kubeport-Workspace"); len(got) == 0 || got[0] != "" {
		t.Fatalf("admin /v1/auth/verify without workspace must overwrite X-Kubeport-Workspace header, got %v", got)
	}
}

func TestUsernameCollisionGuardWithTenantKeyID(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	partnerSecret := "kp_sk_partner_alice_secret"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "alice", KeyID: "partner", Workspaces: []string{"team-b"}}, Hash: identity.HashToken(partnerSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	// Create local managed platform_admin named bare "alice".
	st, body := postJSONStatus(t, srv, "/v1/users", testSecret, map[string]any{
		"username": "alice",
		"role":     "platform_admin",
		"password": "AdminPassword123!",
	})
	if st != http.StatusCreated {
		t.Fatalf("create alice = %d %s", st, body)
	}

	// alice@partner must NOT inherit bare "alice"'s platform_admin role.
	var who struct {
		Principal     string `json:"principal"`
		PlatformAdmin bool   `json:"platformAdmin"`
	}
	getJSON(t, srv, "/v1/whoami", partnerSecret, &who)
	if who.Principal != "alice@partner" || who.PlatformAdmin {
		t.Fatalf("alice@partner escalated via bare username lookup: %+v", who)
	}
}

func TestGatewaySharedVolumeInventoryAndSpecWorkspaceIsolation(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/apis/gateway.scclabs.dev/v1alpha1/httpgateways":
			_, _ = w.Write([]byte(`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"HTTPGatewayList","items":[` +
				`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"HTTPGateway","metadata":{"name":"shared-all"},"spec":{"tenancyMode":"Shared"}},` +
				`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"HTTPGateway","metadata":{"name":"ded-a"},"spec":{"tenancyMode":"Dedicated","workspace":"team-a"}},` +
				`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"HTTPGateway","metadata":{"name":"ded-b"},"spec":{"tenancyMode":"Dedicated","workspace":"team-b"}}` +
				`]}`))
		case "/apis/gateway.scclabs.dev/v1alpha1/httpgateways/ded-b":
			_, _ = w.Write([]byte(`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"HTTPGateway","metadata":{"name":"ded-b"},"spec":{"tenancyMode":"Dedicated","workspace":"team-b"}}`))
		case "/apis/gateway.scclabs.dev/v1alpha1/sshgateways":
			_, _ = w.Write([]byte(`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"SSHGatewayList","items":[` +
				`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"SSHGateway","metadata":{"name":"ssh-ded-a"},"spec":{"tenancyMode":"Dedicated","workspace":"team-a","hostKeySecretRef":"secret-hk"}},` +
				`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"SSHGateway","metadata":{"name":"ssh-ded-b"},"spec":{"tenancyMode":"Dedicated","workspace":"team-b"}}` +
				`]}`))
		case "/apis/storage.scclabs.dev/v1alpha1/sharedvolumes":
			_, _ = w.Write([]byte(`{"apiVersion":"storage.scclabs.dev/v1alpha1","kind":"SharedVolumeList","items":[` +
				`{"apiVersion":"storage.scclabs.dev/v1alpha1","kind":"SharedVolume","metadata":{"name":"sv-a"},"spec":{"allowedWorkspaces":["team-a"]}},` +
				`{"apiVersion":"storage.scclabs.dev/v1alpha1","kind":"SharedVolume","metadata":{"name":"sv-b"},"spec":{"allowedWorkspaces":["team-b"]}}` +
				`]}`))
		case "/apis/storage.scclabs.dev/v1alpha1/sharedvolumes/sv-b":
			_, _ = w.Write([]byte(`{"apiVersion":"storage.scclabs.dev/v1alpha1","kind":"SharedVolume","metadata":{"name":"sv-b"},"spec":{"allowedWorkspaces":["team-b"]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	// westSecret authenticates as a member of team-a.
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// 1. HTTPGateway list & get filter out team-b dedicated gateway.
	var gwList struct {
		Items []struct{ Name string } `json:"items"`
	}
	getJSON(t, srv, "/v1/httpgateways", westSecret, &gwList)
	if len(gwList.Items) != 2 {
		t.Fatalf("bob httpgateways = %+v, want 2 (shared-all + ded-a)", gwList.Items)
	}
	if st, _ := getStatus(t, srv, "/v1/httpgateways/ded-b", westSecret); st != http.StatusForbidden {
		t.Fatalf("bob GET team-b dedicated httpgateway = %d, want 403", st)
	}

	// 2. SSHGateway list redacts secret refs and excludes team-b.
	var sshList struct {
		Items []map[string]any `json:"items"`
	}
	getJSON(t, srv, "/v1/sshgateways?view=full", westSecret, &sshList)
	if len(sshList.Items) != 1 {
		t.Fatalf("bob sshgateways = %d, want 1", len(sshList.Items))
	}
	if spec, _ := sshList.Items[0]["spec"].(map[string]any); spec["hostKeySecretRef"] != nil {
		t.Fatalf("sshgateway secret ref leaked to tenant: %+v", spec)
	}

	// 3. SharedVolume list & get filter out team-b restricted volumes.
	var svList struct {
		Items []struct{ Name string } `json:"items"`
	}
	getJSON(t, srv, "/v1/sharedvolumes", westSecret, &svList)
	if len(svList.Items) != 1 || svList.Items[0].Name != "sv-a" {
		t.Fatalf("bob sharedvolumes = %+v, want [sv-a]", svList.Items)
	}
	if st, _ := getStatus(t, srv, "/v1/sharedvolumes/sv-b", westSecret); st != http.StatusForbidden {
		t.Fatalf("bob GET sv-b = %d, want 403", st)
	}

	// 4. Non-admin cannot mutate ClusterScoped kinds or Queues or spoof spec.workspace.
	if st, _ := postJSONStatus(t, srv, "/v1/httpgateways", westSecret, map[string]any{
		"name": "rogue-gw", "gatewayClassName": "envoy",
	}); st != http.StatusForbidden {
		t.Fatalf("non-admin POST /v1/httpgateways = %d, want 403", st)
	}
	if st, _ := postJSONStatus(t, srv, "/v1/workspaces/team-a/queues", westSecret, map[string]any{
		"name": "rogue-q", "nominalQuota": 1000,
	}); st != http.StatusForbidden {
		t.Fatalf("non-admin POST /v1/workspaces/team-a/queues = %d, want 403", st)
	}
	if st, _ := postJSONStatus(t, srv, "/v1/workspaces/team-a/devboxes", westSecret, map[string]any{
		"name": "spoof-box", "workspace": "team-b", "image": "ubuntu",
	}); st != http.StatusBadRequest {
		t.Fatalf("cross-workspace spec.workspace on create = %d, want 400", st)
	}
	if st, _ := postJSONStatus(t, srv, "/v1/apply", westSecret, map[string]any{
		"manifest": "apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: spoof-box\n  namespace: team-a\nspec:\n  workspace: team-b\n",
	}); st != http.StatusBadRequest {
		t.Fatalf("cross-workspace spec.workspace on apply = %d, want 400", st)
	}

	// 5. Non-admin member cannot forge SSHKey spec.owner.
	if st, _ := postJSONStatus(t, srv, "/v1/workspaces/team-a/sshkeys", westSecret, map[string]any{
		"name":      "backdoor",
		"owner":     "owner@acme",
		"publicKey": "ssh-ed25519 AAAA... bob",
	}); st != http.StatusForbidden {
		t.Fatalf("spoofed SSHKey spec.owner = %d, want 403", st)
	}
}

func TestDedicatedGatewayAccessModeBlocksSharedGateways(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/workspaces/team-ded":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Workspace","metadata":{"name":"team-ded"},"spec":{"network":{"gatewayAccessMode":"Dedicated"}}}`))
		case "/apis/gateway.scclabs.dev/v1alpha1/httpgateways":
			_, _ = w.Write([]byte(`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"HTTPGatewayList","items":[` +
				`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"HTTPGateway","metadata":{"name":"shared-all"},"spec":{"tenancyMode":"Shared"}},` +
				`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"HTTPGateway","metadata":{"name":"ded-gw"},"spec":{"tenancyMode":"Dedicated","workspace":"team-ded"}}` +
				`]}`))
		case "/apis/gateway.scclabs.dev/v1alpha1/httpgateways/shared-all":
			_, _ = w.Write([]byte(`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"HTTPGateway","metadata":{"name":"shared-all"},"spec":{"tenancyMode":"Shared"}}`))
		case "/apis/gateway.scclabs.dev/v1alpha1/sshgateways":
			_, _ = w.Write([]byte(`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"SSHGatewayList","items":[` +
				`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"SSHGateway","metadata":{"name":"ssh-shared"},"spec":{"tenancyMode":"Shared","allowedWorkspaces":["team-ded"]}},` +
				`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"SSHGateway","metadata":{"name":"ssh-ded"},"spec":{"tenancyMode":"Dedicated","workspace":"team-ded"}}` +
				`]}`))
		case "/apis/gateway.scclabs.dev/v1alpha1/sshgateways/ssh-shared":
			_, _ = w.Write([]byte(`{"apiVersion":"gateway.scclabs.dev/v1alpha1","kind":"SSHGateway","metadata":{"name":"ssh-shared"},"spec":{"tenancyMode":"Shared","allowedWorkspaces":["team-ded"]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	memberSecret := "member-dedicated-secret-0123456789"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "bob", KeyID: "ded", Workspaces: []string{"team-ded"}}, Hash: identity.HashToken(memberSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	var gwList struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	getJSON(t, srv, "/v1/httpgateways", memberSecret, &gwList)
	if len(gwList.Items) != 1 || gwList.Items[0].Name != "ded-gw" {
		t.Fatalf("httpgateways = %+v, want only [ded-gw]", gwList.Items)
	}
	if st, _ := getStatus(t, srv, "/v1/httpgateways/shared-all", memberSecret); st != http.StatusForbidden {
		t.Fatalf("GET shared-all in Dedicated mode = %d, want 403", st)
	}

	var sshList struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	getJSON(t, srv, "/v1/sshgateways", memberSecret, &sshList)
	if len(sshList.Items) != 1 || sshList.Items[0].Name != "ssh-ded" {
		t.Fatalf("sshgateways = %+v, want only [ssh-ded]", sshList.Items)
	}
	if st, _ := getStatus(t, srv, "/v1/sshgateways/ssh-shared", memberSecret); st != http.StatusForbidden {
		t.Fatalf("GET ssh-shared in Dedicated mode = %d, want 403", st)
	}
}

func TestStreamLogsAndSandboxPodResolution(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/api/v1/namespaces/team-a/pods":
			sel := r.URL.Query().Get("labelSelector")
			if strings.Contains(sel, "kubeport.scclabs.dev/job=train-1") {
				_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"train-1-0","namespace":"team-a","labels":{"kubeport.scclabs.dev/workload-kind":"train"}},"spec":{"containers":[{"name":"trainer"}]},"status":{"phase":"Running"}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[]}`))
		case "/api/v1/namespaces/team-a/pods/train-1-0/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("epoch 1 loss 0.42\n"))
		case "/api/v1/namespaces/team-a/pods/kp-fileagent":
			// System pod without kubeport.scclabs.dev/workload-kind label must not be readable as a workload!
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":"kp-fileagent","namespace":"team-a"},"spec":{"containers":[{"name":"agent"}]}}`))
		case "/apis/sandbox.scclabs.dev/v1alpha1/namespaces/team-a/sandboxclaims/claim-1":
			_, _ = w.Write([]byte(`{"apiVersion":"sandbox.scclabs.dev/v1alpha1","kind":"SandboxClaim","metadata":{"name":"claim-1","namespace":"team-a"},"status":{"sandboxName":"pool-0001"}}`))
		case "/api/v1/namespaces/team-a/pods/pool-0001-sbx":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":"pool-0001-sbx","namespace":"team-a","labels":{"sandbox.scclabs.dev/sandbox":"pool-0001"}},"spec":{"containers":[{"name":"sandbox"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	handler := server.New(s.Routes(), s.log).Handler()

	// TrainJob logs resolve via kubeport.scclabs.dev/job label.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/workspaces/team-a/trainjobs/train-1/logs", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+westSecret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "epoch 1 loss 0.42") {
		t.Fatalf("trainjob logs = %d %s", rec.Code, rec.Body.String())
	}

	// Non-workload pod kp-fileagent cannot be read via devboxes/:logs.
	reqSys := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/workspaces/team-a/devboxes/kp-fileagent/logs", http.NoBody)
	reqSys.Header.Set("Authorization", "Bearer "+westSecret)
	recSys := httptest.NewRecorder()
	handler.ServeHTTP(recSys, reqSys)
	if recSys.Code != http.StatusNotFound {
		t.Fatalf("system pod logs via devbox = %d, want 404", recSys.Code)
	}

	// sandboxPod resolves <sandboxName>-sbx.
	sc, err := s.scope(t.Context(), &identity.Principal{User: "bob", KeyID: "other", Workspaces: []string{"team-a"}}, "gpu-bj-1", "team-a")
	if err != nil {
		t.Fatal(err)
	}
	claimKind := metav1.GroupVersionKind{Group: "sandbox.scclabs.dev", Version: "v1alpha1", Kind: "SandboxClaim"}
	_ = claimKind
	podReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/sandboxclaims/claim-1:exec", http.NoBody)
	k, _ := kinds.LookupKind("SandboxClaim")
	pod, err := s.sandboxPod(podReq, sc, &k, "claim-1", "team-a")
	if err != nil || pod.Name != "pool-0001-sbx" {
		t.Fatalf("sandboxPod = (%v, %v), want pool-0001-sbx", pod, err)
	}
}

func TestIdempotencyCacheEnforcesByteBudgetAndLoginIgnoresXFF(t *testing.T) {
	c := newIdempotencyCache()
	now := time.Now()
	chunk := make([]byte, maxIdempotencyBodyBytes)
	for i := range 40 {
		c.save("scope", "big-"+strconv.Itoa(i), idempotencyRecord{
			requestHash:  "h",
			statusCode:   http.StatusOK,
			responseBody: chunk,
			expiresAt:    now.Add(time.Duration(i+1) * time.Second),
		}, now)
	}
	if c.totalBytes > maxIdempotencyTotalBytes {
		t.Fatalf("idempotency totalBytes = %d, exceeds budget %d", c.totalBytes, maxIdempotencyTotalBytes)
	}

	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	s.loginLim = newLoginRateLimiter(2, time.Minute)
	handler := server.New(s.Routes(), s.log).Handler()

	// Rotating X-Forwarded-For from the same RemoteAddr must NOT bypass login rate limit.
	for i := range 3 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/auth/login", strings.NewReader(`{"user":"nobody","password":"x"}`))
		req.RemoteAddr = "198.51.100.9:12345"
		req.Header.Set("X-Forwarded-For", "10.0.0."+strconv.Itoa(i+1))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if i < 2 && rec.Code == http.StatusTooManyRequests {
			t.Fatalf("attempt %d rate-limited early", i+1)
		}
		if i == 2 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("3rd attempt with spoofed X-Forwarded-For = %d, want 429", rec.Code)
		}
	}
}

func TestInstanceTypeAndBillingRuleAdminOnlyMutation(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/workspaces":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"WorkspaceList","items":[]}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/instancetypes":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"InstanceTypeList","items":[{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"InstanceType","metadata":{"name":"gpu-1x"},"spec":{"cpu":8,"memory":"32Gi"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// Non-admin can read InstanceTypes, but cannot create/delete/apply InstanceType or BillingRule.
	if st, _ := getStatus(t, srv, "/api/v1/instancetypes", westSecret); st != http.StatusOK {
		t.Fatalf("non-admin GET /api/v1/instancetypes = %d, want 200", st)
	}
	if st, _ := postJSONStatus(t, srv, "/api/v1/instancetypes", westSecret, map[string]any{
		"name": "rogue-it",
		"spec": map[string]any{"cpu": 4, "memory": "16Gi"},
	}); st != http.StatusForbidden {
		t.Fatalf("non-admin POST /api/v1/instancetypes = %d, want 403", st)
	}
	delReq, _ := http.NewRequestWithContext(t.Context(), http.MethodDelete, srv.URL+"/api/v1/instancetypes/gpu-1x", http.NoBody)
	delReq.Header.Set("Authorization", "Bearer "+westSecret)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin DELETE /api/v1/instancetypes/gpu-1x = %d, want 403", delResp.StatusCode)
	}
	if st, _ := postJSONStatus(t, srv, "/api/v1/apply", westSecret, map[string]any{
		"manifest": "apiVersion: workspace.scclabs.dev/v1alpha1\nkind: InstanceType\nmetadata:\n  name: rogue-it\nspec:\n  cpu: 4\n  memory: 16Gi\n",
	}); st != http.StatusForbidden {
		t.Fatalf("non-admin POST /api/v1/apply InstanceType = %d, want 403", st)
	}
	if st, _ := postJSONStatus(t, srv, "/api/v1/apply", westSecret, map[string]any{
		"manifest": "apiVersion: metering.scclabs.dev/v1alpha1\nkind: BillingRule\nmetadata:\n  name: rogue-rule\nspec:\n  metric: gpu-hour\n  unitPrice: \"0\"\n",
	}); st != http.StatusForbidden {
		t.Fatalf("non-admin POST /api/v1/apply BillingRule = %d, want 403", st)
	}
}

func TestManagedUserWorkspaceAccessRevokedWhenRemovedFromWorkspace(t *testing.T) {
	inWorkspace := true
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/workspaces":
			members := []map[string]any{}
			if inWorkspace {
				members = append(members, map[string]any{"name": "carol", "role": "member"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "workspace.scclabs.dev/v1alpha1",
				"kind":       "WorkspaceList",
				"items": []map[string]any{
					{
						"apiVersion": "workspace.scclabs.dev/v1alpha1",
						"kind":       "Workspace",
						"metadata":   map[string]any{"name": "team-a"},
						"spec":       map[string]any{"displayName": "Team A", "members": members},
					},
				},
			})
		case "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes":
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBoxList","items":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// Even if a client sends workspaces in POST /v1/users, it is ignored; Workspace.spec.members governs access.
	st, body := postJSONStatus(t, srv, "/v1/users", testSecret, map[string]any{
		"username":   "carol",
		"role":       "user",
		"workspaces": []string{"team-a"},
		"password":   "CarolPass123!",
	})
	if st != http.StatusCreated {
		t.Fatalf("create carol = %d %s", st, body)
	}
	st, body = postJSONStatus(t, srv, "/v1/auth/login", "", map[string]any{
		"user":     "carol",
		"password": "CarolPass123!",
	})
	if st != http.StatusOK {
		t.Fatalf("login carol = %d %s", st, body)
	}
	var lr struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &lr); err != nil {
		t.Fatal(err)
	}

	var whoBefore struct {
		Workspaces []string `json:"workspaces"`
	}
	getJSON(t, srv, "/v1/whoami", lr.Token, &whoBefore)
	if len(whoBefore.Workspaces) != 1 || whoBefore.Workspaces[0] != "team-a" {
		t.Fatalf("carol workspaces while in member list = %v, want [team-a]", whoBefore.Workspaces)
	}
	if st, _ := getStatus(t, srv, "/v1/workspaces/team-a/devboxes", lr.Token); st != http.StatusOK {
		t.Fatalf("carol GET team-a devboxes while member = %d, want 200", st)
	}

	// Remove carol from Workspace.spec.members -> immediate revocation.
	inWorkspace = false
	var whoAfter struct {
		Workspaces []string `json:"workspaces"`
	}
	getJSON(t, srv, "/v1/whoami", lr.Token, &whoAfter)
	if len(whoAfter.Workspaces) != 0 {
		t.Fatalf("carol workspaces after removal = %v, want []", whoAfter.Workspaces)
	}
	if st, _ := getStatus(t, srv, "/v1/workspaces/team-a/devboxes", lr.Token); st != http.StatusForbidden {
		t.Fatalf("carol GET team-a devboxes after removal = %d, want 403", st)
	}
}
