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
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
)

func TestIsActionTailAllowsResourcesNamedLogsExecDiagnose(t *testing.T) {
	for _, tail := range []string{"logs", "exec", "diagnose", "logs/", "my-box", "my-box/status"} {
		if isActionTail(tail) {
			t.Errorf("isActionTail(%q) = true, want false (resource CRUD path)", tail)
		}
	}
	for _, tail := range []string{
		"my-box/logs", "my-box/exec", "my-box/diagnose",
		"logs/logs", "exec/diagnose",
		"my-box:logs", "my-box:exec", "my-box:diagnose", "logs:logs",
	} {
		if !isActionTail(tail) {
			t.Errorf("isActionTail(%q) = false, want true (action path)", tail)
		}
	}
}

// TestOpenAPIPathsResolveToRoutes ensures every path and HTTP verb in the
// published OpenAPI 3.1 contract resolves to a mounted route on s.Handler().
func TestOpenAPIPathsResolveToRoutes(t *testing.T) {
	k8sSrv := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	h := s.Handler()

	paths, _ := api.Build()["paths"].(map[string]any)
	if len(paths) == 0 {
		t.Fatal("OpenAPI document has no paths")
	}
	paramRe := regexp.MustCompile(`\{[^}]+\}`)
	for p, item := range paths {
		ops, _ := item.(map[string]any)
		target := paramRe.ReplaceAllString(p, "team-a")
		if p == "/v1/k8s/{path}" {
			target = "/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes"
		}
		if strings.Contains(p, "/image-robots/{robotId}") {
			target = "/v1/namespaces/team-a/image-robots/42"
		}
		if strings.Contains(p, "/image-repositories/{repository}/artifacts/{reference}") {
			target = "/v1/namespaces/team-a/image-repositories/alice%2Fdevbox/artifacts/v1"
		} else if strings.Contains(p, "/image-repositories/{repository}/artifacts") {
			target = "/v1/namespaces/team-a/image-repositories/alice%2Fdevbox/artifacts"
		}
		for method := range ops {
			switch method {
			case "get", "post", "put", "patch", "delete":
			default:
				continue
			}
			req := httptest.NewRequestWithContext(t.Context(), strings.ToUpper(method), target, http.NoBody)
			// Omit Authorization so unauthenticated requests stop at 401 (or 200 on public routes),
			// proving the route & HTTP method are mounted on chi rather than 404/405.
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
				t.Errorf("%s %s (OpenAPI %s) = %d (%s), want a mounted route",
					strings.ToUpper(method), target, p, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestConsoleSPAServingAndStrictCSP(t *testing.T) {
	k8sSrv := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL, func(c *Config) {
		c.OIDCIssuer = "https://idp.example.com/realms/kubeport"
		c.Console = fstest.MapFS{
			"index.html":    {Data: []byte(`<!doctype html><html><body><div id="root"></div></body></html>`)},
			"assets/app.js": {Data: []byte(`console.log("kubeport")`)},
			"favicon.svg":   {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
		}
	})
	h := s.Handler()

	// Every HTML entry point (including /index.html and /docs) must carry strict CSP
	// WITHOUT 'unsafe-inline' in script-src (S-04, S-32) plus COOP: same-origin.
	for _, p := range []string{"/", "/index.html", "/docs", "/docs/", "/auth/callback", "/settings"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, p, http.NoBody)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", p, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `id="root"`) {
			t.Fatalf("GET %s did not serve SPA index: %q", p, rec.Body.String())
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self';") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
			t.Fatalf("GET %s CSP must forbid inline scripts, got %q", p, csp)
		}
		if !strings.Contains(csp, "connect-src 'self' https://idp.example.com;") {
			t.Fatalf("GET %s CSP = %q, want IdP origin in connect-src", p, csp)
		}
		if rec.Header().Get("Cross-Origin-Opener-Policy") != "same-origin" {
			t.Fatalf("GET %s missing COOP: same-origin", p)
		}
		if rec.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("GET %s Cache-Control = %q, want no-cache", p, rec.Header().Get("Cache-Control"))
		}
	}

	// Immutable hashed JS asset & missing asset 404.
	reqAsset := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/assets/app.js", http.NoBody)
	recAsset := httptest.NewRecorder()
	h.ServeHTTP(recAsset, reqAsset)
	if recAsset.Code != http.StatusOK || !strings.Contains(recAsset.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("GET /assets/app.js = %d hdr=%v", recAsset.Code, recAsset.Header())
	}
	reqMissing := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/assets/missing.js", http.NoBody)
	recMissing := httptest.NewRecorder()
	h.ServeHTTP(recMissing, reqMissing)
	if recMissing.Code != http.StatusNotFound {
		t.Fatalf("GET /assets/missing.js = %d, want 404", recMissing.Code)
	}
}

func TestFetchPreviousCrashLogsTargetsRestartingContainers(t *testing.T) {
	cs := k8sfake.NewClientset()
	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-healthy", Namespace: "team-a"},
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", RestartCount: 0}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-crash-1", Namespace: "team-a"},
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:         "worker",
					RestartCount: 2,
					LastTerminationState: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{ExitCode: 137},
					},
				}},
			},
		},
	}
	got := fetchPreviousCrashLogs(t.Context(), cs, "team-a", pods)
	if _, ok := got["pod-healthy/app"]; ok {
		t.Fatalf("healthy container should not be fetched: %+v", got)
	}
	if lines := got["pod-crash-1/worker"]; len(lines) == 0 {
		t.Fatalf("expected crash logs for pod-crash-1/worker, got %+v", got)
	}
}

func TestHarborHandlersAndRobotRBAC(t *testing.T) {
	digest := "sha256:" + strings.Repeat("b", 64)
	harborSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/team-a":
			_ = json.NewEncoder(w).Encode(map[string]any{"project_id": 5, "name": "team-a"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/team-a/repositories":
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "team-a/alice/devbox", "artifact_count": 1, "pull_count": 2},
			})
		case r.Method == http.MethodDelete && r.URL.EscapedPath() == "/api/v2.0/projects/team-a/repositories/alice%252Fdevbox/artifacts/"+digest:
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2.0/robots":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     43,
				"name":   "robot$kp-6-team-a-local",
				"secret": "one-time-secret",
				"level":  "system",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer harborSrv.Close()

	k8sSrv := newFakeLocalAPIServer(t)
	const viewerSecret = "kp_sk_viewer_harbor"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", Role: identity.RoleWorkspaceMember, Namespaces: []string{"team-a"}}, Hash: identity.HashToken(westSecret)},
		{Principal: identity.Principal{User: "viewer", Role: identity.RoleWorkspaceViewer, Namespaces: []string{"team-a"}}, Hash: identity.HashToken(viewerSecret)},
	})

	// Unconfigured Harbor returns 503 CAPABILITY_DISABLED.
	sNoHarbor := newStandaloneTestServer(t, k8sSrv.URL, func(c *Config) { c.KeysFile = keysPath })
	srvNoHarbor := newTestHTTPServer(t, sNoHarbor)
	if st, _ := getStatus(t, srvNoHarbor, "/v1/images/public", westSecret); st != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured Harbor /v1/images/public = %d, want 503", st)
	}

	// Configured Harbor enforces viewer read-only vs member write RBAC.
	s := newStandaloneTestServer(t, k8sSrv.URL, func(c *Config) {
		c.KeysFile = keysPath
		c.HarborURL = harborSrv.URL
		c.HarborUsername = "u"
		c.HarborPassword = "p"
	})
	srv := newTestHTTPServer(t, s)

	if st, _ := getStatus(t, srv, "/v1/namespaces/team-a/image-repositories", viewerSecret); st != http.StatusOK {
		t.Fatalf("viewer GET image-repositories = %d, want 200", st)
	}
	if st, _ := postJSONStatus(t, srv, "/v1/namespaces/team-a/image-robots", viewerSecret, map[string]any{"name": "local"}); st != http.StatusForbidden {
		t.Fatalf("viewer POST image-robots = %d, want 403", st)
	}
	if st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/image-robots", westSecret, map[string]any{"name": "local", "access": "write", "durationDays": 7}); st != http.StatusCreated || !bytes.Contains(body, []byte("one-time-secret")) {
		t.Fatalf("member POST image-robots = %d (%s), want 201", st, body)
	}
}

func TestMetricsAndGracefulReadinessDrain(t *testing.T) {
	k8sSrv := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// /readyz is 200 initially and flips to 503 when draining.
	if st, _ := getStatus(t, srv, "/readyz", ""); st != http.StatusOK {
		t.Fatalf("initial /readyz = %d, want 200", st)
	}
	s.shuttingDown.Store(true)
	if st, _ := getStatus(t, srv, "/readyz", ""); st != http.StatusServiceUnavailable {
		t.Fatalf("draining /readyz = %d, want 503", st)
	}
	s.shuttingDown.Store(false)

	// /metrics on main listener requires cluster-admin; non-admin gets 403.
	if st, _ := getStatus(t, srv, "/metrics", westSecret); st != http.StatusForbidden {
		t.Fatalf("tenant /metrics = %d, want 403", st)
	}
	st, body := getStatus(t, srv, "/metrics", testSecret)
	if st != http.StatusOK || !strings.Contains(string(body), "kubeport_http_requests_total") {
		t.Fatalf("admin /metrics = %d (%s), want 200 Prometheus text", st, body)
	}
}
