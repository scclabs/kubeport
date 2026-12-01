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
	lists []*metav1.APIResourceList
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
func (f *fakeDiscovery) OpenAPIV3() openapi.Client                    { return nil }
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
		"/v1/namespaces/{namespace}/traintaskgroups/{name}:diagnose",
		"/v1/k8s/{path}",
	} {
		if _, ok := paths[p]; !ok {
			t.Fatalf("missing gateway path %q in OpenAPI document", p)
		}
	}
	for _, p := range []string{
		"/v1/raw/namespaces/{namespace}/devboxes",
		"/v1/namespaces/{namespace}/models",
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
