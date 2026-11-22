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

package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/hub/server"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

func TestDecodeObjectLiftsTopLevelNameWithSpec(t *testing.T) {
	k, err := kinds.LookupKind("devbox")
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"name":"my-box","spec":{"workspace":"team-a","image":"ubuntu","resourcePool":"gpu","instanceType":"a100-1"}}`)
	obj, err := decodeObject(raw, &k, "")
	if err != nil {
		t.Fatalf("decodeObject failed: %v", err)
	}
	if obj.GetName() != "my-box" {
		t.Errorf("name = %q, want my-box", obj.GetName())
	}
	if _, stray := obj.Object["name"]; stray {
		t.Error("top-level stray 'name' field was not stripped from object")
	}
	if obj.GetKind() != "DevBox" {
		t.Errorf("kind = %q, want DevBox", obj.GetKind())
	}
}

func TestActionPatchRolloutIncludesStrategyAndCanary(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/inferservices/svc:rollout",
		strings.NewReader(`{"image":"vllm:v2","strategy":"Canary","canaryTrafficPercent":25}`))
	patchBytes, err := actionPatch(req, "rollout")
	if err != nil {
		t.Fatalf("actionPatch failed: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(patchBytes, &got); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}
	spec := got["spec"].(map[string]any)
	if spec["image"] != "vllm:v2" {
		t.Errorf("spec.image = %v, want vllm:v2", spec["image"])
	}
	rollout, ok := spec["rollout"].(map[string]any)
	if !ok {
		t.Fatalf("spec.rollout missing: %+v", spec)
	}
	if rollout["strategy"] != "Canary" {
		t.Errorf("spec.rollout.strategy = %v, want Canary", rollout["strategy"])
	}
	if rollout["canaryTrafficPercent"] != float64(25) {
		t.Errorf("spec.rollout.canaryTrafficPercent = %v, want 25", rollout["canaryTrafficPercent"])
	}
}

func TestActionPatchResizeSupportsOptionalResourcePool(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/devboxes/box:resize",
		strings.NewReader(`{"instanceType":"cpu-2c4g","resourcePool":"cpu-aux"}`))
	patchBytes, err := actionPatch(req, "resize")
	if err != nil {
		t.Fatalf("actionPatch failed: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(patchBytes, &got); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}
	spec := got["spec"].(map[string]any)
	if spec["instanceType"] != "cpu-2c4g" {
		t.Errorf("spec.instanceType = %v, want cpu-2c4g", spec["instanceType"])
	}
	if spec["resourcePool"] != "cpu-aux" {
		t.Errorf("spec.resourcePool = %v, want cpu-aux", spec["resourcePool"])
	}

	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/devboxes/box:resize",
		strings.NewReader(`{"instanceType":"gpu-h800-1x"}`))
	patchBytes2, err := actionPatch(req2, "resize")
	if err != nil {
		t.Fatalf("actionPatch without pool failed: %v", err)
	}
	var got2 map[string]any
	if err := json.Unmarshal(patchBytes2, &got2); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}
	spec2 := got2["spec"].(map[string]any)
	if _, hasPool := spec2["resourcePool"]; hasPool {
		t.Errorf("spec.resourcePool should be omitted when not supplied, got %v", spec2["resourcePool"])
	}
}

func TestClusterImageMatchesScope(t *testing.T) {
	scoped := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"scopes": []any{"devbox", "train"}},
	}}
	unscoped := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{},
	}}
	if !clusterImageMatchesScope(scoped, "devbox") {
		t.Error("expected scoped image to match devbox")
	}
	if !clusterImageMatchesScope(scoped, "DEVBOX") {
		t.Error("expected case-insensitive scope match")
	}
	if clusterImageMatchesScope(scoped, "infer") {
		t.Error("expected scoped image not to match infer")
	}
	if !clusterImageMatchesScope(unscoped, "infer") {
		t.Error("expected empty scopes image to match any scope")
	}
}

func TestResolveCallQueryParamFallback(t *testing.T) {
	h := newStandaloneTestHub(t, "http://127.0.0.1:6443")
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/devboxes?cluster=gpu-bj-1&workspace=team-alpha", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+testSecret)
	c, err := h.resolveCall(req)
	if err != nil {
		t.Fatalf("resolveCall failed: %v", err)
	}
	if c.cluster != "gpu-bj-1" {
		t.Errorf("cluster = %q, want gpu-bj-1", c.cluster)
	}
	if c.workspace != "team-alpha" {
		t.Errorf("workspace = %q, want team-alpha", c.workspace)
	}

	// Headers take precedence over query parameters.
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/devboxes?cluster=other&workspace=team-alpha", http.NoBody)
	req2.Header.Set("Authorization", "Bearer "+testSecret)
	req2.Header.Set(api.HeaderCluster, "gpu-bj-1")
	req2.Header.Set(api.HeaderWorkspace, "team-beta")
	c2, err := h.resolveCall(req2)
	if err != nil {
		t.Fatalf("resolveCall with headers failed: %v", err)
	}
	if c2.cluster != "gpu-bj-1" || c2.workspace != "team-beta" {
		t.Errorf("header precedence broken: got cluster=%q workspace=%q", c2.cluster, c2.workspace)
	}

	k, _ := kinds.LookupKind("devbox")
	if ns := namespaceFor(&k, &call{principal: &identity.Principal{}}, req); ns != "team-alpha" {
		t.Errorf("namespaceFor query fallback = %q, want team-alpha", ns)
	}
}

func TestV1JWKSAndMintScopedTokenAliases(t *testing.T) {
	h := newStandaloneTestHub(t, "http://127.0.0.1:6443")
	handler := server.New(h.Routes(), h.log).Handler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/.well-known/jwks.json", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/.well-known/jwks.json = %d, body=%s", rec.Code, rec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/iam:mintScopedToken",
		strings.NewReader(`{"cluster":"gpu-bj-1","workspace":"team-a","scope":"file:read"}`))
	req2.Header.Set("Authorization", "Bearer "+testSecret)
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST /v1/iam:mintScopedToken = %d, body=%s", rec2.Code, rec2.Body.String())
	}
	var tok map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &tok); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if tok["access_token"] == "" || tok["access_token"] == nil {
		t.Errorf("expected non-empty access_token in response: %+v", tok)
	}
}
