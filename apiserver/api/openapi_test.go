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
