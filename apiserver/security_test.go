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
	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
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
		resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing expected security headers: %v", resp.Header)
	}
}

func TestAuthVerifyEdgeExtAuthEndpoint(t *testing.T) {
	k8sSrv := newFakeLocalAPIServer(t)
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

	// 5. require_namespace=true rejects missing namespace.
	if st, _ := getStatus(t, srv, "/v1/auth/verify?require_namespace=true", testSecret); st != http.StatusBadRequest {
		t.Fatalf("/v1/auth/verify?require_namespace=true without namespace = %d, want 400", st)
	}

	// 6. STS audience and scope enforcement prevent cross-service token replay.
	st, body = postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{
		"namespace": "team-a",
		"audience":  "grafana",
		"scope":     "metrics:read",
	})
	if st != http.StatusOK {
		t.Fatalf("mint grafana STS token = %d %s", st, body)
	}
	var grafanaTok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &grafanaTok); err != nil || grafanaTok.AccessToken == "" {
		t.Fatalf("decode grafana STS token: %v (%s)", err, body)
	}
	if st, _ := getStatus(t, srv, "/v1/auth/verify?namespace=team-a&audience=grafana&scope=metrics:read", grafanaTok.AccessToken); st != http.StatusOK {
		t.Fatalf("STS matching audience+scope = %d, want 200", st)
	}
	if st, _ := getStatus(t, srv, "/v1/auth/verify?namespace=team-a&audience=fileserver", grafanaTok.AccessToken); st != http.StatusForbidden {
		t.Fatalf("STS mismatched audience = %d, want 403", st)
	}
	if st, _ := getStatus(t, srv, "/v1/auth/verify?namespace=team-a&audience=grafana&scope=files:rw", grafanaTok.AccessToken); st != http.StatusForbidden {
		t.Fatalf("STS mismatched scope = %d, want 403", st)
	}

	// 7. A query value cannot override the gateway-set constraint header.
	reqSwap, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/v1/auth/verify?namespace=team-a&audience=grafana", http.NoBody)
	reqSwap.Header.Set("Authorization", "Bearer "+grafanaTok.AccessToken)
	reqSwap.Header.Set("X-Kubeport-Expected-Audience", "fileserver")
	respSwap, err := http.DefaultClient.Do(reqSwap)
	if err != nil {
		t.Fatal(err)
	}
	_ = respSwap.Body.Close()
	if respSwap.StatusCode != http.StatusBadRequest {
		t.Fatalf("conflicting audience header/query = %d, want 400", respSwap.StatusCode)
	}
	// 8. ?require_namespace=false cannot switch off the gateway header.
	reqNS, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/v1/auth/verify?require_namespace=false", http.NoBody)
	reqNS.Header.Set("Authorization", "Bearer "+testSecret)
	reqNS.Header.Set("X-Kubeport-Require-Namespace", "true")
	respNS, err := http.DefaultClient.Do(reqNS)
	if err != nil {
		t.Fatal(err)
	}
	_ = respNS.Body.Close()
	if respNS.StatusCode != http.StatusBadRequest {
		t.Fatalf("require_namespace override = %d, want 400", respNS.StatusCode)
	}
	// 9. Conflicting X-Kubeport-Namespace header and ?namespace= query must be rejected.
	reqNSConflict, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/v1/auth/verify?namespace=team-a", http.NoBody)
	reqNSConflict.Header.Set("Authorization", "Bearer "+westSecret)
	reqNSConflict.Header.Set("X-Kubeport-Namespace", "team-b")
	respNSConflict, err := http.DefaultClient.Do(reqNSConflict)
	if err != nil {
		t.Fatal(err)
	}
	_ = respNSConflict.Body.Close()
	if respNSConflict.StatusCode != http.StatusBadRequest {
		t.Fatalf("conflicting namespace header/query = %d, want 400", respNSConflict.StatusCode)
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

	// /v1/auth/verify without ?scope= must fail closed for scope-restricted keys.
	if st, body := getStatus(t, srv, "/v1/auth/verify?namespace=team-a", metricsKey); st != http.StatusForbidden {
		t.Fatalf("/v1/auth/verify without scope = %d (%s), want 403", st, body)
	}
	// /v1/auth/verify with mismatched scope must return 403.
	if st, body := getStatus(t, srv, "/v1/auth/verify?namespace=team-a&scope=files:rw&require_namespace=true", metricsKey); st != http.StatusForbidden {
		t.Fatalf("/v1/auth/verify mismatched scope = %d (%s), want 403", st, body)
	}
	// /v1/auth/verify with wrong namespace must return 403.
	if st, body := getStatus(t, srv, "/v1/auth/verify?namespace=team-b&scope=metrics:read&require_namespace=true", metricsKey); st != http.StatusForbidden {
		t.Fatalf("/v1/auth/verify wrong namespace = %d (%s), want 403", st, body)
	}
	// /v1/auth/verify with matching scope and namespace succeeds.
	if st, body := getStatus(t, srv, "/v1/auth/verify?namespace=team-a&scope=metrics:read&require_namespace=true", metricsKey); st != http.StatusOK {
		t.Fatalf("/v1/auth/verify matching scope+namespace = %d (%s), want 200", st, body)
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

func TestVolumeFileSessionScopeAllowlistAndAuthVerifyCRLF(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveNamespaceGet(w, r, nil) {
			return
		}
		if r.URL.Path == "/apis/fileserver.scclabs.dev/v1alpha1/namespaces/team-a/fileservers/default" {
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
		{Principal: identity.Principal{User: "evil\r\nX-Injected: 1", Namespaces: []string{"team-a"}}, Hash: identity.HashToken("kp_sk_evil_user")},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	s.RegisterKind(kinds.Kind{Name: "fileserver", Kind: "FileServer", Group: "fileserver.scclabs.dev", Version: "v1alpha1", Plural: "fileservers", Namespaced: true})
	srv := newTestHTTPServer(t, s)

	// 1. Arbitrary scopes on volumes:file-session must be rejected with 400.
	for _, badScope := range []string{"*", "admin:all", "metrics:read", "files:admin"} {
		st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/volumes:file-session", westSecret, map[string]any{"scope": badScope})
		if st != http.StatusBadRequest {
			t.Fatalf("file-session scope %q = %d (%s), want 400", badScope, st, body)
		}
	}
	// Viewer cannot mint files:rw (403) but can mint files:ro (200).
	if st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/volumes:file-session", viewerSecret, map[string]any{"scope": "files:rw"}); st != http.StatusForbidden {
		t.Fatalf("viewer files:rw = %d (%s), want 403", st, body)
	}
	if st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/volumes:file-session", viewerSecret, map[string]any{"scope": "files:ro"}); st != http.StatusOK {
		t.Fatalf("viewer files:ro = %d (%s), want 200", st, body)
	}

	// 2. /v1/auth/verify rejects CRLF in namespace query and sanitizes CRLF in echoed headers.
	if st, _ := getStatus(t, srv, "/v1/auth/verify?namespace=team-a%0d%0aX-Evil:1", westSecret); st != http.StatusBadRequest {
		t.Fatalf("CRLF in ?namespace= = %d, want 400", st)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/auth/verify?namespace=team-a", http.NoBody)
	req.Header.Set("Authorization", "Bearer kp_sk_evil_user")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("X-Kubeport-User"); strings.ContainsAny(got, "\r\n") {
		t.Fatalf("X-Kubeport-User leaked CRLF: %q", got)
	}
	if resp.Header.Get("X-Injected") != "" {
		t.Fatalf("header injection succeeded: %v", resp.Header)
	}
}
