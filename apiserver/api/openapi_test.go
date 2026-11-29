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
	"github.com/scclabs/kubeport/pkg/schema"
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
		v1Base := "/v1/" + k.Plural
		if k.Namespaced {
			v1Base = "/v1/workspaces/{workspace}/" + k.Plural
		}
		for _, p := range []string{v1Base, v1Base + "/{name}"} {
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

		v1Base := "/v1/" + k.Plural
		if k.Namespaced {
			v1Base = "/v1/workspaces/{workspace}/" + k.Plural
		}

		// Item path must advertise GET, PATCH, and DELETE.
		itemOps := paths[v1Base+"/{name}"].(map[string]any)
		if _, hasPatch := itemOps["patch"]; !hasPatch {
			t.Errorf("%s/{name} is missing patch operation", v1Base)
		}

		// List path must advertise labelSelector and view (not fieldSelector).
		listGet := paths[v1Base].(map[string]any)["get"].(map[string]any)
		params := listGet["parameters"].([]any)
		var sawLabel, sawView bool
		for _, p := range params {
			pm := p.(map[string]any)
			switch pm["name"] {
			case "fieldSelector":
				t.Errorf("%s still advertises fieldSelector instead of labelSelector", v1Base)
			case "labelSelector":
				sawLabel = true
			case "view":
				sawView = true
			}
		}
		if !sawLabel || !sawView {
			t.Errorf("%s missing labelSelector (%v) or view (%v) query param", v1Base, sawLabel, sawView)
		}
	}

	// Ensure legacy /api/v1 paths and multi-cluster /clusters prefixes are absent.
	for pathStr, rawMethods := range paths {
		if strings.HasPrefix(pathStr, "/api/v1") {
			t.Errorf("OpenAPI path %q must not advertise removed legacy /api/v1 routes", pathStr)
		}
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

	// Verify /v1 single-cluster overview, inventory, STS, volumes, and meteringRecords.
	for _, p := range []string{
		"/healthz",
		"/readyz",
		"/v1/version",
		"/v1/kinds",
		"/v1/openapi.json",
		"/.well-known/jwks.json",
		"/v1/.well-known/jwks.json",
		"/v1/auth/verify",
		"/v1/apply",
		"/v1/overview",
		"/v1/workspaces/{workspace}/overview",
		"/v1/inventory",
		"/v1/sts/token",
		"/v1/iam:mintScopedToken",
		"/v1/metering",
		"/v1/workspaces/{workspace}/metering",
		"/v1/metering/records",
		"/v1/workspaces/{workspace}/meteringRecords",
		"/v1/volumes/{volume}/fs/{action}",
		"/v1/workspaces/{workspace}/volumes/{volume}/fs/{action}",
		"/v1/workspaces/{workspace}/devboxes/{name}",
		"/v1/workspaces/{workspace}/devboxes/{name}:{action}",
		"/v1/workspaces/{workspace}/devboxes/{name}/logs",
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

	invGet := paths["/v1/inventory"].(map[string]any)["get"].(map[string]any)
	invParams, _ := invGet["parameters"].([]any)
	var sawResourcePool, sawPool bool
	for _, p := range invParams {
		pm, _ := p.(map[string]any)
		switch pm["name"] {
		case "resourcePool":
			sawResourcePool = true
		case "pool":
			sawPool = true
		}
	}
	if !sawResourcePool || !sawPool {
		t.Errorf("/v1/inventory missing resourcePool (%v) or pool (%v) query param", sawResourcePool, sawPool)
	}

	principalProps := schemas["Principal"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"user", "keyID"} {
		if _, ok := principalProps[field]; !ok {
			t.Errorf("Principal schema missing %q property", field)
		}
	}

	// Verify InstanceType advertises unified physical ResourceSpec fields,
	// and Principal omits stale multi-cluster / RBAC properties.
	itProps := schemas["InstanceType"].(map[string]any)["properties"].(map[string]any)["spec"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"displayName", "rdma", "gpuMemoryGiB"} {
		if _, ok := itProps[field]; !ok {
			t.Errorf("InstanceType.spec missing %q in OpenAPI schema", field)
		}
	}
	for _, stale := range []string{"clusters", "groups", "workspaces", "workspaceRoles", "platformAdmin"} {
		if _, hasStale := principalProps[stale]; hasStale {
			t.Errorf("Principal schema must not advertise stale field %q", stale)
		}
	}

	mrProps := schemas["MeteringRecord"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"workloadName", "resourcePool", "billingMode", "queueClass", "actualProvisioning"} {
		if _, ok := mrProps[field]; !ok {
			t.Errorf("MeteringRecord missing %q property", field)
		}
	}
	if _, hasOld := mrProps["workloadUid"]; hasOld {
		t.Errorf("MeteringRecord must not advertise stale field workloadUid")
	}
	clusterProps := schemas["SystemOverview"].(map[string]any)["properties"].(map[string]any)["cluster"].(map[string]any)["properties"].(map[string]any)
	if _, hasCaps := clusterProps["enabledCapabilities"]; hasCaps {
		t.Errorf("SystemOverview.cluster must not advertise removed enabledCapabilities")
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

func TestCreateAndPatchSchemasOmitContextEnvelope(t *testing.T) {
	doc := Build()
	paths := doc["paths"].(map[string]any)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)

	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		entry, _ := schema.Lookup(k.Kind)
		v1Base := "/v1/" + k.Plural
		if k.Namespaced {
			v1Base = "/v1/workspaces/{workspace}/" + k.Plural
		}

		// POST collection must reference <Kind>CreateRequest.
		createSchemaRef := paths[v1Base].(map[string]any)["post"].(map[string]any)["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["$ref"]
		wantCreateRef := "#/components/schemas/" + k.Kind + "CreateRequest"
		if createSchemaRef != wantCreateRef {
			t.Fatalf("%s POST requestBody schema = %v, want %s", k.Kind, createSchemaRef, wantCreateRef)
		}
		createSchema, ok := schemas[k.Kind+"CreateRequest"].(map[string]any)
		if !ok {
			t.Fatalf("%sCreateRequest schema missing", k.Kind)
		}
		createProps := createSchema["properties"].(map[string]any)
		if _, hasName := createProps["name"]; !hasName {
			t.Errorf("%sCreateRequest missing name property", k.Kind)
		}
		forbiddenCreate := []string{"metadata", "apiVersion"}
		if _, hasSpecKind := entry.Spec["kind"]; !hasSpecKind {
			forbiddenCreate = append(forbiddenCreate, "kind")
		}
		if k.Namespaced || entry.Spec["namespace"].Type == "" {
			forbiddenCreate = append(forbiddenCreate, "namespace")
		}
		for _, forbidden := range forbiddenCreate {
			if _, has := createProps[forbidden]; has {
				t.Errorf("%sCreateRequest properties must not contain %q", k.Kind, forbidden)
			}
		}
		createEx, _ := createSchema["example"].(map[string]any)
		if createEx == nil || createEx["name"] == "" {
			t.Errorf("%sCreateRequest example missing name: %+v", k.Kind, createSchema["example"])
		}
		for _, forbidden := range forbiddenCreate {
			if _, has := createEx[forbidden]; has {
				t.Errorf("%sCreateRequest example must not contain %q: %+v", k.Kind, forbidden, createEx)
			}
		}
		if k.Namespaced {
			if _, hasWS := createProps["workspace"]; hasWS {
				t.Errorf("%sCreateRequest properties must not contain context-bound workspace", k.Kind)
			}
			if _, hasWS := createEx["workspace"]; hasWS {
				t.Errorf("%sCreateRequest example must not contain context-bound workspace: %+v", k.Kind, createEx)
			}
			if reqList, _ := createSchema["required"].([]string); len(reqList) > 0 {
				for _, rf := range reqList {
					if rf == "workspace" {
						t.Errorf("%sCreateRequest required list must not include workspace", k.Kind)
					}
				}
			}
		}

		// PATCH item must reference <Kind>PatchRequest.
		patchSchemaRef := paths[v1Base+"/{name}"].(map[string]any)["patch"].(map[string]any)["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["$ref"]
		wantPatchRef := "#/components/schemas/" + k.Kind + "PatchRequest"
		if patchSchemaRef != wantPatchRef {
			t.Fatalf("%s PATCH requestBody schema = %v, want %s", k.Kind, patchSchemaRef, wantPatchRef)
		}
		patchSchema, ok := schemas[k.Kind+"PatchRequest"].(map[string]any)
		if !ok {
			t.Fatalf("%sPatchRequest schema missing", k.Kind)
		}
		patchProps := patchSchema["properties"].(map[string]any)
		if metaObj, hasMeta := patchProps["metadata"].(map[string]any); hasMeta {
			metaProps := metaObj["properties"].(map[string]any)
			for _, forbidden := range []string{"name", "namespace"} {
				if _, has := metaProps[forbidden]; has {
					t.Errorf("%sPatchRequest.metadata must not allow %q", k.Kind, forbidden)
				}
			}
		}
		if k.Namespaced {
			patchSpecProps := patchProps["spec"].(map[string]any)["properties"].(map[string]any)
			if _, hasWS := patchSpecProps["workspace"]; hasWS {
				t.Errorf("%sPatchRequest.spec must not expose workspace", k.Kind)
			}
		}
		patchEx, _ := patchSchema["example"].(map[string]any)
		if _, hasMeta := patchEx["metadata"]; hasMeta {
			t.Errorf("%sPatchRequest example must not include metadata: %+v", k.Kind, patchEx)
		}
		if exSpec, _ := patchEx["spec"].(map[string]any); k.Namespaced && exSpec != nil {
			if _, hasWS := exSpec["workspace"]; hasWS {
				t.Errorf("%sPatchRequest.example.spec must not include workspace: %+v", k.Kind, patchEx)
			}
		}
	}
}
