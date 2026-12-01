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
)

func TestStaticDomainOpenAPIContract(t *testing.T) {
	doc := Build()
	paths := doc["paths"].(map[string]any)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)

	// The documented surface is exactly the typed domain API plus the small
	// platform metadata surface.
	for _, p := range []string{
		"/v1/version",
		"/v1/whoami",
		"/v1/auth/verify",
		"/v1/sts/token",
		"/v1/openapi.json",
		"/v1/overview",
		"/v1/namespaces/{namespace}/overview",
		"/v1/workspaces",
		"/v1/namespaces/{namespace}/devboxes",
		"/v1/namespaces/{namespace}/devboxes/{name}",
		"/v1/namespaces/{namespace}/devboxes/{name}/commits",
		"/v1/namespaces/{namespace}/devboxes/{name}/commits/{commit}",
		"/v1/namespaces/{namespace}/models",
		"/v1/namespaces/{namespace}/traintaskgroups/{name}:diagnose",
		"/v1/namespaces/{namespace}/benchmarks/{name}:logs",
	} {
		if _, ok := paths[p]; !ok {
			t.Fatalf("missing domain path %q", p)
		}
	}

	// No raw passthrough, dynamic catalog, generic collection, or apply route
	// may ever appear in the contract.
	for _, p := range []string{"/v1/kinds", "/v1/schema", "/v1/apply", "/v1/raw"} {
		if _, ok := paths[p]; ok {
			t.Fatalf("primitive path %q must not be documented", p)
		}
	}
	for p := range paths {
		if strings.HasPrefix(p, "/v1/raw/") || strings.Contains(p, "/apply") {
			t.Fatalf("primitive path %q must not be documented", p)
		}
	}
	for _, generic := range []string{"/v1/devboxes", "/v1/namespaces/{namespace}/devboxes/{name}/suspend"} {
		if _, ok := paths[generic]; ok {
			t.Fatalf("generic primitive path %q must not be documented", generic)
		}
	}

	for _, name := range []string{
		"Error",
		"ExecRequest",
		"STSTokenRequest",
		"DevBoxCreateRequest",
		"ModelRegisterRequest",
		"TrainTaskTrialView",
		"DiagnoseResponse",
	} {
		if _, ok := schemas[name]; !ok {
			t.Fatalf("missing schema %q", name)
		}
	}
	if _, ok := schemas["RawAdmin"]; ok {
		t.Fatal("RawAdmin schema must not be documented")
	}

	tags := doc["tags"].([]map[string]any)
	var tagNames []string
	for _, tg := range tags {
		tagNames = append(tagNames, tg["name"].(string))
	}
	joined := strings.Join(tagNames, ",")
	for _, want := range []string{"DevBoxes", "Models", "TrainTaskGroups", "Benchmarks", "InferenceServices"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing domain tag %q in %v", want, tagNames)
		}
	}
	groups := doc["x-tagGroups"].([]map[string]any)
	if len(groups) == 0 || groups[0]["name"] != "Platform" {
		t.Fatalf("missing Platform tag group: %+v", groups)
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
	info := doc["info"].(map[string]any)
	if !strings.Contains(info["title"].(string), "Domain API") {
		t.Fatalf("unexpected OpenAPI title: %v", info["title"])
	}
}

// TestRolloutResponseReferencesInferenceView guards a copy/paste regression:
// the rollout endpoint documented a VolumeView response instead of the
// InferenceView it actually returns.
func TestRolloutResponseReferencesInferenceView(t *testing.T) {
	doc := Build()
	paths := doc["paths"].(map[string]any)
	item, ok := paths["/v1/namespaces/{namespace}/inferenceservices/{name}:rollout"].(map[string]any)
	if !ok {
		t.Fatal("rollout path missing")
	}
	post, _ := item["post"].(map[string]any)
	responses, _ := post["responses"].(map[string]any)
	ok200, _ := responses["200"].(map[string]any)
	raw, err := json.Marshal(ok200)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "#/components/schemas/InferenceView") {
		t.Fatalf("rollout 200 response must reference InferenceView, got %s", raw)
	}
	if strings.Contains(string(raw), "VolumeView") {
		t.Fatalf("rollout 200 response must not reference VolumeView, got %s", raw)
	}
}
