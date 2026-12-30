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
	"strings"
	"testing"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/domain"
	"github.com/scclabs/kubeport/pkg/identity"
)

func TestPrimitiveSurfacesAreAbsent(t *testing.T) {
	k8sSrv := newFakeLocalAPIServer(t)
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "admin", Namespaces: []string{"*"}}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "bob", KeyID: "tenant", Namespaces: []string{"team-a"}}, Hash: identity.HashToken(westSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	// Raw passthrough, dynamic kind catalogs, multi-document apply, and core
	// sensitive primitives (secrets, pods) are absent for every principal,
	// including cluster admins.
	for _, p := range []string{
		"/v1/raw/namespaces/team-a/devboxes",
		"/v1/raw/workspaces",
		"/v1/raw/namespaces/team-a/apply",
		"/v1/kinds",
		"/v1/schema",
		"/v1/namespaces/team-a/secrets",
		"/v1/namespaces/team-a/pods",
	} {
		for _, secret := range []string{testSecret, westSecret} {
			st, body := getStatus(t, srv, p, secret)
			if st != http.StatusNotFound {
				t.Fatalf("GET %s = %d (%s), want 404", p, st, body)
			}
			var errDoc api.Error
			if json.Unmarshal(body, &errDoc) != nil || errDoc.Code != api.CodeNotFound {
				t.Fatalf("GET %s code = %q, want %s (%s)", p, errDoc.Code, api.CodeNotFound, body)
			}
		}
	}

	for _, p := range []string{"/v1/apply", "/v1/namespaces/team-a/apply", "/v1/raw/namespaces/team-a/apply"} {
		st, body := postJSONStatus(t, srv, p, testSecret, map[string]any{
			"manifest": "apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: box-1\n",
		})
		if st != http.StatusNotFound {
			t.Fatalf("POST %s = %d (%s), want 404", p, st, body)
		}
	}
}

func TestSecurityHeadersMiddleware(t *testing.T) {
	k8sSrv := newFakeLocalAPIServer(t)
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
		resp.Header.Get("Permissions-Policy") == "" ||
		resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing expected security headers: %v", resp.Header)
	}
}

func TestScopedMetricsKeyCannotAccessControlPlane(t *testing.T) {
	const metricsKey = "kp_sk_metrics_readonly_test_key"
	k8sSrv := newFakeLocalAPIServer(t)
	keysPath := writeTestKeysFile(t, []identity.Key{
		{
			Principal: identity.Principal{
				User:       "acme-metrics",
				KeyID:      "team-a",
				Namespaces: []string{"team-a"},
				Scopes:     []string{"metrics:read"},
			},
			Hash: identity.HashToken(metricsKey),
		},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	// Control-plane endpoints must reject scope-restricted keys with 403.
	for _, p := range []string{
		"/v1/namespaces/team-a/overview",
		"/v1/namespaces/team-a/devboxes",
		"/v1/capabilities",
	} {
		if st, body := getStatus(t, srv, p, metricsKey); st != http.StatusForbidden {
			t.Fatalf("GET %s with metrics:read key = %d (%s), want 403", p, st, body)
		}
	}
	if st, body := postJSONStatus(t, srv, "/v1/sts/token", metricsKey, map[string]any{"namespace": "team-a"}); st != http.StatusForbidden {
		t.Fatalf("POST /v1/sts/token with metrics:read key = %d (%s), want 403", st, body)
	}

	// /v1/whoami remains readable and reports scopes.
	st, body := getStatus(t, srv, "/v1/whoami", metricsKey)
	if st != http.StatusOK || !strings.Contains(string(body), `"metrics:read"`) {
		t.Fatalf("GET /v1/whoami with metrics:read key = %d %s", st, body)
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
	handler := s.Handler()

	// 2-hop OwnerReference (DevBox -> StatefulSet -> Pod) works without hardcoded labels.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/namespaces/team-a/devboxes/box-1:logs", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+westSecret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ready on devbox box-1") {
		t.Fatalf("devbox :logs = %d %s", rec.Code, rec.Body.String())
	}

	// Bare Pods have no route: troubleshooting goes through domain workloads.
	reqPod := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/namespaces/team-a/pods/direct-pod:logs", http.NoBody)
	reqPod.Header.Set("Authorization", "Bearer "+westSecret)
	recPod := httptest.NewRecorder()
	handler.ServeHTTP(recPod, reqPod)
	if recPod.Code != http.StatusNotFound {
		t.Fatalf("bare pod :logs = %d, want 404", recPod.Code)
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

func TestVolumeFileSessionScopeAllowlist(t *testing.T) {
	patchCalled := false
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveNamespaceGet(w, r, nil) {
			return
		}
		if r.URL.Path == "/apis/fileserver.scclabs.dev/v1alpha1/namespaces/team-a/fileservers/default" {
			if r.Method == http.MethodPatch {
				patchCalled = true
			}
			_, _ = w.Write([]byte(`{"apiVersion":"fileserver.scclabs.dev/v1alpha1","kind":"FileServer","metadata":{"name":"default","namespace":"team-a"},"spec":{"authMode":"External"},"status":{"url":"https://files.example","phase":"Ready"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
	}))
	defer k8sSrv.Close()

	const viewerSecret = "kp_sk_viewer_test_key"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "runner", Namespaces: []string{"team-a"}}, Hash: identity.HashToken(westSecret)},
		{Principal: identity.Principal{User: "viewer", Role: identity.RoleWorkspaceViewer, Namespaces: []string{"team-a"}}, Hash: identity.HashToken(viewerSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	s.RegisterKind(domain.Kind{Name: "fileserver", Kind: "FileServer", Group: "fileserver.scclabs.dev", Version: "v1alpha1", Plural: "fileservers", Namespaced: true})
	srv := newTestHTTPServer(t, s)

	// Arbitrary scopes on volumes:file-session must be rejected with 400.
	for _, badScope := range []string{"*", "admin:all", "metrics:read", "files:admin"} {
		st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/volumes:file-session", westSecret, map[string]any{"scope": badScope})
		if st != http.StatusBadRequest {
			t.Fatalf("file-session scope %q = %d (%s), want 400", badScope, st, body)
		}
	}
	// Viewer cannot mint files:rw (403) and files:ro must NOT issue a mutating PATCH (S-08).
	if st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/volumes:file-session", viewerSecret, map[string]any{"scope": "files:rw"}); st != http.StatusForbidden {
		t.Fatalf("viewer files:rw = %d (%s), want 403", st, body)
	}
	if st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/volumes:file-session", viewerSecret, map[string]any{"scope": "files:ro"}); st != http.StatusOK {
		t.Fatalf("viewer files:ro = %d (%s), want 200", st, body)
	}
	if patchCalled {
		t.Fatal("read-only viewer files:ro session must not send mutating PATCH to FileServer/default")
	}
}

func TestVolumeFileSessionMountsV08AndAutoDiscover(t *testing.T) {
	var fsDoc string
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveNamespaceGet(w, r, nil) {
			return
		}
		if r.URL.Path == "/apis/fileserver.scclabs.dev/v1alpha1/namespaces/team-a/fileservers/default" {
			_, _ = w.Write([]byte(fsDoc))
			return
		}
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
	}))
	defer k8sSrv.Close()

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "runner", Namespaces: []string{"team-a"}}, Hash: identity.HashToken(westSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	s.RegisterKind(domain.Kind{Name: "fileserver", Kind: "FileServer", Group: "fileserver.scclabs.dev", Version: "v1alpha1", Plural: "fileservers", Namespaced: true})
	srv := newTestHTTPServer(t, s)

	// fileserver 0.8.0 explicit spec.mounts[] (name omitted -> defaults to claimName).
	fsDoc = `{"apiVersion":"fileserver.scclabs.dev/v1alpha1","kind":"FileServer","metadata":{"name":"default","namespace":"team-a"},"spec":{"authMode":"External","mounts":[{"claimName":"shared"},{"name":"inputs","claimName":"datasets","readOnly":true}]},"status":{"url":"https://files.example/","phase":"Ready"}}`
	st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/volumes:file-session", westSecret, map[string]any{"scope": "files:ro"})
	if st != http.StatusOK {
		t.Fatalf("v0.8 mounts = %d (%s), want 200", st, body)
	}
	var resp domain.FileSessionResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Mounts) != 2 || resp.Mounts[0].Name != "shared" || resp.Mounts[0].Path != "/shared" || resp.Mounts[1].Name != "inputs" || !resp.Mounts[1].ReadOnly {
		t.Fatalf("unexpected v0.8 mounts: %+v", resp.Mounts)
	}

	// fileserver 0.8.0 auto-discovery (empty spec.mounts -> falls back to status.volumes).
	fsDoc = `{"apiVersion":"fileserver.scclabs.dev/v1alpha1","kind":"FileServer","metadata":{"name":"default","namespace":"team-a"},"spec":{"authMode":"External"},"status":{"url":"https://files.example/","phase":"Ready","volumes":["workspace-data"]}}`
	st, body = postJSONStatus(t, srv, "/v1/namespaces/team-a/volumes:file-session", westSecret, map[string]any{"scope": "files:ro"})
	if st != http.StatusOK {
		t.Fatalf("auto-discover = %d (%s), want 200", st, body)
	}
	resp = domain.FileSessionResponse{}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode auto-discover response: %v", err)
	}
	if len(resp.Mounts) != 1 || resp.Mounts[0].Name != "workspace-data" || resp.Mounts[0].Path != "/workspace-data" {
		t.Fatalf("unexpected auto-discover mounts: %+v", resp.Mounts)
	}
}

func TestVolumeFileSessionFallsBackToGetOnPatchForbidden(t *testing.T) {
	patchAttempted := false
	getCalled := false
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveNamespaceGet(w, r, nil) {
			return
		}
		if r.URL.Path == "/apis/fileserver.scclabs.dev/v1alpha1/namespaces/team-a/fileservers/default" {
			if r.Method == http.MethodPatch {
				patchAttempted = true
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"fileservers.fileserver.scclabs.dev \"default\" is forbidden"}`))
				return
			}
			getCalled = true
			_, _ = w.Write([]byte(`{"apiVersion":"fileserver.scclabs.dev/v1alpha1","kind":"FileServer","metadata":{"name":"default","namespace":"team-a"},"spec":{"authMode":"Kubernetes"},"status":{"url":"https://files.example/","phase":"Idle","volumes":["shared"]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
	}))
	defer k8sSrv.Close()

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "runner", Namespaces: []string{"team-a"}}, Hash: identity.HashToken(westSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	s.RegisterKind(domain.Kind{Name: "fileserver", Kind: "FileServer", Group: "fileserver.scclabs.dev", Version: "v1alpha1", Plural: "fileservers", Namespaced: true})
	srv := newTestHTTPServer(t, s)

	st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/volumes:file-session", westSecret, map[string]any{"scope": "files:rw"})
	if st != http.StatusOK {
		t.Fatalf("workspace-member files:rw with patch 403 = %d (%s), want 200", st, body)
	}
	if !patchAttempted || !getCalled {
		t.Fatalf("expected PATCH attempt then GET fallback, got patchAttempted=%v getCalled=%v", patchAttempted, getCalled)
	}
	var resp domain.FileSessionResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.AuthMode != "Kubernetes" || len(resp.Mounts) != 1 || resp.Mounts[0].Name != "shared" {
		t.Fatalf("unexpected fallback response: %+v", resp)
	}
}
