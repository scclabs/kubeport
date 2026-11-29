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

	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/schema"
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

func writeTestKeysFile(t *testing.T, keys []identity.Key) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.yaml")
	doc := "keys:\n"
	for i := range keys {
		k := &keys[i]
		doc += "  - user: " + k.User + "\n    keyID: " + k.KeyID + "\n    hash: " + k.Hash + "\n"
		if len(k.Namespaces) > 0 {
			doc += "    namespaces:\n"
			for _, ns := range k.Namespaces {
				doc += "      - " + ns + "\n"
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

func registerTestCRDs(s *Server) {
	devboxKind := kinds.Kind{
		Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1",
		Plural: "devboxes", Namespaced: true, Aliases: []string{"db"},
	}
	wsKind := kinds.Kind{
		Name: "workspace", Kind: "Workspace", Group: "workspace.scclabs.dev", Version: "v1alpha1",
		Plural: "workspaces", ClusterScoped: true, Aliases: []string{"ws"},
	}
	trainKind := kinds.Kind{
		Name: "trainjob", Kind: "TrainJob", Group: "trainjob.scclabs.dev", Version: "v1alpha1",
		Plural: "trainjobs", Namespaced: true, Aliases: []string{"tj"},
	}
	s.RegisterKind(devboxKind, &schema.SchemaEntry{
		Kind: "DevBox", APIVersion: "devbox.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]schema.FieldDoc{"image": {Type: "string"}},
	})
	s.RegisterKind(wsKind, &schema.SchemaEntry{
		Kind: "Workspace", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]schema.FieldDoc{"namespace": {Type: "string"}},
	})
	s.RegisterKind(trainKind, &schema.SchemaEntry{
		Kind: "TrainJob", APIVersion: "trainjob.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]schema.FieldDoc{"image": {Type: "string"}},
	})
}

var fakeNamespaces = map[string]bool{"team-a": true}

func serveNamespaceGet(w http.ResponseWriter, r *http.Request, existing map[string]bool) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if r.URL.Path == "/api/v1/namespaces" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"NamespaceList","items":[{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"team-a"}}]}`))
		return true
	}
	name, ok := strings.CutPrefix(r.URL.Path, "/api/v1/namespaces/")
	if !ok || name == "" || strings.Contains(name, "/") {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	if existing != nil && !existing[name] {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"namespaces %q not found","reason":"NotFound","code":404}`, name)
		return true
	}
	_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":%q}}`, name)
	return true
}

func newFakeLocalAPIServer(t *testing.T) (*httptest.Server, *impersonationSpy) {
	t.Helper()
	spy := &impersonationSpy{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		spy.record(r)
		w.Header().Set("Content-Type", "application/json")
		if serveNamespaceGet(w, r, fakeNamespaces) {
			return
		}
		if ns, ok := namespacedCollectionNamespace(r.URL.Path, r.Method); ok && ns != "team-a" {
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
			return
		}
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"34","gitVersion":"v1.34.1"}`))
		case "/api/v1/pods":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"p1"},"status":{"phase":"Running"}},{"metadata":{"name":"p2"},"status":{"phase":"Pending"}}]}`))
		case "/apis/workspace.scclabs.dev/v1alpha1/workspaces":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"WorkspaceList","items":[{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Workspace","metadata":{"name":"team-a"}}]}`))
		case "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes":
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBoxList","items":[{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a"},"status":{"phase":"Running"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, spy
}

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
	registerTestCRDs(s)
	t.Cleanup(func() { _ = s.Close() })
	return s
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

func TestSingleClusterEndpoints(t *testing.T) {
	k8sSrv, spy := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// Anonymous access exposes built-in and discovered resources cleanly.
	sAnon := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) {
		cfg.KeysFile = ""
		cfg.AllowAnonymous = true
	})
	srvAnon := newTestHTTPServer(t, sAnon)
	var anonNS struct {
		Total int `json:"total"`
	}
	getJSON(t, srvAnon, "/v1/namespaces", "", &anonNS)
	if anonNS.Total != 1 {
		t.Fatalf("anonymous /v1/namespaces total = %d, want 1", anonNS.Total)
	}

	// /healthz and /v1/version.
	var health map[string]any
	getJSON(t, srv, "/healthz", "", &health)
	if health["status"] != "ok" || health["cluster"] != "gpu-bj-1" {
		t.Fatalf("health = %+v", health)
	}

	// /v1/overview returns cluster, namespace count, and pods.
	var overview struct {
		Cluster        ListItem       `json:"cluster"`
		NamespaceCount int            `json:"namespaceCount"`
		Pods           map[string]int `json:"pods"`
	}
	getJSON(t, srv, "/v1/overview", testSecret, &overview)
	if overview.Cluster.Name != "gpu-bj-1" || overview.NamespaceCount != 1 || overview.Pods["running"] != 1 {
		t.Fatalf("unexpected overview = %+v", overview)
	}

	// Both canonical /v1/namespaces/{ns}/* and /v1/workspaces/{ns}/* alias work.
	for _, p := range []string{"/v1/namespaces/team-a/devboxes", "/v1/workspaces/team-a/devboxes"} {
		var devboxes struct {
			Kind  string `json:"kind"`
			Total int    `json:"total"`
		}
		getJSON(t, srv, p, testSecret, &devboxes)
		if devboxes.Kind != "DevBox" || devboxes.Total != 1 {
			t.Fatalf("%s devboxes = %+v", p, devboxes)
		}
		user, groups, lastURL := spy.snapshot()
		if user != "" || len(groups) != 0 {
			t.Fatalf("unexpected impersonation headers: user=%q groups=%v", user, groups)
		}
		if lastURL != "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes" {
			t.Fatalf("unexpected upstream url=%s", lastURL)
		}
	}

	// Cluster-scoped 1-segment /v1/workspaces resolves Workspace CRD without collision.
	var wsList struct {
		Kind  string `json:"kind"`
		Total int    `json:"total"`
	}
	getJSON(t, srv, "/v1/workspaces", testSecret, &wsList)
	if wsList.Kind != "Workspace" || wsList.Total != 1 {
		t.Fatalf("/v1/workspaces = %+v", wsList)
	}

	// Legacy /api/v1/* endpoints return JSON 404.
	if st, _ := getStatus(t, srv, "/api/v1/overview", testSecret); st != http.StatusNotFound {
		t.Fatalf("legacy /api/v1/overview status = %d, want 404", st)
	}

	// Wrong cluster fails 404.
	if st, _ := getStatus(t, srv, "/v1/namespaces/team-a/devboxes?cluster=other", testSecret); st != http.StatusNotFound {
		t.Fatalf("wrong cluster status = %d, want 404", st)
	}

	// STS minting defaults cluster and includes namespace/workspace claims.
	st, body := postJSONStatus(t, srv, "/v1/sts/token", testSecret, map[string]any{
		"namespace": "team-a",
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
	if claims.Cluster != "gpu-bj-1" || claims.Namespace != "team-a" || claims.Workspace != "team-a" {
		t.Fatalf("STS claims = %+v", claims)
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

	sInsp := newStandaloneTestServer(t, k8sSrv.URL)
	srvInsp := newTestHTTPServer(t, sInsp)
	if st, body := getStatus(t, srvInsp, "/docs", ""); st != http.StatusOK || !strings.Contains(string(body), "OpenAPI Explorer") {
		t.Fatalf("embedded inspector /docs: status=%d body_len=%d", st, len(body))
	}
}
