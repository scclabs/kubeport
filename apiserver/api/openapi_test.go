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

	// Management, auth, catalog, metering, troubleshooting, aggregated CRDs, and raw k8s proxy.
	for _, p := range []string{
		"/.well-known/jwks.json",
		"/v1/.well-known/jwks.json",
		"/v1/version",
		"/v1/capabilities",
		"/v1/whoami",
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
		"/v1/images/public",
		"/v1/namespaces/{namespace}/image-quota",
		"/v1/namespaces/{namespace}/image-repositories",
		"/v1/namespaces/{namespace}/image-repositories/{repository}/artifacts",
		"/v1/namespaces/{namespace}/image-repositories/{repository}/artifacts/{reference}",
		"/v1/namespaces/{namespace}/image-robots",
		"/v1/namespaces/{namespace}/image-robots/{robotId}",
		"/v1/namespaces/{namespace}/volumes:file-session",
		"/v1/namespaces/{namespace}/persistentvolumeclaims",
		"/v1/namespaces/{namespace}/persistentvolumeclaims/{name}",
		"/v1/namespaces/{namespace}/persistentvolumeclaims/{name}:diagnose",
		"/v1/persistentvolumeclaims",
		"/v1/workspaces",
		"/v1/workspaces/{name}",
		"/v1/clusterdatasets",
		"/v1/clusterdatasets/{name}",
		"/v1/devboxes",
		"/v1/namespaces/{namespace}/devboxes",
		"/v1/namespaces/{namespace}/devboxes/{name}",
		"/v1/namespaces/{namespace}/devboxes/{name}/status",
		"/v1/namespaces/{namespace}/devboxes/{name}:diagnose",
		"/v1/namespaces/{namespace}/devboxes/{name}:logs",
		"/v1/namespaces/{namespace}/devboxes/{name}:exec",
		"/v1/namespaces/{namespace}/egressproxies",
		"/v1/namespaces/{namespace}/egressproxies/{name}/status",
		"/v1/namespaces/{namespace}/httpaccesspolicies",
		"/v1/namespaces/{namespace}/traintasks/{name}:diagnose",
		"/v1/namespaces/{namespace}/traintasks/{name}:logs",
		"/v1/namespaces/{namespace}/inferencedeployments/{name}:exec",
		"/v1/clustermodels",
		"/v1/namespaces/{namespace}/resourceusages",
		"/v1/namespaces/{namespace}/resourceusagesummaries",
		"/v1/k8s/{path}",
	} {
		if _, ok := paths[p]; !ok {
			t.Fatalf("missing gateway path %q", p)
		}
	}

	// Retired legacy primitive, metering OLAP, and translated DTO routes must never appear.
	for _, removed := range []string{
		"/v1/kinds", "/v1/schema", "/v1/apply", "/v1/raw",
		"/v1/namespaces/{namespace}/volumes",
		"/v1/namespaces/{namespace}/volumes/{name}:diagnose",
		"/v1/namespaces/{namespace}/usage",
		"/v1/instancetypes/{name}/status",
		"/v1/devboxtemplates/{name}/status",
		"/v1/namespaces/{namespace}/httpaccesspolicies/{name}/status",
		"/v1/namespaces/{namespace}/sshreferencegrants/{name}/status",
	} {
		if _, ok := paths[removed]; ok {
			t.Fatalf("removed path %q must not be documented", removed)
		}
	}

	// Images routes return 503 when Harbor is unconfigured (never 501).
	imgPubOp := paths["/v1/images/public"].(map[string]any)["get"].(map[string]any)
	imgResps := imgPubOp["responses"].(map[string]any)
	if _, ok := imgResps["503"]; !ok {
		t.Fatal("/v1/images/public must document 503 CAPABILITY_DISABLED")
	}
	if _, ok := imgResps["501"]; ok {
		t.Fatal("/v1/images/public must not document 501")
	}

	// ExecRequest must document timeoutSeconds.
	execProps := schemas["ExecRequest"].(map[string]any)["properties"].(map[string]any)
	if _, ok := execProps["timeoutSeconds"]; !ok {
		t.Fatal("ExecRequest schema missing timeoutSeconds")
	}

	// Retired kpctl binary must never appear in OpenAPI metadata.
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal OpenAPI: %v", err)
	}
	if strings.Contains(string(rawDoc), "kpctl") {
		t.Fatal("OpenAPI document must not reference retired kpctl CLI")
	}

	// Inference subchart CRDs must expose x-feature: "inferences" on their OpenAPI tags.
	allTags, _ := doc["tags"].([]map[string]any)
	foundInferFeature := false
	for _, tg := range allTags {
		if tg["name"] == "InferenceDeployment" && tg["x-feature"] == "inferences" {
			foundInferFeature = true
			break
		}
	}
	if !foundInferFeature {
		t.Fatal("expected InferenceDeployment OpenAPI tag to carry x-feature=inferences")
	}

	// ServeJSONWithETag must support weak ETags, lists, "*", and override Cache-Control.
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/openapi.json", http.NoBody)
	req.Header.Set("If-None-Match", `W/"abc123", "other"`)
	ServeJSONWithETag(rec, req, []byte(`{}`), `"abc123"`)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("weak ETag list status = %d, want 304", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "must-revalidate") {
		t.Fatalf("expected revalidatable Cache-Control header, got %q", cc)
	}

	// Metering CRDs must remain strictly read-only.
	usageCol := paths["/v1/namespaces/{namespace}/resourceusages"].(map[string]any)
	if _, hasPost := usageCol["post"]; hasPost {
		t.Fatal("metering resourceusages must remain read-only (no POST)")
	}
	usageItem := paths["/v1/namespaces/{namespace}/resourceusages/{name}"].(map[string]any)
	for _, method := range []string{"put", "patch", "delete"} {
		if _, exists := usageItem[method]; exists {
			t.Fatalf("metering resourceusages/{name} must remain read-only (no %s)", method)
		}
	}

	// InstanceTypes keeps GET catalog view + admin CRD writes.
	itCol := paths["/v1/instancetypes"].(map[string]any)
	if _, hasGet := itCol["get"]; !hasGet {
		t.Fatal("/v1/instancetypes missing GET")
	}
	if _, hasPost := itCol["post"]; !hasPost {
		t.Fatal("/v1/instancetypes missing POST for cluster-admin CRD creation")
	}

	// Verify unique operationIds across every path/method.
	seenOpIDs := map[string]string{}
	for path, rawItem := range paths {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		for method, rawOp := range item {
			op, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			opID, _ := op["operationId"].(string)
			if opID == "" {
				t.Fatalf("missing operationId on %s %s", method, path)
			}
			if prev, dup := seenOpIDs[opID]; dup {
				t.Fatalf("duplicate operationId %q on %s %s (previously %s)", opID, method, path, prev)
			}
			seenOpIDs[opID] = method + " " + path
		}
	}

	for _, name := range []string{
		"Error",
		"ExecRequest",
		"STSTokenRequest",
		"CapabilitiesResponse",
		"InstanceTypeView",
		"InstanceType",
		"InstanceTypeList",
		"StorageClassView",
		"FileSessionResponse",
		"DiagnoseResponse",
		"ObjectMeta",
		"ListMeta",
		"StatusResponse",
		"JSONPatchOp",
		"PersistentVolumeClaim",
		"PersistentVolumeClaimList",
		"DevBox",
		"DevBoxList",
		"EgressProxy",
		"EgressProxyList",
		"HTTPAccessPolicy",
		"HTTPAccessPolicyList",
		"InferenceDeployment",
		"InferenceRoute",
		"ClusterInferenceFlavor",
		"TrainTask",
		"Workspace",
		"ClusterDataset",
	} {
		if _, ok := schemas[name]; !ok {
			t.Fatalf("missing schema %q", name)
		}
	}

	if _, ok := schemas["UsageQueryResponse"]; ok {
		t.Fatal("retired UsageQueryResponse schema must not be registered")
	}

	tags := doc["tags"].([]map[string]any)
	var tagNames []string
	for _, tg := range tags {
		tagNames = append(tagNames, tg["name"].(string))
	}
	joined := strings.Join(tagNames, ",")
	for _, want := range []string{"Capabilities", "InstanceTypes", "StorageClasses", "Troubleshooting", "DevBox", "InferenceDeployment", "Workspace", "PersistentVolumeClaim", "ResourceUsageSummary", "KubernetesProxy"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing gateway tag %q in %v", want, tagNames)
		}
	}
	groups := doc["x-tagGroups"].([]map[string]any)
	wantGroups := []string{"Platform & Auth", "Compute", "Storage & Data", "Artifacts & Models", "Networking", "Metering", "Operations"}
	if len(groups) != len(wantGroups) {
		t.Fatalf("got %d x-tagGroups (%+v), want %d (%v)", len(groups), groups, len(wantGroups), wantGroups)
	}
	for i, want := range wantGroups {
		if groups[i]["name"] != want {
			t.Fatalf("x-tagGroups[%d] = %v, want %q", i, groups[i]["name"], want)
		}
		if zh, _ := groups[i]["x-label-zh"].(string); zh == "" {
			t.Fatalf("x-tagGroups[%d] (%s) missing x-label-zh", i, want)
		}
	}
}

func TestBuildFilteredRespectsInstalledCRDs(t *testing.T) {
	doc := BuildFiltered(map[string]bool{
		"devbox.scclabs.dev/devboxes": true,
	})
	paths := doc["paths"].(map[string]any)
	if _, ok := paths["/v1/namespaces/{namespace}/devboxes"]; !ok {
		t.Fatal("installed DevBox path missing")
	}
	if _, ok := paths["/v1/namespaces/{namespace}/persistentvolumeclaims"]; !ok {
		t.Fatal("core PersistentVolumeClaim path must always be included")
	}
	if _, ok := paths["/v1/namespaces/{namespace}/inferencedeployments"]; ok {
		t.Fatal("uninstalled InferenceDeployment path should be excluded when installed filter is set")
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
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("GET /v1/openapi.json missing ETag header")
	}
	req304 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/openapi.json", http.NoBody)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	Handler()(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("conditional GET status = %d, want 304", rec304.Code)
	}
	if rec304.Body.Len() != 0 {
		t.Fatalf("304 response must have empty body, got %d bytes", rec304.Body.Len())
	}
}
