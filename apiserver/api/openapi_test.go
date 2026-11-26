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
	"strings"
	"testing"

	"github.com/scclabs/kubeport/pkg/kinds"
)

// TestEveryKindIsDocumented is the property the generated document exists
// for: adding a CRD to the kind table must put it on the wire, not require a
// second edit in the OpenAPI file.
func TestEveryKindIsDocumented(t *testing.T) {
	doc := Build()
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		t.Fatal("no paths")
	}
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		for _, p := range []string{"/api/v1/" + k.Plural, "/api/v1/" + k.Plural + "/{name}"} {
			if _, ok := paths[p]; !ok {
				t.Fatalf("%s is missing from the document", p)
			}
		}
		if _, ok := schemas[k.Kind]; !ok {
			t.Fatalf("%s has no schema", k.Kind)
		}
	}
}

// TestHandlerSerializes proves the document is JSON-serialisable — a map with
// a non-marshalable value would build fine and fail only in production.
func TestHandlerSerializes(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler()(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/openapi.json", http.NoBody))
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

func TestOpenAPIValidJSONSchemaTypesAndParity(t *testing.T) {
	doc := Build()
	paths := doc["paths"].(map[string]any)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)

	validTypes := map[string]bool{
		"string": true, "integer": true, "number": true, "boolean": true, "object": true, "array": true,
	}

	// Every kind must have spec.properties (including ClusterImage and ImageRegistry)
	// and every property type must be a valid JSON Schema 2020-12 type.
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		ks := schemas[k.Kind].(map[string]any)
		spec := ks["properties"].(map[string]any)["spec"].(map[string]any)
		props, ok := spec["properties"].(map[string]any)
		if !ok || len(props) == 0 {
			t.Fatalf("%s spec has no properties in OpenAPI schema", k.Kind)
		}
		for fieldName, rawProp := range props {
			prop := rawProp.(map[string]any)
			typ, _ := prop["type"].(string)
			if !validTypes[typ] {
				t.Errorf("%s.spec.%s has invalid JSON Schema type %q", k.Kind, fieldName, typ)
			}
			if typ == "array" {
				if _, hasItems := prop["items"]; !hasItems {
					t.Errorf("%s.spec.%s is array without items schema", k.Kind, fieldName)
				}
			}
		}

		// Item path must NOT advertise unimplemented PATCH.
		itemOps := paths["/api/v1/"+k.Plural+"/{name}"].(map[string]any)
		if _, hasPatch := itemOps["patch"]; hasPatch {
			t.Errorf("/api/v1/%s/{name} advertises unimplemented patch operation", k.Plural)
		}

		// List path must advertise labelSelector and view (not fieldSelector).
		listGet := paths["/api/v1/"+k.Plural].(map[string]any)["get"].(map[string]any)
		params := listGet["parameters"].([]any)
		var sawLabel, sawView bool
		for _, p := range params {
			pm := p.(map[string]any)
			switch pm["name"] {
			case "fieldSelector":
				t.Errorf("/api/v1/%s still advertises fieldSelector instead of labelSelector", k.Plural)
			case "labelSelector":
				sawLabel = true
			case "view":
				sawView = true
			}
		}
		if !sawLabel || !sawView {
			t.Errorf("/api/v1/%s missing labelSelector (%v) or view (%v) query param", k.Plural, sawLabel, sawView)
		}
	}

	// Ensure single-cluster routes omit /clusters path prefixes and cluster parameters.
	for pathStr, rawMethods := range paths {
		if strings.Contains(pathStr, "/clusters") {
			t.Errorf("OpenAPI path %q must not include /clusters in single-cluster architecture", pathStr)
		}
		methods, _ := rawMethods.(map[string]any)
		for _, rawOp := range methods {
			op, _ := rawOp.(map[string]any)
			params, _ := op["parameters"].([]any)
			for _, rawParam := range params {
				pm, _ := rawParam.(map[string]any)
				name, _ := pm["name"].(string)
				if name == "cluster" || name == HeaderCluster {
					t.Errorf("OpenAPI path %q must not advertise multi-cluster parameter %q", pathStr, name)
				}
			}
		}
	}

	// Verify /v1 and /api/v1 single-cluster overview, inventory, STS, and meteringRecords.
	for _, p := range []string{
		"/healthz",
		"/readyz",
		"/v1/version",
		"/api/v1/version",
		"/v1/kinds",
		"/api/v1/kinds",
		"/v1/openapi.json",
		"/api/v1/openapi.json",
		"/.well-known/jwks.json",
		"/v1/.well-known/jwks.json",
		"/v1/auth/methods",
		"/api/v1/auth/methods",
		"/v1/auth/verify",
		"/api/v1/auth/verify",
		"/v1/auth/login",
		"/api/v1/auth/login",
		"/v1/auth/logout",
		"/api/v1/auth/logout",
		"/v1/auth/oidc/start",
		"/api/v1/auth/oidc/start",
		"/v1/auth/oidc/callback",
		"/api/v1/auth/oidc/callback",
		"/v1/apply",
		"/api/v1/apply",
		"/v1/overview",
		"/api/v1/overview",
		"/v1/workspaces/{workspace}/overview",
		"/api/v1/workspaces/{workspace}/overview",
		"/v1/inventory",
		"/api/v1/inventory",
		"/v1/sts/token",
		"/api/v1/sts/token",
		"/v1/iam:mintScopedToken",
		"/v1/metering",
		"/api/v1/metering",
		"/v1/metering/records",
		"/v1/workspaces/{workspace}/meteringRecords",
		"/api/v1/volumes/{volume}/fs/{action}",
		"/v1/workspaces/{workspace}/devboxes/{name}",
		"/v1/workspaces/{workspace}/devboxes/{name}:{action}",
		"/v1/workspaces/{workspace}/devboxes/{name}/logs",
		"/api/v1/devboxes/{name}/logs",
		"/v1/clusterimages/{name}",
		"/v1/clusterimages/{name}:{action}",
	} {
		if _, ok := paths[p]; !ok {
			t.Errorf("expected path %s missing from OpenAPI", p)
		}
	}
	for _, s := range []string{"SystemOverview", "Inventory", "MeteringRecord", "MeteringPage"} {
		if _, ok := schemas[s]; !ok {
			t.Errorf("expected schema %s missing from components.schemas", s)
		}
	}

	principalProps := schemas["Principal"].(map[string]any)["properties"].(map[string]any)
	if _, hasWSRoles := principalProps["workspaceRoles"]; !hasWSRoles {
		t.Errorf("Principal schema missing workspaceRoles property")
	}

	// Verify InstanceType advertises unified physical ResourceSpec fields,
	// and Principal omits stale multi-cluster properties.
	itProps := schemas["InstanceType"].(map[string]any)["properties"].(map[string]any)["spec"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"isResourceSpec", "displayName", "rdma", "gpuMemoryGiB"} {
		if _, ok := itProps[field]; !ok {
			t.Errorf("InstanceType.spec missing %q in OpenAPI schema", field)
		}
	}
	if _, hasClusters := principalProps["clusters"]; hasClusters {
		t.Errorf("Principal schema must not advertise stale multi-cluster field %q", "clusters")
	}
}

func TestOpenAPITagGroupsAndExamples(t *testing.T) {
	doc := Build()

	rawGroups, ok := doc["x-tagGroups"].([]map[string]any)
	if !ok || len(rawGroups) == 0 {
		t.Fatalf("x-tagGroups missing or empty: %T", doc["x-tagGroups"])
	}
	groupedTags := map[string]bool{}
	for _, g := range rawGroups {
		name, _ := g["name"].(string)
		if name == "" {
			t.Fatalf("x-tagGroups entry has empty name: %+v", g)
		}
		tagList, _ := g["tags"].([]string)
		if len(tagList) == 0 {
			t.Fatalf("x-tagGroups entry %q has empty tags list", name)
		}
		for _, tag := range tagList {
			groupedTags[tag] = true
		}
	}

	rawTags, ok := doc["tags"].([]map[string]any)
	if !ok || len(rawTags) == 0 {
		t.Fatalf("tags missing or empty: %T", doc["tags"])
	}
	for _, tagObj := range rawTags {
		name, _ := tagObj["name"].(string)
		if !groupedTags[name] {
			t.Errorf("tag %q is missing from x-tagGroups", name)
		}
	}

	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		ks, ok := schemas[k.Kind].(map[string]any)
		if !ok {
			t.Fatalf("%s schema missing", k.Kind)
		}
		if ks["example"] == nil {
			t.Errorf("%s schema missing example", k.Kind)
		}
	}
}
