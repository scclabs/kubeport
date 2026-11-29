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
)

func TestIdempotencyCacheEnforcesBounds(t *testing.T) {
	c := newIdempotencyCache()
	now := time.Now()

	c.save("scope", "huge", idempotencyRecord{
		requestHash:  "h",
		statusCode:   http.StatusOK,
		responseBody: make([]byte, maxIdempotencyBodyBytes+1),
		expiresAt:    now.Add(time.Hour),
	}, now)
	if _, ok := c.get("scope", "huge", now); ok {
		t.Fatal("oversized response body should not be cached")
	}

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
			"spec":   map[string]any{"image": "ubuntu:24.04"},
			"status": map[string]any{"phase": "Running"},
		},
	}
	obj.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "Node", Name: "n1", UID: "u1"}})

	if err := sanitizeAndBindManifest(obj, true); err != nil {
		t.Fatalf("sanitizeAndBindManifest: %v", err)
	}
	if _, hasStatus := obj.Object["status"]; hasStatus {
		t.Fatalf("expected status stripped: %+v", obj.Object["status"])
	}
	if len(obj.GetFinalizers()) != 0 || len(obj.GetOwnerReferences()) != 0 || obj.GetUID() != "" {
		t.Fatalf("expected owner/server metadata stripped: %+v", obj.Object["metadata"])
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

	if resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		resp.Header.Get("X-Frame-Options") != "DENY" ||
		resp.Header.Get("Referrer-Policy") != "no-referrer" ||
		resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing expected security headers: %v", resp.Header)
	}
}

func TestAuthVerifyEdgeExtAuthEndpoint(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// 1. Unauthenticated returns 401.
	if st, _ := getStatus(t, srv, "/v1/auth/verify?namespace=team-a", ""); st != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /v1/auth/verify = %d, want 401", st)
	}

	// 2. Authorized API key via X-Api-Key succeeds and echoes namespace headers.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/auth/verify?namespace=team-a", http.NoBody)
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
	if resp.Header.Get("X-Kubeport-Namespace") != "team-a" ||
		resp.Header.Get("X-Auth-Request-Namespace") != "team-a" ||
		resp.Header.Get("X-Kubeport-Workspace") != "team-a" ||
		resp.Header.Get("X-Kubeport-User") == "" {
		t.Fatalf("missing identity headers: %v", resp.Header)
	}

	// 3. Scoped Ed25519 STS JWT succeeds for its namespace and is rejected for another.
	st, body := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{
		"namespace": "team-a",
		"scope":     "files:rw",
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
	if st, _ := getStatus(t, srv, "/v1/auth/verify?namespace=team-a", tokResp.AccessToken); st != http.StatusOK {
		t.Fatalf("STS JWT /v1/auth/verify team-a = %d, want 200", st)
	}
	if st, _ := getStatus(t, srv, "/v1/auth/verify?namespace=team-b", tokResp.AccessToken); st != http.StatusForbidden {
		t.Fatalf("STS JWT /v1/auth/verify team-b = %d, want 403", st)
	}

	// 4. Missing namespace clears forwarding headers cleanly.
	reqSpoof, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/auth/verify", http.NoBody)
	reqSpoof.Header.Set("Authorization", "Bearer "+testSecret)
	respSpoof, err := http.DefaultClient.Do(reqSpoof)
	if err != nil {
		t.Fatal(err)
	}
	_ = respSpoof.Body.Close()
	if got := respSpoof.Header.Values("X-Kubeport-Namespace"); len(got) == 0 || got[0] != "" {
		t.Fatalf("/v1/auth/verify without namespace must clear header, got %v", got)
	}
}

func TestStreamLogsGenericPodResolution(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveNamespaceGet(w, r, nil) {
			return
		}
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"34","gitVersion":"v1.34.1"}`))
		case "/api/v1/namespaces/team-a/pods":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[
				{"metadata":{"name":"box-1-0","namespace":"team-a","ownerReferences":[{"apiVersion":"apps/v1","kind":"StatefulSet","name":"box-1-sts"}]},"spec":{"containers":[{"name":"main"}]},"status":{"phase":"Running"}},
				{"metadata":{"name":"kp-apiserver","namespace":"team-a"},"spec":{"containers":[{"name":"agent"}]}}
			]}`))
		case "/apis/apps/v1/namespaces/team-a/replicasets", "/apis/batch/v1/namespaces/team-a/jobs":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
		case "/apis/apps/v1/namespaces/team-a/statefulsets":
			_, _ = w.Write([]byte(`{"apiVersion":"apps/v1","kind":"StatefulSetList","items":[{"metadata":{"name":"box-1-sts","ownerReferences":[{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","name":"box-1"}]}}]}`))
		case "/api/v1/namespaces/team-a/pods/box-1-0/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("ready on devbox box-1\n"))
		case "/api/v1/namespaces/team-a/pods/direct-pod":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":"direct-pod","namespace":"team-a"},"spec":{"containers":[{"name":"app"}]},"status":{"phase":"Running"}}`))
		case "/api/v1/namespaces/team-a/pods/direct-pod/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello direct pod\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	handler := server.New(s.Routes(), s.log).Handler()

	// 2-hop OwnerReference (DevBox -> StatefulSet -> Pod) works without hardcoded labels.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/namespaces/team-a/devboxes/box-1:logs", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+westSecret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ready on devbox box-1") {
		t.Fatalf("devbox :logs = %d %s", rec.Code, rec.Body.String())
	}

	// Direct Pod :logs works cleanly too.
	reqPod := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/namespaces/team-a/pods/direct-pod:logs", http.NoBody)
	reqPod.Header.Set("Authorization", "Bearer "+westSecret)
	recPod := httptest.NewRecorder()
	handler.ServeHTTP(recPod, reqPod)
	if recPod.Code != http.StatusOK || !strings.Contains(recPod.Body.String(), "hello direct pod") {
		t.Fatalf("pod :logs = %d %s", recPod.Code, recPod.Body.String())
	}

	// Non-owned pod kp-apiserver cannot be read via devboxes/:logs.
	reqSys := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/namespaces/team-a/devboxes/kp-apiserver:logs", http.NoBody)
	reqSys.Header.Set("Authorization", "Bearer "+westSecret)
	recSys := httptest.NewRecorder()
	handler.ServeHTTP(recSys, reqSys)
	if recSys.Code != http.StatusNotFound {
		t.Fatalf("unowned pod via devbox :logs = %d, want 404", recSys.Code)
	}
}
