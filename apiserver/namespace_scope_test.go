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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
)

func callWithNamespace(t *testing.T, srv *httptest.Server, method, path, ns, body string) (status int, raw []byte) {
	t.Helper()
	return doCall(t, srv, method, path, ns, body, nil)
}

func doCall(t *testing.T, srv *httptest.Server, method, path, ns, body string, hdr map[string]string) (status int, raw []byte) {
	t.Helper()
	var reader io.Reader = http.NoBody
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testSecret)
	if ns != "" {
		req.Header.Set(api.HeaderNamespace, ns)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s read: %v", method, path, err)
	}
	return resp.StatusCode, raw
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint"`
	Retryable bool   `json:"retryable"`
}

func decodeErrorBody(t *testing.T, status int, raw []byte) errorBody {
	t.Helper()
	if status < 300 {
		t.Fatalf("expected a failure, got %d (%s)", status, raw)
	}
	var body errorBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("invalid error body: %v (%s)", err, raw)
	}
	return body
}

func TestUnknownNamespaceIsRejectedEverywhere(t *testing.T) {
	var upstreamPaths []string
	var mu sync.Mutex
	record := func(p string) {
		mu.Lock()
		upstreamPaths = append(upstreamPaths, p)
		mu.Unlock()
	}

	existing := map[string]bool{"team-a": true}
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveNamespaceGet(w, r, existing) {
			return
		}
		switch r.URL.Path {
		case "/version", "/api", "/apis", "/openapi/v3":
			// Discovery and version metadata probes are cluster-wide, not tenant resources.
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"major":"1","minor":"34","gitVersion":"v1.34.1"}`))
			return
		}
		record(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	for _, tc := range []struct {
		name   string
		method string
		path   string
		ns     string
		body   string
	}{
		{"list via header", http.MethodGet, "/v1/devboxes", "no-such-ns", ""},
		{"list via path", http.MethodGet, "/v1/namespaces/no-such-ns/devboxes", "", ""},
		{"list via legacy alias path", http.MethodGet, "/v1/workspaces/no-such-ns/devboxes", "", ""},
		{"overview", http.MethodGet, "/v1/overview", "no-such-ns", ""},
		{"namespace overview", http.MethodGet, "/v1/namespaces/no-such-ns/overview", "", ""},
		{"create", http.MethodPost, "/v1/namespaces/no-such-ns/devboxes", "", `{"name":"box-1","spec":{"image":"ubuntu"}}`},
		{"logs", http.MethodGet, "/v1/namespaces/no-such-ns/devboxes/box-1:logs", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := callWithNamespace(t, srv, tc.method, tc.path, tc.ns, tc.body)
			if status != http.StatusNotFound {
				t.Fatalf("status = %d (%s), want 404 NOT_FOUND", status, raw)
			}
			body := decodeErrorBody(t, status, raw)
			if body.Code != api.CodeNotFound || !strings.Contains(body.Message, "no-such-ns") {
				t.Fatalf("unexpected error body: %+v", body)
			}
		})
	}

	if len(upstreamPaths) != 0 {
		t.Fatalf("guard leaked calls to upstream resources: %v", upstreamPaths)
	}
}

func TestFailClosedNamespaceAuthorizationAndRawPodGate(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveNamespaceGet(w, r, map[string]bool{"team-a": true, "team-b": true}) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
	}))
	defer k8sSrv.Close()

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "bob", KeyID: "scoped", Namespaces: []string{"team-a"}}, Hash: identity.HashToken(westSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	// Scoped token can read team-a.
	if st, _ := getStatus(t, srv, "/v1/namespaces/team-a/devboxes", westSecret); st != http.StatusOK {
		t.Fatalf("permitted namespace GET = %d, want 200", st)
	}
	// Scoped token is rejected with 403 on team-b (path, alias, header, cluster-wide list, STS, auth/verify).
	for _, p := range []string{
		"/v1/namespaces/team-b/devboxes",
		"/v1/workspaces/team-b/devboxes",
		"/v1/namespaces/team-b/overview",
		"/v1/devboxes",
		"/v1/auth/verify?namespace=team-b",
	} {
		if st, body := getStatus(t, srv, p, westSecret); st != http.StatusForbidden {
			t.Fatalf("scoped GET %s = %d (%s), want 403", p, st, body)
		}
	}
	if st, body := postJSONStatus(t, srv, "/v1/sts/token", westSecret, map[string]any{"namespace": "team-b"}); st != http.StatusForbidden {
		t.Fatalf("scoped STS team-b = %d (%s), want 403", st, body)
	}
	if st, body := postJSONStatus(t, srv, "/v1/apply", westSecret, map[string]any{
		"manifest": "apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: box-b\n  namespace: team-b\n",
	}); st != http.StatusForbidden {
		t.Fatalf("scoped apply team-b = %d (%s), want 403", st, body)
	}
	for _, p := range []string{"/v1/namespaces/team-b/apply", "/v1/workspaces/team-b/apply"} {
		if st, body := postJSONStatus(t, srv, p, westSecret, map[string]any{
			"manifest": "apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: box-b\n",
		}); st != http.StatusForbidden {
			t.Fatalf("scoped POST %s = %d (%s), want 403", p, st, body)
		}
	}

	// Raw Pod mutations are forbidden when AllowRawPods=false (both collection and apply).
	if st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/pods", testSecret, map[string]any{"name": "rogue-pod", "spec": map[string]any{}}); st != http.StatusForbidden {
		t.Fatalf("POST /v1/namespaces/team-a/pods with AllowRawPods=false = %d (%s), want 403", st, body)
	}
	if st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/apply", testSecret, map[string]any{
		"manifest": "apiVersion: v1\nkind: Pod\nmetadata:\n  name: rogue-pod\nspec:\n  containers:\n    - name: c\n      image: busybox\n",
	}); st != http.StatusForbidden {
		t.Fatalf("POST /v1/namespaces/team-a/apply Pod with AllowRawPods=false = %d (%s), want 403", st, body)
	}
	// Event is read-only.
	if st, body := postJSONStatus(t, srv, "/v1/namespaces/team-a/events", testSecret, map[string]any{"name": "fake-ev", "spec": map[string]any{}}); st != http.StatusForbidden {
		t.Fatalf("POST /v1/namespaces/team-a/events = %d (%s), want 403", st, body)
	}
}

func TestListNamespacesKubeportScopeFilter(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces":
			_, _ = w.Write([]byte(`{
				"apiVersion":"v1","kind":"NamespaceList",
				"items":[
					{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"default"}},
					{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system"}},
					{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"cert-manager"}},
					{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"anytls"}},
					{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kubeport-system"}},
					{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"ws-managed","labels":{"app.kubernetes.io/managed-by":"workspace"}}},
					{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"team-a"}}
				]
			}`))
		case "/apis/devbox.scclabs.dev/v1alpha1/devboxes":
			_, _ = w.Write([]byte(`{
				"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBoxList",
				"items":[{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a"}}]
			}`))
		default:
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
		}
	}))
	defer k8sSrv.Close()

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "bob", KeyID: "scoped", Namespaces: []string{"anytls"}}, Hash: identity.HashToken(westSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	var allResp struct {
		Scope string `json:"scope"`
		Total int    `json:"total"`
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	getJSON(t, srv, "/v1/namespaces", testSecret, &allResp)
	if allResp.Total != 7 || allResp.Scope != "" {
		t.Fatalf("GET /v1/namespaces = (total=%d scope=%q), want total=7 scope=\"\"", allResp.Total, allResp.Scope)
	}

	var kpResp struct {
		Scope string `json:"scope"`
		Total int    `json:"total"`
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	getJSON(t, srv, "/v1/namespaces?scope=kubeport", testSecret, &kpResp)
	if kpResp.Scope != "kubeport" || kpResp.Total != 3 {
		t.Fatalf("GET /v1/namespaces?scope=kubeport = %+v, want scope=kubeport total=3", kpResp)
	}
	got := map[string]bool{}
	for _, it := range kpResp.Items {
		got[it.Name] = true
	}
	for _, want := range []string{"kubeport-system", "team-a", "ws-managed"} {
		if !got[want] {
			t.Fatalf("expected %q in ?scope=kubeport results, got %+v", want, got)
		}
	}
	for _, hidden := range []string{"default", "kube-system", "cert-manager", "anytls"} {
		if got[hidden] {
			t.Fatalf("expected unrelated namespace %q to be hidden, got %+v", hidden, got)
		}
	}

	var scopedResp struct {
		Scope string `json:"scope"`
		Total int    `json:"total"`
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	getJSON(t, srv, "/v1/namespaces?scope=kubeport", westSecret, &scopedResp)
	if scopedResp.Total != 1 || scopedResp.Items[0].Name != "anytls" {
		t.Fatalf("scoped GET /v1/namespaces?scope=kubeport = %+v, want only [anytls]", scopedResp)
	}
}
