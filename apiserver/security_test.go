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
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

	// Must be rejected when targeting a workspace they do not belong to.
	if st, _ := getStatus(t, srv, "/v1/workspaces/team-a/devboxes", lr.Token); st != http.StatusForbidden {
		t.Fatalf("GET /v1/workspaces/team-a/devboxes as unassigned user = %d, want 403", st)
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
