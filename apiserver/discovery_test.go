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
	"testing"

	openapi_v2 "github.com/google/gnostic-models/openapiv2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/openapi"
	restclient "k8s.io/client-go/rest"
)

type fakeDiscovery struct {
	lists     []*metav1.APIResourceList
	openAPIV3 openapi.Client
}

func (f *fakeDiscovery) ServerGroups() (*metav1.APIGroupList, error) {
	return &metav1.APIGroupList{}, nil
}
func (f *fakeDiscovery) ServerResourcesForGroupVersion(string) (*metav1.APIResourceList, error) {
	return nil, nil
}
func (f *fakeDiscovery) ServerGroupsAndResources() ([]*metav1.APIGroup, []*metav1.APIResourceList, error) {
	return nil, f.lists, nil
}
func (f *fakeDiscovery) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	return f.lists, nil
}
func (f *fakeDiscovery) ServerPreferredNamespacedResources() ([]*metav1.APIResourceList, error) {
	return nil, nil
}
func (f *fakeDiscovery) ServerVersion() (*version.Info, error) {
	return &version.Info{GitVersion: "v1.34.1"}, nil
}
func (f *fakeDiscovery) OpenAPISchema() (*openapi_v2.Document, error) { return nil, nil }
func (f *fakeDiscovery) OpenAPIV3() openapi.Client                    { return f.openAPIV3 }
func (f *fakeDiscovery) RESTClient() restclient.Interface             { return nil }
func (f *fakeDiscovery) WithLegacy() discovery.DiscoveryInterface     { return f }

func TestDiscoveryFeedsDomainCapabilitiesOnly(t *testing.T) {
	disc := &fakeDiscovery{
		lists: []*metav1.APIResourceList{
			{
				// Core v1 primitives never enter the domain kind catalog.
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{
					{Name: "secrets", Kind: "Secret", Namespaced: true},
					{Name: "pods", Kind: "Pod", Namespaced: true},
				},
			},
			{
				// Sensitive RBAC group must also be excluded.
				GroupVersion: "rbac.authorization.k8s.io/v1",
				APIResources: []metav1.APIResource{
					{Name: "clusterroles", Kind: "ClusterRole", Namespaced: false},
				},
			},
			{
				GroupVersion: "devbox.scclabs.dev/v1alpha1",
				APIResources: []metav1.APIResource{
					{Name: "devboxes", SingularName: "devbox", ShortNames: []string{"db"}, Kind: "DevBox", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "patch", "delete"}},
					{Name: "devboxes/status", Kind: "DevBox", Namespaced: true},
				},
			},
			{
				GroupVersion: "fileserver.scclabs.dev/v1alpha1",
				APIResources: []metav1.APIResource{
					{Name: "fileservers", SingularName: "fileserver", ShortNames: []string{"fs"}, Kind: "FileServer", Namespaced: true},
				},
			},
		},
	}

	s := newStandaloneTestServer(t, "http://127.0.0.1:1", func(cfg *Config) {
		cfg.Discovery = disc
	})
	s.syncDiscovery(t.Context(), true)

	seen := map[string]bool{}
	for _, k := range s.kinds.All() {
		seen[k.Kind] = true
	}
	if !seen["DevBox"] || !seen["FileServer"] {
		t.Fatalf("missing discovered operator kinds: %+v", seen)
	}
	if seen["Secret"] || seen["ClusterRole"] {
		t.Fatalf("sensitive or primitive kinds leaked into discovery: %+v", seen)
	}

	srv := newTestHTTPServer(t, s)

	// The dynamic kind catalog endpoint no longer exists.
	if st, body := getStatus(t, srv, "/v1/kinds", testSecret); st != http.StatusNotFound {
		t.Fatalf("GET /v1/kinds = %d (%s), want 404", st, body)
	}

	// /v1/openapi.json is the deterministic, strongly typed gateway contract.
	_, oaRaw := getStatus(t, srv, "/v1/openapi.json", "")
	var parsed map[string]any
	if err := json.Unmarshal(oaRaw, &parsed); err != nil {
		t.Fatalf("decode /v1/openapi.json: %v", err)
	}
	paths := parsed["paths"].(map[string]any)
	for _, p := range []string{
		"/v1/capabilities",
		"/v1/namespaces/{namespace}/instancetypes",
		"/v1/namespaces/{namespace}/storageclasses",
		"/v1/namespaces/{namespace}/devboxes",
		"/v1/namespaces/{namespace}/devboxes/{name}:diagnose",
		"/v1/namespaces/{namespace}/fileservers",
		"/v1/namespaces/{namespace}/traintasks/{name}:diagnose",
		"/v1/k8s/{path}",
	} {
		if _, ok := paths[p]; !ok {
			t.Fatalf("missing gateway path %q in OpenAPI document", p)
		}
	}
	for _, p := range []string{
		"/v1/raw/namespaces/{namespace}/devboxes",
		"/v1/namespaces/{namespace}/volumes",
		"/v1/kinds",
		"/v1/apply",
	} {
		if _, ok := paths[p]; ok {
			t.Fatalf("unexpected removed path %q in OpenAPI document", p)
		}
	}
	schemas := parsed["components"].(map[string]any)["schemas"].(map[string]any)
	if _, ok := schemas["DiagnoseResponse"]; !ok {
		t.Fatal("missing strongly typed DiagnoseResponse schema")
	}
	if _, ok := schemas["dev.scclabs.devbox.v1alpha1.DevBox"]; ok {
		t.Fatal("discovered OpenAPI v3 schema leaked into the static document")
	}

	// Primitives and secret-bearing collections are plain 404s, never routed.
	if st, body := getStatus(t, srv, "/v1/namespaces/team-a/secrets", testSecret); st != http.StatusNotFound {
		t.Fatalf("GET /v1/namespaces/team-a/secrets = (%d, %s), want 404", st, body)
	}
}

type fakeOpenAPIGV struct {
	raw    []byte
	called *bool
}

func (g *fakeOpenAPIGV) ServerRelativeURL() string { return "" }

func (g *fakeOpenAPIGV) Schema(_ string) ([]byte, error) {
	if g.called != nil {
		*g.called = true
	}
	return g.raw, nil
}

type fakeOpenAPIClient struct {
	paths map[string]openapi.GroupVersion
}

func (c *fakeOpenAPIClient) Paths() (map[string]openapi.GroupVersion, error) {
	return c.paths, nil
}

func TestLiveCRDSchemaOverrideAndAllowlist(t *testing.T) {
	coreCalled := false
	rbacCalled := false
	devboxCalled := false

	// Live DevBox CRD schema removes persistWorkspace and adds rootDisk.encryption.
	liveDevboxDoc := `{
		"components": {
			"schemas": {
				"dev.scclabs.devbox.v1alpha1.DevBox": {
					"description": "Live DevBox schema from cluster",
					"type": "object",
					"x-kubernetes-group-version-kind": [{"group":"devbox.scclabs.dev","version":"v1alpha1","kind":"DevBox"}],
					"properties": {
						"apiVersion": {"type": "string"},
						"kind": {"type": "string"},
						"metadata": {"$ref": "#/components/schemas/io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta"},
						"spec": {
							"type": "object",
							"required": ["image", "instanceTypeRef"],
							"properties": {
								"image": {"type": "string"},
								"instanceTypeRef": {"type": "string"},
								"rootDisk": {
									"type": "object",
									"properties": {
										"size": {"$ref": "#/components/schemas/io.k8s.apimachinery.pkg.api.resource.Quantity"},
										"encryption": {"type": "boolean"}
									}
								}
							}
						}
					}
				},
				"io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta": {"type": "object"}
			}
		}
	}`

	disc := &fakeDiscovery{
		lists: []*metav1.APIResourceList{
			{
				GroupVersion: "devbox.scclabs.dev/v1alpha1",
				APIResources: []metav1.APIResource{
					{Name: "devboxes", Kind: "DevBox", Namespaced: true},
				},
			},
		},
		openAPIV3: &fakeOpenAPIClient{
			paths: map[string]openapi.GroupVersion{
				"api/v1":                            &fakeOpenAPIGV{raw: []byte(`{}`), called: &coreCalled},
				"apis/rbac.authorization.k8s.io/v1": &fakeOpenAPIGV{raw: []byte(`{}`), called: &rbacCalled},
				"apis/devbox.scclabs.dev/v1alpha1":  &fakeOpenAPIGV{raw: []byte(liveDevboxDoc), called: &devboxCalled},
			},
		},
	}

	s := newStandaloneTestServer(t, "http://127.0.0.1:1", func(cfg *Config) {
		cfg.Discovery = disc
	})
	s.syncDiscovery(t.Context(), true)

	if !devboxCalled {
		t.Fatal("expected whitelisted devbox.scclabs.dev/v1alpha1 OpenAPI v3 to be fetched")
	}
	if coreCalled || rbacCalled {
		t.Fatalf("non-whitelisted OpenAPI v3 groups must never be fetched (core=%v, rbac=%v)", coreCalled, rbacCalled)
	}

	srv := newTestHTTPServer(t, s)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/openapi.json", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/openapi.json = %d", resp.StatusCode)
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag on live OpenAPI response")
	}

	var parsed map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		t.Fatal(err)
	}
	schemas := parsed["components"].(map[string]any)["schemas"].(map[string]any)
	if _, leaked := schemas["dev.scclabs.devbox.v1alpha1.DevBox"]; leaked {
		t.Fatal("raw reverse-DNS schema name leaked into OpenAPI components")
	}
	devbox := schemas["DevBox"].(map[string]any)
	props := devbox["properties"].(map[string]any)
	if meta := props["metadata"].(map[string]any); meta["$ref"] != "#/components/schemas/ObjectMeta" {
		t.Fatalf("DevBox metadata = %+v, want ObjectMeta $ref", meta)
	}
	rootDiskProps := props["spec"].(map[string]any)["properties"].(map[string]any)["rootDisk"].(map[string]any)["properties"].(map[string]any)
	if _, stillHasRemoved := rootDiskProps["persistWorkspace"]; stillHasRemoved {
		t.Fatalf("live DevBox schema still contains removed field persistWorkspace: %+v", rootDiskProps)
	}
	if _, hasNew := rootDiskProps["encryption"]; !hasNew {
		t.Fatalf("live DevBox schema missing new field encryption: %+v", rootDiskProps)
	}
	// Non-overridden CRDs (e.g. TrainTask) still fall back cleanly to pinned contracts/crds/.
	if _, ok := schemas["TrainTask"]; !ok {
		t.Fatal("fallback TrainTask schema missing when only DevBox had a live override")
	}

	// Conditional GET with matching ETag returns 304 Not Modified.
	req304, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/openapi.json", http.NoBody)
	req304.Header.Set("If-None-Match", etag)
	resp304, err := http.DefaultClient.Do(req304)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp304.Body.Close()
	if resp304.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional GET = %d, want 304", resp304.StatusCode)
	}

	// ?installed=true requires authentication (#13) and produces a filtered spec with its own cached ETag.
	reqUnauthInst, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/openapi.json?installed=true", http.NoBody)
	respUnauthInst, err := http.DefaultClient.Do(reqUnauthInst)
	if err != nil {
		t.Fatal(err)
	}
	_ = respUnauthInst.Body.Close()
	if respUnauthInst.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/openapi.json?installed=true = %d, want 401", respUnauthInst.StatusCode)
	}

	reqInst, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/openapi.json?installed=true", http.NoBody)
	reqInst.Header.Set("Authorization", "Bearer "+testSecret)
	respInst, err := http.DefaultClient.Do(reqInst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = respInst.Body.Close() }()
	if respInst.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/openapi.json?installed=true = %d", respInst.StatusCode)
	}
	instETag := respInst.Header.Get("ETag")
	if instETag == "" || instETag == etag {
		t.Fatalf("expected distinct installed ETag, got %q (full=%q)", instETag, etag)
	}
	reqInst304, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/openapi.json?installed=true", http.NoBody)
	reqInst304.Header.Set("Authorization", "Bearer "+testSecret)
	reqInst304.Header.Set("If-None-Match", instETag)
	respInst304, err := http.DefaultClient.Do(reqInst304)
	if err != nil {
		t.Fatal(err)
	}
	_ = respInst304.Body.Close()
	if respInst304.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional installed GET = %d, want 304", respInst304.StatusCode)
	}
}
