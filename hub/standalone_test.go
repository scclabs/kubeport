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
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/hub/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

func writeTestKeysFile(t *testing.T, keys []identity.Key) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.yaml")
	doc := "keys:\n"
	for i := range keys {
		k := &keys[i]
		doc += "  - user: " + k.User + "\n    keyID: " + k.KeyID + "\n    hash: " + k.Hash + "\n"
		if k.Tenant != "" {
			doc += "    tenant: " + k.Tenant + "\n"
		}
		if len(k.Groups) > 0 {
			doc += "    groups:\n"
			for _, g := range k.Groups {
				doc += "      - " + g + "\n"
			}
		}
		if len(k.Clusters) > 0 {
			doc += "    clusters:\n"
			for _, c := range k.Clusters {
				doc += "      - " + c + "\n"
			}
		}
		if len(k.Workspaces) > 0 {
			doc += "    workspaces:\n"
			for _, ws := range k.Workspaces {
				doc += "      - " + ws + "\n"
			}
		}
	}
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStandaloneValidation(t *testing.T) {
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
	})
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))

	if _, err := New(Config{Mode: "invalid", KeysFile: keysPath}, nil, discard); err == nil {
		t.Fatal("expected error for invalid mode")
	}
	if _, err := New(Config{Mode: ModeStandalone, KeysFile: keysPath}, nil, discard); err == nil {
		t.Fatal("expected error when standalone mode lacks LocalConfig")
	}

	h, err := New(Config{
		Mode:        ModeStandalone,
		LocalConfig: &rest.Config{Host: "http://127.0.0.1:1"},
		TunnelAddr:  ":9443", // must be cleared in standalone mode
		KeysFile:    keysPath,
	}, nil, discard)
	if err != nil {
		t.Fatalf("New standalone: %v", err)
	}
	defer func() { _ = h.Close() }()

	if h.cfg.ClusterName != defaultStandaloneClusterName {
		t.Fatalf("ClusterName = %q, want %q", h.cfg.ClusterName, defaultStandaloneClusterName)
	}
	if h.cfg.TunnelAddr != "" {
		t.Fatalf("TunnelAddr = %q, want empty in standalone mode", h.cfg.TunnelAddr)
	}
	if h.syncer != nil {
		t.Fatal("expected syncer to be nil in stateless standalone mode")
	}
}

func newFakeLocalAPIServer(t *testing.T) (*httptest.Server, *impersonationSpy) {
	t.Helper()
	spy := &impersonationSpy{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		spy.record(r)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/api/v1/pods":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"p1"},"status":{"phase":"Running"}},{"metadata":{"name":"p2"},"status":{"phase":"Pending"}}]}`))
		case "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes":
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBoxList","items":[{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a"},"status":{"phase":"Running"}}]}`))
		case "/apis/metering.scclabs.dev/v1alpha1/usagerecords":
			_, _ = w.Write([]byte(`{"apiVersion":"metering.scclabs.dev/v1alpha1","kind":"UsageRecordList","items":[{"apiVersion":"metering.scclabs.dev/v1alpha1","kind":"UsageRecord","metadata":{"name":"u1"},"spec":{"workspace":"team-a","metric":"gpu_hours","quantity":"2.5","amount":"10.00","currency":"USD"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, spy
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

func newStandaloneTestHub(t *testing.T, localURL string, opts ...func(*Config)) *Hub {
	t.Helper()
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "bob", KeyID: "other", Clusters: []string{"other-cluster"}, Workspaces: []string{"team-a"}}, Hash: identity.HashToken(westSecret)},
	})
	cfg := Config{
		Mode:               ModeStandalone,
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
	// Pass nil controller-runtime client to guarantee standalone mode never
	// touches ManagedCluster CRDs or a management cluster.
	h, err := New(cfg, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New standalone hub: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestStandaloneEndpointsAndImpersonation(t *testing.T) {
	k8sSrv, spy := newFakeLocalAPIServer(t)
	h := newStandaloneTestHub(t, k8sSrv.URL)
	subscribeCluster(t, h, "gpu-bj-1", "h100-8")
	srv := newTestServer(t, h)

	// 1. /healthz and /v1/version advertise standalone mode and local cluster name.
	var health map[string]any
	getJSON(t, srv, "/healthz", "", &health)
	if health["mode"] != "standalone" || health["status"] != "ok" {
		t.Fatalf("health = %+v", health)
	}
	var ver map[string]any
	getJSON(t, srv, "/v1/version", "", &ver)
	if ver["mode"] != "standalone" || ver["cluster"] != "gpu-bj-1" {
		t.Fatalf("version = %+v", ver)
	}

	// 2. /api/v1/clusters returns the single local cluster with discovered k8s version.
	var clusters struct {
		Items []ListItem `json:"items"`
		Total int        `json:"total"`
	}
	getJSON(t, srv, "/api/v1/clusters", testSecret, &clusters)
	if clusters.Total != 1 || len(clusters.Items) != 1 {
		t.Fatalf("clusters = %+v, want 1 item", clusters)
	}
	cl := clusters.Items[0]
	if cl.Name != "gpu-bj-1" || cl.DisplayName != "Beijing GPU" || cl.Region != "cn-north" || cl.ConnectMode != "Local" || !cl.Ready {
		t.Fatalf("unexpected local cluster item: %+v", cl)
	}
	if cl.KubernetesVersion != "v1.31.2" {
		t.Fatalf("KubernetesVersion = %q, want v1.31.2", cl.KubernetesVersion)
	}

	// Scoped key for another cluster sees 0 clusters and 403 on local cluster.
	getJSON(t, srv, "/api/v1/clusters", westSecret, &clusters)
	if clusters.Total != 0 {
		t.Fatalf("other-cluster key saw %d clusters, want 0", clusters.Total)
	}
	if st, _ := getStatus(t, srv, "/api/v1/clusters/gpu-bj-1", westSecret); st != http.StatusForbidden {
		t.Fatalf("foreign-scoped key status = %d, want 403", st)
	}
	if st, _ := getStatus(t, srv, "/api/v1/clusters/unknown", testSecret); st != http.StatusNotFound {
		t.Fatalf("unknown cluster status = %d, want 404", st)
	}

	// 3. /api/v1/clusters/{name}/overview returns cluster + pod counts.
	var overview struct {
		Cluster ListItem       `json:"cluster"`
		Pods    map[string]int `json:"pods"`
	}
	getJSON(t, srv, "/api/v1/clusters/gpu-bj-1/overview", testSecret, &overview)
	if overview.Cluster.Name != "gpu-bj-1" || overview.Pods["running"] != 1 || overview.Pods["total"] != 2 {
		t.Fatalf("overview = %+v", overview)
	}

	// 4. Kind requests without X-Kubeport-Cluster route to local cluster with impersonation.
	var devboxes struct {
		Kind  string `json:"kind"`
		Total int    `json:"total"`
	}
	getJSON(t, srv, "/v1/workspaces/team-a/devboxes", testSecret, &devboxes)
	if devboxes.Kind != "DevBox" || devboxes.Total != 1 {
		t.Fatalf("devboxes = %+v", devboxes)
	}
	user, groups, lastURL := spy.snapshot()
	if user != "alice@all" {
		t.Fatalf("Impersonate-User = %q, want alice@all", user)
	}
	if len(groups) == 0 || lastURL != "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes" {
		t.Fatalf("unexpected impersonation: groups=%v url=%s", groups, lastURL)
	}

	// Explicitly addressing a non-existent cluster fails with 404.
	if st, _ := getStatus(t, srv, "/v1/workspaces/team-a/devboxes?cluster=other-cluster", testSecret); st != http.StatusNotFound {
		t.Fatalf("wrong cluster kind query status = %d, want 404", st)
	}

	// 5. Inventory and metering work without ManagedCluster CRDs.
	var inv inventoryView
	getJSON(t, srv, "/api/v1/clusters/gpu-bj-1/inventory", testSecret, &inv)
	if !inv.Synced || onlyFlavor(t, inv) != "h100-8" {
		t.Fatalf("inventory = %+v", inv)
	}
	if st, _ := getStatus(t, srv, "/api/v1/clusters/other/inventory", testSecret); st != http.StatusNotFound {
		t.Fatalf("unknown cluster inventory status = %d, want 404", st)
	}
	var meter usageTotals
	getJSON(t, srv, "/v1/workspaces/team-a/metering", testSecret, &meter)
	if len(meter.Totals) != 1 || meter.Totals[0].Quantity != "2.5" || meter.Totals[0].Amount != "10" {
		t.Fatalf("metering = %+v", meter)
	}

	// 6. STS token defaults cluster to local cluster in standalone mode.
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
	claims, err := h.sts.Verify(tok.AccessToken)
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

func TestStandaloneRejectsFleetEndpoints(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	h := newStandaloneTestHub(t, k8sSrv.URL)
	srv := newTestServer(t, h)

	for _, tc := range []struct {
		path   string
		secret string
	}{
		{"/api/v1/clusters/join?name=az2", testSecret},
		{"/v1/clusters:join?name=az2", testSecret},
		{"/api/v1/clusters/enroll", ""},
		{"/v1/clusters:enroll", ""},
	} {
		st, body := postJSONStatus(t, srv, tc.path, tc.secret, map[string]any{})
		if st != http.StatusNotImplemented {
			t.Fatalf("POST %s: status = %d, want 501 (body=%s)", tc.path, st, body)
		}
		var errBody struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(body, &errBody); err != nil {
			t.Fatalf("POST %s: decode error body: %v", tc.path, err)
		}
		if errBody.Code != "STANDALONE_MODE" {
			t.Fatalf("POST %s: code = %q, want STANDALONE_MODE", tc.path, errBody.Code)
		}
	}
}

func TestDisableConsole(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	consoleDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(consoleDir, "index.html"), []byte("<html>ok</html>"), 0o600); err != nil {
		t.Fatal(err)
	}

	hOn := newStandaloneTestHub(t, k8sSrv.URL, func(c *Config) {
		c.ConsoleDir = consoleDir
		c.DisableConsole = false
	})
	srvOn := newTestServer(t, hOn)
	if st, body := getStatus(t, srvOn, "/", ""); st != http.StatusOK || string(body) != "<html>ok</html>" {
		t.Fatalf("console enabled: status=%d body=%q", st, body)
	}

	hOff := newStandaloneTestHub(t, k8sSrv.URL, func(c *Config) {
		c.ConsoleDir = consoleDir
		c.DisableConsole = true
	})
	srvOff := newTestServer(t, hOff)
	if st, _ := getStatus(t, srvOff, "/", ""); st != http.StatusNotFound {
		t.Fatalf("console disabled: GET / status = %d, want 404", st)
	}
	if st, _ := getStatus(t, srvOff, "/v1/version", ""); st != http.StatusOK {
		t.Fatalf("console disabled: GET /v1/version status = %d, want 200", st)
	}
}
