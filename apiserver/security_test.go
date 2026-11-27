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
	"github.com/scclabs/kubeport/pkg/kinds"
)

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

	for _, tc := range []struct {
		url       string
		workspace string
	}{
		{srv.URL + "/v1/volumes/data/fs/ls?path=/", "../../secrets"},
		{srv.URL + "/v1/workspaces/bad..ws/volumes/data/fs/ls?path=/", ""},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+testSecret)
		if tc.workspace != "" {
			req.Header.Set("X-Kubeport-Workspace", tc.workspace)
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s path traversal workspace status = %d, want 400", tc.url, resp.StatusCode)
		}
	}
}

func TestSanitizeAndBindManifestStripsServerFields(t *testing.T) {
	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "devbox.scclabs.dev/v1alpha1",
			"kind":       "DevBox",
			"metadata": map[string]any{
				"name":              "box-1",
				"namespace":         "team-a",
				"uid":               "u-1",
				"generation":        int64(3),
				"resourceVersion":   "42",
				"creationTimestamp": "2026-01-01T00:00:00Z",
				"finalizers":        []any{"devbox.scclabs.dev/finalizer"},
			},
			"spec": map[string]any{
				"image": "ubuntu:24.04",
			},
			"status": map[string]any{"phase": "Running"},
		},
	}
	obj.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "Node", Name: "n1", UID: "u1"}})

	k, err := kinds.LookupKind("DevBox")
	if err != nil {
		t.Fatalf("DevBox kind lookup: %v", err)
	}
	if err := sanitizeAndBindManifest(obj, &k, "team-a", true); err != nil {
		t.Fatalf("sanitizeAndBindManifest: %v", err)
	}
	if _, hasStatus := obj.Object["status"]; hasStatus {
		t.Fatalf("expected status stripped: %+v", obj.Object["status"])
	}
	if len(obj.GetFinalizers()) != 0 || len(obj.GetOwnerReferences()) != 0 || obj.GetUID() != "" {
		t.Fatalf("expected owner/server metadata stripped: %+v", obj.Object["metadata"])
	}

	mismatch := obj.DeepCopy()
	mismatch.Object["spec"] = map[string]any{"workspace": "team-b", "image": "ubuntu:24.04"}
	if err := sanitizeAndBindManifest(mismatch, &k, "team-a", true); err == nil {
		t.Fatal("expected spec.workspace mismatch error")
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

	// 3. Scoped Ed25519 STS JWT succeeds for its workspace and is rejected for another.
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

	// 4. Missing workspace clears X-Kubeport-Workspace header for API keys.
	if st, _ := getStatus(t, srv, "/v1/auth/verify", testSecret); st != http.StatusOK {
		t.Fatalf("/v1/auth/verify without workspace = %d, want 200", st)
	}
	reqSpoof, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/auth/verify", http.NoBody)
	reqSpoof.Header.Set("Authorization", "Bearer "+testSecret)
	respSpoof, err := http.DefaultClient.Do(reqSpoof)
	if err != nil {
		t.Fatal(err)
	}
	_ = respSpoof.Body.Close()
	if got := respSpoof.Header.Values("X-Kubeport-Workspace"); len(got) == 0 || got[0] != "" {
		t.Fatalf("/v1/auth/verify without workspace must overwrite X-Kubeport-Workspace header, got %v", got)
	}
}

func TestPhysicalSharedVolumeAndSpecWorkspaceIsolation(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	svRestricted := &unstructured.Unstructured{
		Object: map[string]any{
			"spec": map[string]any{
				"allowedWorkspaces": []any{"team-a"},
			},
		},
	}
	if !workspaceAllowedForSharedVolume(svRestricted, "team-a") {
		t.Fatal("expected team-a allowed for SharedVolume")
	}
	if workspaceAllowedForSharedVolume(svRestricted, "team-b") {
		t.Fatal("expected team-b blocked for SharedVolume restricted to team-a")
	}
	svOpen := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{}}}
	if !workspaceAllowedForSharedVolume(svOpen, "team-b") {
		t.Fatal("expected unrestricted SharedVolume to allow any workspace")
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
}

func TestStreamLogsAndSandboxPodResolution(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveWorkspaceGet(w, r, nil) {
			return
		}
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
	sc, err := s.scope(t.Context(), "gpu-bj-1")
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

func TestIdempotencyCacheEnforcesByteBudget(t *testing.T) {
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
}
