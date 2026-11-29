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

	openapi_v2 "github.com/google/gnostic-models/openapiv2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/openapi"
	restclient "k8s.io/client-go/rest"
)

type fakeDiscovery struct {
	lists []*metav1.APIResourceList
	oa    openapi.Client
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
func (f *fakeDiscovery) OpenAPIV3() openapi.Client                    { return f.oa }
func (f *fakeDiscovery) RESTClient() restclient.Interface             { return nil }
func (f *fakeDiscovery) WithLegacy() discovery.DiscoveryInterface     { return f }

type fakeOpenAPIClient struct {
	paths map[string]openapi.GroupVersion
}

func (f *fakeOpenAPIClient) Paths() (map[string]openapi.GroupVersion, error) {
	return f.paths, nil
}

type fakeGVSchema struct {
	raw []byte
}

func (f *fakeGVSchema) Schema(string) ([]byte, error) { return f.raw, nil }
func (f *fakeGVSchema) ServerRelativeURL() string     { return "" }

func TestDynamicDiscoveryAndOpenAPIServing(t *testing.T) {
	oaDoc := `{
		"components": {
			"schemas": {
				"dev.scclabs.devbox.v1alpha1.DevBox": {
					"description": "Developer workstation",
					"properties": {
						"spec": {
							"type": "object",
							"required": ["image"],
							"properties": {
								"image": {"type": "string", "description": "Container image"},
								"suspend": {"type": "boolean"}
							}
						}
					}
				}
			}
		}
	}`

	disc := &fakeDiscovery{
		lists: []*metav1.APIResourceList{
			{
				// Core v1 (secrets, configmaps) must be skipped by dynamic discovery so Secrets never leak.
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{
					{Name: "secrets", Kind: "Secret", Namespaced: true},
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
		oa: &fakeOpenAPIClient{
			paths: map[string]openapi.GroupVersion{
				"apis/devbox.scclabs.dev/v1alpha1": &fakeGVSchema{raw: []byte(oaDoc)},
			},
		},
	}

	s := newStandaloneTestServer(t, "http://127.0.0.1:1", func(cfg *Config) {
		cfg.Discovery = disc
	})
	srv := newTestHTTPServer(t, s)

	// /v1/kinds must expose discovered DevBox and FileServer, never Secret or ClusterRole.
	var kindsResp struct {
		Items []kindItem `json:"items"`
	}
	getJSON(t, srv, "/v1/kinds", testSecret, &kindsResp)
	seen := map[string]bool{}
	for _, it := range kindsResp.Items {
		seen[it.Kind] = true
	}
	if !seen["Namespace"] || !seen["Pod"] || !seen["DevBox"] || !seen["FileServer"] {
		t.Fatalf("missing expected kinds in /v1/kinds: %+v", seen)
	}
	if seen["Secret"] || seen["ClusterRole"] {
		t.Fatalf("sensitive kinds leaked into /v1/kinds: %+v", seen)
	}

	// /v1/openapi.json must publish discovered paths & spec properties.
	_, oaRaw := getStatus(t, srv, "/v1/openapi.json", "")
	var parsed map[string]any
	if err := json.Unmarshal(oaRaw, &parsed); err != nil {
		t.Fatalf("decode /v1/openapi.json: %v", err)
	}
	paths := parsed["paths"].(map[string]any)
	if _, ok := paths["/v1/namespaces/{namespace}/fileservers"]; !ok {
		t.Fatal("missing dynamically discovered /v1/namespaces/{namespace}/fileservers in OpenAPI paths")
	}
	schemas := parsed["components"].(map[string]any)["schemas"].(map[string]any)
	dbSchema := schemas["DevBox"].(map[string]any)
	specProps := dbSchema["properties"].(map[string]any)["spec"].(map[string]any)["properties"].(map[string]any)
	if _, ok := specProps["image"]; !ok {
		t.Fatalf("expected OpenAPI v3 discovered spec.image property on DevBox: %+v", specProps)
	}

	// Ensure unknown kind triggers discovery refresh cleanly before failing.
	st, errBody := getStatus(t, srv, "/v1/namespaces/team-a/secrets", testSecret)
	if st != http.StatusBadRequest || !strings.Contains(string(errBody), "unknown kind") {
		t.Fatalf("GET /v1/namespaces/team-a/secrets = (%d, %s), want 400 unknown kind", st, errBody)
	}
	_ = httptest.NewRequest // keep net/http/httptest referenced if needed
}
