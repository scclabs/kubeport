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

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/schema"
)

func TestEveryCoreAndDiscoveredKindIsDocumented(t *testing.T) {
	kc := kinds.NewCatalog(kinds.Kind{
		Name:       "devbox",
		Kind:       "DevBox",
		Group:      "devbox.scclabs.dev",
		Version:    "v1alpha1",
		Plural:     "devboxes",
		Namespaced: true,
	})
	sc := schema.NewCatalog(schema.SchemaEntry{
		Kind:       "DevBox",
		APIVersion: "devbox.scclabs.dev/v1alpha1",
		Scope:      "Namespaced",
		Spec: map[string]schema.FieldDoc{
			"image": {Type: "string", Required: true},
		},
	})

	doc := BuildFrom(kc, sc)
	paths := doc["paths"].(map[string]any)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)

	for _, k := range kc.All() {
		v1Base := "/v1/" + k.Plural
		if k.Namespaced {
			v1Base = "/v1/namespaces/{namespace}/" + k.Plural
		}
		for _, p := range []string{v1Base, v1Base + "/{name}"} {
			if _, ok := paths[p]; !ok {
				t.Fatalf("%s is missing from OpenAPI paths", p)
			}
		}
		if _, ok := schemas[k.Kind]; !ok {
			t.Fatalf("%s has no component schema", k.Kind)
		}
	}
	if _, ok := paths["/v1/namespaces/{namespace}/devboxes/{name}:suspend"]; !ok {
		t.Fatal("expected :suspend path on discovered CRD")
	}
}

func TestHandlerSerializes(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler()(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/openapi.json", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Fatalf("openapi version = %v", doc["openapi"])
	}
}

func TestOpenAPITagExtensionsOrderingAndRawSchemaExample(t *testing.T) {
	kc := kinds.NewCatalog(
		kinds.Kind{
			Name:       "order",
			Kind:       "Order",
			Group:      "acme.cert-manager.io",
			Version:    "v1",
			Plural:     "orders",
			Namespaced: true,
		},
		kinds.Kind{
			Name:       "devbox",
			Kind:       "DevBox",
			Group:      "devbox.scclabs.dev",
			Version:    "v1alpha1",
			Plural:     "devboxes",
			Namespaced: true,
			Aliases:    []string{"db"},
		},
		kinds.Kind{
			Name:          "cluster",
			Kind:          "Cluster",
			Group:         "k3k.io",
			Version:       "v1alpha1",
			Plural:        "clusters",
			ClusterScoped: true,
		},
	)
	sc := schema.NewCatalog(
		schema.FromOpenAPIv3Schema(kinds.Kind{
			Name:       "devbox",
			Kind:       "DevBox",
			Group:      "devbox.scclabs.dev",
			Version:    "v1alpha1",
			Plural:     "devboxes",
			Namespaced: true,
		}, map[string]any{
			"type": "object",
			"properties": map[string]any{
				"spec": map[string]any{
					"type":     "object",
					"required": []any{"image"},
					"properties": map[string]any{
						"image": map[string]any{"type": "string"},
					},
				},
			},
		}),
	)

	doc := BuildFrom(kc, sc)
	paths := doc["paths"].(map[string]any)

	// /v1/overview must use "Overview" tag without colliding with CRD Kind "Cluster".
	ovGet := paths["/v1/overview"].(map[string]any)["get"].(map[string]any)
	ovTags := ovGet["tags"].([]string)
	if len(ovTags) != 1 || ovTags[0] != "Overview" {
		t.Fatalf("/v1/overview tags = %v, want [Overview]", ovTags)
	}
	nsOvGet := paths["/v1/namespaces/{namespace}/overview"].(map[string]any)["get"].(map[string]any)
	if nsOvTags := nsOvGet["tags"].([]string); len(nsOvTags) != 1 || nsOvTags[0] != "Overview" {
		t.Fatalf("/v1/namespaces/{namespace}/overview tags = %v, want [Overview]", nsOvTags)
	}
	crdClusterGet := paths["/v1/clusters"].(map[string]any)["get"].(map[string]any)
	if cTags := crdClusterGet["tags"].([]string); len(cTags) != 1 || cTags[0] != "Cluster" {
		t.Fatalf("/v1/clusters tags = %v, want [Cluster]", cTags)
	}

	// x-tagGroups must place Platform, core/v1, then *.scclabs.dev before third-party groups.
	xTagGroups := doc["x-tagGroups"].([]map[string]any)
	var groupOrder []string
	for _, g := range xTagGroups {
		groupOrder = append(groupOrder, g["name"].(string))
	}
	wantPrefix := []string{"Platform", "core/v1", "devbox.scclabs.dev"}
	if len(groupOrder) < len(wantPrefix) {
		t.Fatalf("x-tagGroups too short: %v", groupOrder)
	}
	for i, w := range wantPrefix {
		if groupOrder[i] != w {
			t.Fatalf("x-tagGroups[%d] = %q, want %q (all=%v)", i, groupOrder[i], w, groupOrder)
		}
	}
	idxAcme, idxK3k := -1, -1
	for i, g := range groupOrder {
		if g == "acme.cert-manager.io" {
			idxAcme = i
		}
		if g == "k3k.io" {
			idxK3k = i
		}
	}
	if idxAcme < 3 || idxK3k < 3 || idxAcme > idxK3k {
		t.Fatalf("unexpected third-party ordering in x-tagGroups: %v", groupOrder)
	}

	// Resource tags must carry x-scope, x-group, x-plural, and x-aliases.
	var devboxTag map[string]any
	for _, tg := range doc["tags"].([]map[string]any) {
		if tg["name"] == "DevBox" {
			devboxTag = tg
			break
		}
	}
	if devboxTag == nil {
		t.Fatal("missing DevBox tag metadata")
	}
	if devboxTag["x-scope"] != "Namespaced" || devboxTag["x-group"] != "devbox.scclabs.dev/v1alpha1" || devboxTag["x-plural"] != "devboxes" {
		t.Fatalf("unexpected DevBox tag metadata: %+v", devboxTag)
	}
	aliases, _ := devboxTag["x-aliases"].([]string)
	if len(aliases) != 1 || aliases[0] != "db" {
		t.Fatalf("DevBox x-aliases = %v, want [db]", devboxTag["x-aliases"])
	}

	// DevBox component schema with RawSchema must still retain example.
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	dbSchema := schemas["DevBox"].(map[string]any)
	if dbSchema["example"] == nil {
		t.Fatalf("expected DevBox schema with RawSchema to preserve example, got %+v", dbSchema)
	}

	// Strongly typed product-domain DTO schemas and /v1/raw/... paths must be present.
	for _, sName := range []string{"CapabilitiesResponse", "DevBoxCreateRequest", "InferenceCreateRequest", "DiagnoseResponse"} {
		if _, ok := schemas[sName]; !ok {
			t.Fatalf("missing domain schema %q", sName)
		}
	}
	for _, pName := range []string{"/v1/capabilities", "/v1/namespaces/{namespace}/inferenceservices", "/v1/namespaces/{namespace}/devboxes/{name}:diagnose", "/v1/raw/namespaces/{namespace}/devboxes"} {
		if _, ok := paths[pName]; !ok {
			t.Fatalf("missing path %q", pName)
		}
	}
}
