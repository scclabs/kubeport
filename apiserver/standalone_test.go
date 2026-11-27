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
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

const (
	testSecret = "kp_sk_test_admin_secret"
	westSecret = "kp_sk_test_scoped_secret"
)

func newTestHTTPServer(t *testing.T, s *Server) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(server.New(s.Routes(), s.log).Handler())
	t.Cleanup(srv.Close)
	return srv
}

func getStatus(t *testing.T, srv *httptest.Server, path, secret string) (status int, body []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s read: %v", path, err)
	}
	return resp.StatusCode, body
}

func getJSON(t *testing.T, srv *httptest.Server, path, secret string, out any) {
	t.Helper()
	status, body := getStatus(t, srv, path, secret)
	if status != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200 (body=%s)", path, status, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		t.Fatalf("GET %s decode: %v (body=%s)", path, err, body)
	}
}

func subscribeCluster(t *testing.T, s *Server, cluster, flavor string) {
	t.Helper()
	sch := runtime.NewScheme()
	listKinds := map[schema.GroupVersionResource]string{
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools"}:  "ResourcePoolList",
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes"}:  "InstanceTypeList",
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces"}:     "WorkspaceList",
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "computecohorts"}: "ComputeCohortList",
	}
	pool := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "ResourcePool",
			"metadata":   map[string]any{"name": "h100"},
			"spec":       map[string]any{"displayName": "H100", "instanceTypes": []any{flavor}},
			"status":     map[string]any{"totalGPU": int64(8), "allocatedGPU": int64(0), "freeGPU": int64(8), "healthyNodes": int64(1), "totalNodes": int64(1)},
		},
	}
	it := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": flavor},
			"spec":       map[string]any{"cpu": int64(64), "memory": "512Gi", "gpu": int64(8), "gpuType": "H100"},
			"status":     map[string]any{"phase": "Ready"},
		},
	}
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(sch, listKinds, pool, it)
	s.inv.Subscribe(cluster, 1, dyn)
	if !s.inv.WaitForSync(t.Context(), cluster, 5*time.Second) {
		t.Fatalf("inventory cache did not sync for %s", cluster)
	}
}

func onlyFlavor(t *testing.T, view *inventoryView) string {
	t.Helper()
	if len(view.Availability) != 1 {
		t.Fatalf("availability = %+v, want 1 flavor", view.Availability)
	}
	return view.Availability[0].Flavor
}

func writeTestKeysFile(t *testing.T, keys []identity.Key) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.yaml")
	doc := "keys:\n"
	for i := range keys {
		k := &keys[i]
		doc += "  - user: " + k.User + "\n    keyID: " + k.KeyID + "\n    hash: " + k.Hash + "\n"
	}
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAPIServerConfigValidation(t *testing.T) {
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
	})
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))

	if _, err := New(Config{KeysFile: keysPath}, discard); err == nil {
		t.Fatal("expected error when LocalConfig is nil")
	}

	s, err := New(Config{
		LocalConfig: &rest.Config{Host: "http://127.0.0.1:1"},
		KeysFile:    keysPath,
	}, discard)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Close() }()

	if s.cfg.ClusterName != defaultClusterName {
		t.Fatalf("ClusterName = %q, want %q", s.cfg.ClusterName, defaultClusterName)
	}
}

// workspaceAPIPath is the collection path the fake Kubernetes API servers below
// serve Workspace objects from.
const workspaceAPIPath = "/apis/workspace.scclabs.dev/v1alpha1/workspaces"

// fakeWorkspaces is the workspace inventory newFakeLocalAPIServer answers for,
// matching the single Workspace its WorkspaceList returns.
var fakeWorkspaces = map[string]bool{"team-a": true}

// serveWorkspaceGet answers a per-name Workspace GET on a fake Kubernetes API
// server, and reports whether it handled the request.
//
// kp-apiserver reads the cluster-scoped Workspace to tell a real workspace from a
// typo, so any fake that serves a workspace-scoped request has to answer for one.
// A nil inventory means the test has no opinion about workspaces and every name
// the request mentions is taken to exist. A test that does care passes the names
// that exist; every other name answers 404 with a Kubernetes Status, which is what
// the workspace guard reads as "no such workspace".
func serveWorkspaceGet(w http.ResponseWriter, r *http.Request, existing map[string]bool) bool {
	if r.Method != http.MethodGet {
		return false
	}
	name, ok := strings.CutPrefix(r.URL.Path, workspaceAPIPath+"/")
	if !ok || name == "" || strings.Contains(name, "/") {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	if existing != nil && !existing[name] {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Failure",`+
			`"message":"workspaces.workspace.scclabs.dev %q not found","reason":"NotFound",`+
			`"details":{"name":%q,"group":"workspace.scclabs.dev","kind":"workspaces"},"code":404}`,
			name, name)
		return true
	}
	_, _ = fmt.Fprintf(w, `{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Workspace","metadata":{"name":%q}}`, name)
	return true
}

func newFakeLocalAPIServer(t *testing.T) (*httptest.Server, *impersonationSpy) {
	t.Helper()
	spy := &impersonationSpy{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		spy.record(r)
		w.Header().Set("Content-Type", "application/json")
		if serveWorkspaceGet(w, r, fakeWorkspaces) {
			return
		}
		// Kubernetes answers a LIST against a namespace that does not exist with
		// 200 and no items, and only a GET or CREATE against one with 404. The
		// asymmetry is worth reproducing here: it is why naming a workspace the
		// cluster does not have used to read as an empty workspace.
		if ns, ok := namespacedCollectionNamespace(r.URL.Path, r.Method); ok && ns != "team-a" {
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
			return
		}
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/api/v1/pods":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"p1"},"status":{"phase":"Running"}},{"metadata":{"name":"p2"},"status":{"phase":"Pending"}}]}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/workspaces":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"WorkspaceList","items":[{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Workspace","metadata":{"name":"team-a"}}]}`))
		case "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes":
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBoxList","items":[{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a"},"status":{"phase":"Running"}}]}`))
		case "/apis/metering.scclabs.dev/v1alpha1/usagerecords", "/apis/metering.scclabs.dev/v1alpha1/namespaces/team-a/usagerecords":
			_, _ = w.Write([]byte(`{"apiVersion":"metering.scclabs.dev/v1alpha1","kind":"UsageRecordList","items":[{"apiVersion":"metering.scclabs.dev/v1alpha1","kind":"UsageRecord","metadata":{"name":"u1","namespace":"team-a","creationTimestamp":"2026-11-01T01:00:00Z"},"spec":{"workspace":"team-a","metric":"gpu_hours","quantity":"2.5","windowStart":"2026-11-01T00:00:00Z","windowEnd":"2026-11-01T01:00:00Z"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, spy
}

// namespacedCollectionNamespace reports the namespace of a listable collection
// path, such as /apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes.
// Paths that name a single object, or that are not namespaced, do not qualify.
func namespacedCollectionNamespace(path, method string) (string, bool) {
	if method != http.MethodGet && method != http.MethodDelete {
		return "", false
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		if part != "namespaces" || i+2 != len(parts)-1 {
			continue
		}
		return parts[i+1], true
	}
	return "", false
}

type impersonationSpy struct {
	mu      sync.Mutex
	user    string
	groups  []string
	lastURL string
}

func (s *impersonationSpy) record(r *http.Request) {
	if r.URL.Path == "/version" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastURL = r.URL.Path
	s.user = r.Header.Get("Impersonate-User")
	s.groups = append([]string(nil), r.Header.Values("Impersonate-Group")...)
}

func (s *impersonationSpy) snapshot() (user string, groups []string, lastURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.user, append([]string(nil), s.groups...), s.lastURL
}

func newStandaloneTestServer(t *testing.T, localURL string, opts ...func(*Config)) *Server {
	t.Helper()
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "bob", KeyID: "other"}, Hash: identity.HashToken(westSecret)},
	})
	cfg := Config{
		ClusterName:        "gpu-bj-1",
		ClusterDisplayName: "Beijing GPU",
		ClusterRegion:      "cn-north",
		LocalConfig:        &rest.Config{Host: localURL},
		KeysFile:           keysPath,
		DefaultTimeout:     5 * time.Second,
	}
	for _, fn := range opts {
		fn(&cfg)
	}
	s, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSingleClusterEndpoints(t *testing.T) {
	k8sSrv, spy := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	subscribeCluster(t, s, "gpu-bj-1", "h100-8")
	srv := newTestHTTPServer(t, s)

	// Anonymous access when AllowAnonymous is enabled exposes cluster resources.
	sAnon := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) {
		cfg.KeysFile = ""
		cfg.AllowAnonymous = true
	})
	srvAnon := newTestHTTPServer(t, sAnon)
	var anonWS struct {
		Total int `json:"total"`
	}
	getJSON(t, srvAnon, "/v1/workspaces", "", &anonWS)

	// 1. /healthz and /v1/version advertise local cluster name.
	var health map[string]any
	getJSON(t, srv, "/healthz", "", &health)
	if health["status"] != "ok" || health["cluster"] != "gpu-bj-1" {
		t.Fatalf("health = %+v", health)
	}
	var ver map[string]any
	getJSON(t, srv, "/v1/version", "", &ver)
	if ver["cluster"] != "gpu-bj-1" {
		t.Fatalf("version = %+v", ver)
	}

	// 2. /v1/overview returns local cluster + discovered k8s version + pod counts.
	var overview struct {
		Cluster ListItem       `json:"cluster"`
		Pods    map[string]int `json:"pods"`
	}
	getJSON(t, srv, "/v1/overview", testSecret, &overview)
	cl := overview.Cluster
	if cl.Name != "gpu-bj-1" || cl.DisplayName != "Beijing GPU" || cl.Region != "cn-north" || !cl.Ready {
		t.Fatalf("unexpected local cluster overview: %+v", cl)
	}
	if cl.KubernetesVersion != "v1.31.2" {
		t.Fatalf("KubernetesVersion = %q, want v1.31.2", cl.KubernetesVersion)
	}
	if overview.Pods["running"] != 1 || overview.Pods["total"] != 2 {
		t.Fatalf("overview pods = %+v", overview.Pods)
	}
	var v1Overview struct {
		Cluster ListItem `json:"cluster"`
	}
	getJSON(t, srv, "/v1/overview", testSecret, &v1Overview)
	if v1Overview.Cluster.Name != "gpu-bj-1" {
		t.Fatalf("v1 overview = %+v", v1Overview)
	}

	// Legacy /clusters/* and /api/v1/* HTTP routes are removed.
	for _, removed := range []string{
		"/v1/clusters",
		"/v1/clusters/gpu-bj-1/overview",
	} {
		if st, _ := getStatus(t, srv, removed, testSecret); st != http.StatusNotFound && st != http.StatusBadRequest {
			t.Fatalf("removed cluster path %s returned status %d, want 404/400", removed, st)
		}
	}
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/overview", ""},
		{http.MethodGet, "/api/v1/devboxes", ""},
		{http.MethodPost, "/api/v1/apply", `{}`},
		{http.MethodDelete, "/api/v1/devboxes/box-1", ""},
		{http.MethodGet, "/api/v1/volumes/data/fs/ls?path=/", ""},
		{http.MethodGet, "/api/v1/clusters", ""},
	} {
		req, err := http.NewRequestWithContext(t.Context(), tc.method, srv.URL+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+testSecret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("legacy %s %s = %d %s, want 404", tc.method, tc.path, resp.StatusCode, raw)
		}
		var errBody map[string]any
		if err := json.Unmarshal(raw, &errBody); err != nil {
			t.Fatalf("legacy %s %s invalid JSON: %v (%s)", tc.method, tc.path, err, raw)
		}
		if errBody["code"] != "NOT_FOUND" {
			t.Fatalf("legacy %s %s code = %v, want NOT_FOUND", tc.method, tc.path, errBody["code"])
		}
	}

	// 4. Kind requests without X-Kubeport-Cluster route directly to local cluster without impersonation.
	var devboxes struct {
		Kind  string `json:"kind"`
		Total int    `json:"total"`
	}
	getJSON(t, srv, "/v1/workspaces/team-a/devboxes", testSecret, &devboxes)
	if devboxes.Kind != "DevBox" || devboxes.Total != 1 {
		t.Fatalf("devboxes = %+v", devboxes)
	}
	user, groups, lastURL := spy.snapshot()
	if user != "" || len(groups) != 0 {
		t.Fatalf("unexpected impersonation headers: user=%q groups=%v", user, groups)
	}
	if lastURL != "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes" {
		t.Fatalf("unexpected upstream url=%s", lastURL)
	}

	// Explicitly addressing a non-existent cluster fails with 404.
	if st, _ := getStatus(t, srv, "/v1/workspaces/team-a/devboxes?cluster=other-cluster", testSecret); st != http.StatusNotFound {
		t.Fatalf("wrong cluster kind query status = %d, want 404", st)
	}

	// 5. Inventory and metering work directly against single-cluster /v1/inventory routes.
	var v1Inv inventoryView
	getJSON(t, srv, "/v1/inventory", testSecret, &v1Inv)
	if !v1Inv.Synced || onlyFlavor(t, &v1Inv) != "h100-8" {
		t.Fatalf("v1 inventory = %+v", v1Inv)
	}
	var meter usageTotals
	getJSON(t, srv, "/v1/workspaces/team-a/metering", testSecret, &meter)
	if len(meter.Totals) != 1 || meter.Totals[0].Quantity != "2.5" || meter.Totals[0].Records != 1 {
		t.Fatalf("metering = %+v", meter)
	}
	var records MeteringPage
	getJSON(t, srv, "/v1/workspaces/team-a/meteringRecords", testSecret, &records)
	if records.TotalSize != 1 || len(records.Items) != 1 || records.Items[0].Metric != "gpu_hours" {
		t.Fatalf("meteringRecords = %+v", records)
	}

	// 6. STS token defaults cluster to local cluster.
	st, body := postJSONStatus(t, srv, "/v1/sts/token", testSecret, map[string]any{
		"workspace": "team-a",
		"audience":  "ssh-gateway",
		"scope":     "ssh:connect",
	})
	if st != http.StatusOK {
		t.Fatalf("STS status = %d, body = %s", st, body)
	}
	var tok sts.TokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		t.Fatalf("decode STS: %v", err)
	}
	claims, err := s.sts.Verify(tok.AccessToken)
	if err != nil {
		t.Fatalf("Verify STS: %v", err)
	}
	if claims.Cluster != "gpu-bj-1" || claims.Workspace != "team-a" {
		t.Fatalf("STS claims = %+v, want cluster=gpu-bj-1 workspace=team-a", claims)
	}
	if st, _ := postJSONStatus(t, srv, "/v1/sts/token", testSecret, map[string]any{
		"cluster":   "wrong-cluster",
		"workspace": "team-a",
	}); st != http.StatusNotFound {
		t.Fatalf("STS wrong cluster status = %d, want 404", st)
	}
}

func TestDisableConsole(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	consoleDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(consoleDir, "index.html"), []byte("<html>ok</html>"), 0o600); err != nil {
		t.Fatal(err)
	}

	sOn := newStandaloneTestServer(t, k8sSrv.URL, func(c *Config) {
		c.ConsoleDir = consoleDir
		c.DisableConsole = false
	})
	srvOn := newTestHTTPServer(t, sOn)
	if st, body := getStatus(t, srvOn, "/", ""); st != http.StatusOK || string(body) != "<html>ok</html>" {
		t.Fatalf("console enabled: status=%d body=%q", st, body)
	}

	sOff := newStandaloneTestServer(t, k8sSrv.URL, func(c *Config) {
		c.ConsoleDir = consoleDir
		c.DisableConsole = true
	})
	srvOff := newTestHTTPServer(t, sOff)
	if st, _ := getStatus(t, srvOff, "/", ""); st != http.StatusNotFound {
		t.Fatalf("console disabled: GET / status = %d, want 404", st)
	}
	if st, _ := getStatus(t, srvOff, "/docs", ""); st != http.StatusNotFound {
		t.Fatalf("console disabled: GET /docs status = %d, want 404", st)
	}
	if st, _ := getStatus(t, srvOff, "/v1/version", ""); st != http.StatusOK {
		t.Fatalf("console disabled: GET /v1/version status = %d, want 200", st)
	}

	// Default embedded zero-build Cluster & OpenAPI 3.1 Inspector when ConsoleDir is empty.
	sInsp := newStandaloneTestServer(t, k8sSrv.URL, func(c *Config) {
		c.ConsoleDir = ""
		c.DisableConsole = false
	})
	srvInsp := newTestHTTPServer(t, sInsp)
	if st, body := getStatus(t, srvInsp, "/", ""); st != http.StatusOK || !strings.Contains(string(body), "Single-Cluster API") {
		t.Fatalf("embedded inspector root: status=%d body_len=%d", st, len(body))
	}
	if st, body := getStatus(t, srvInsp, "/docs", ""); st != http.StatusOK || !strings.Contains(string(body), "OpenAPI Explorer") {
		t.Fatalf("embedded inspector /docs: status=%d body_len=%d", st, len(body))
	}
}

func TestInventoryResourcePoolFilter(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)

	sch := runtime.NewScheme()
	listKinds := map[schema.GroupVersionResource]string{
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools"}:  "ResourcePoolList",
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes"}:  "InstanceTypeList",
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces"}:     "WorkspaceList",
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "computecohorts"}: "ComputeCohortList",
	}
	poolGPU := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "ResourcePool",
			"metadata":   map[string]any{"name": "h100"},
			"spec":       map[string]any{"displayName": "H100", "instanceTypes": []any{"h100-8"}},
			"status":     map[string]any{"totalGPU": int64(8), "allocatedGPU": int64(0), "freeGPU": int64(8), "healthyNodes": int64(1), "totalNodes": int64(1)},
		},
	}
	poolCPU := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "ResourcePool",
			"metadata":   map[string]any{"name": "cpu-aux"},
			"spec":       map[string]any{"displayName": "CPU", "instanceTypes": []any{"cpu-4c8g"}},
			"status":     map[string]any{"totalGPU": int64(0), "allocatedGPU": int64(0), "freeGPU": int64(0), "healthyNodes": int64(2), "totalNodes": int64(2)},
		},
	}
	itGPU := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "h100-8"},
			"spec":       map[string]any{"cpu": int64(64), "memory": "512Gi", "gpu": int64(8), "gpuType": "H100"},
		},
	}
	itCPU := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "cpu-4c8g"},
			"spec":       map[string]any{"cpu": int64(4), "memory": "8Gi"},
		},
	}
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(sch, listKinds, poolGPU, poolCPU, itGPU, itCPU)
	s.inv.Subscribe("gpu-bj-1", 1, dyn)
	if !s.inv.WaitForSync(t.Context(), "gpu-bj-1", 5*time.Second) {
		t.Fatalf("inventory cache did not sync")
	}

	srv := newTestHTTPServer(t, s)

	var all inventoryView
	getJSON(t, srv, "/v1/inventory", testSecret, &all)
	if len(all.Availability) != 2 {
		t.Fatalf("unfiltered inventory = %+v, want 2 entries", all.Availability)
	}

	var byResourcePool inventoryView
	getJSON(t, srv, "/v1/inventory?resourcePool=h100", testSecret, &byResourcePool)
	if len(byResourcePool.Availability) != 1 || byResourcePool.Availability[0].Pool != "h100" || byResourcePool.Availability[0].Flavor != "h100-8" {
		t.Fatalf("resourcePool=h100 inventory = %+v", byResourcePool)
	}

	var byAlias inventoryView
	getJSON(t, srv, "/v1/inventory?pool=cpu-aux", testSecret, &byAlias)
	if len(byAlias.Availability) != 1 || byAlias.Availability[0].Pool != "cpu-aux" || byAlias.Availability[0].Flavor != "cpu-4c8g" {
		t.Fatalf("pool=cpu-aux inventory = %+v", byAlias)
	}

	var bothEqual inventoryView
	getJSON(t, srv, "/v1/inventory?resourcePool=h100&pool=h100", testSecret, &bothEqual)
	if len(bothEqual.Availability) != 1 || bothEqual.Availability[0].Pool != "h100" {
		t.Fatalf("equal resourcePool&pool inventory = %+v", bothEqual)
	}

	st, conflictBody := getStatus(t, srv, "/v1/inventory?resourcePool=h100&pool=cpu-aux", testSecret)
	if st != http.StatusBadRequest || !strings.Contains(string(conflictBody), `"code":"BAD_REQUEST"`) {
		t.Fatalf("conflicting resourcePool&pool = %d %s, want 400 BAD_REQUEST", st, conflictBody)
	}

	st, missingBody := getStatus(t, srv, "/v1/inventory?resourcePool=missing", testSecret)
	if st != http.StatusOK || !strings.Contains(string(missingBody), `"availability":[]`) {
		t.Fatalf("missing pool = %d %s, want 200 with non-null availability:[]", st, missingBody)
	}
	var missingView inventoryView
	if err := json.Unmarshal(missingBody, &missingView); err != nil {
		t.Fatalf("decode missing pool body: %v", err)
	}
	if !missingView.Synced || len(missingView.Availability) != 0 {
		t.Fatalf("missing pool view = %+v, want synced=true and 0 items", missingView)
	}
}

var _ = metav1.Time{}
