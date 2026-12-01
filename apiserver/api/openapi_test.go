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

func TestStaticGatewayOpenAPIContract(t *testing.T) {
	doc := Build()
	paths := doc["paths"].(map[string]any)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)

	// Management, auth, catalog, metering, troubleshooting, and whitelisted k8s proxy.
	for _, p := range []string{
		"/v1/version",
		"/v1/capabilities",
		"/v1/whoami",
		"/v1/auth/verify",
		"/v1/sts/token",
		"/v1/openapi.json",
		"/v1/overview",
		"/v1/namespaces/{namespace}/overview",
		"/v1/instancetypes",
		"/v1/instancetypes/{name}",
		"/v1/namespaces/{namespace}/instancetypes",
		"/v1/namespaces/{namespace}/instancetypes/{name}",
		"/v1/storageclasses",
		"/v1/storageclasses/{name}",
		"/v1/namespaces/{namespace}/storageclasses",
		"/v1/namespaces/{namespace}/storageclasses/{name}",
		"/v1/namespaces/{namespace}/usage",
		"/v1/namespaces/{namespace}/volumes:file-session",
		"/v1/namespaces/{namespace}/volumes/{name}:diagnose",
		"/v1/namespaces/{namespace}/devboxes/{name}:diagnose",
		"/v1/namespaces/{namespace}/traintaskgroups/{name}:diagnose",
		"/v1/namespaces/{namespace}/benchmarks/{name}:logs",
		"/v1/namespaces/{namespace}/inferenceservices/{name}:exec",
		"/v1/k8s/{path}",
	} {
		if _, ok := paths[p]; !ok {
			t.Fatalf("missing gateway path %q", p)
		}
	}

	// Retired domain CRUD and legacy primitive routes must never appear.
	for _, removed := range []string{
		"/v1/kinds", "/v1/schema", "/v1/apply", "/v1/raw",
		"/v1/workspaces", "/v1/workspaces/{name}",
		"/v1/namespaces/{namespace}/volumes",
		"/v1/namespaces/{namespace}/devboxes",
		"/v1/namespaces/{namespace}/imagebuilds",
		"/v1/namespaces/{namespace}/models",
		"/v1/namespaces/{namespace}/traintasks",
		"/v1/namespaces/{namespace}/inferenceservices",
	} {
		if _, ok := paths[removed]; ok {
			t.Fatalf("removed path %q must not be documented", removed)
		}
	}

	for _, name := range []string{
		"Error",
		"ExecRequest",
		"STSTokenRequest",
		"CapabilitiesResponse",
		"InstanceTypeView",
		"StorageClassView",
		"FileSessionResponse",
		"UsageQueryResponse",
		"DiagnoseResponse",
	} {
		if _, ok := schemas[name]; !ok {
			t.Fatalf("missing schema %q", name)
		}
	}

	tags := doc["tags"].([]map[string]any)
	var tagNames []string
	for _, tg := range tags {
		tagNames = append(tagNames, tg["name"].(string))
	}
	joined := strings.Join(tagNames, ",")
	for _, want := range []string{"Capabilities", "InstanceTypes", "StorageClasses", "Usage", "Troubleshooting", "KubernetesProxy"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing gateway tag %q in %v", want, tagNames)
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
	if !strings.Contains(info["title"].(string), "kubeport") {
		t.Fatalf("unexpected OpenAPI title: %v", info["title"])
	}
}
