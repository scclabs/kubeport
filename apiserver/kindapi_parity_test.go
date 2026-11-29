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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/server"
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
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/inferservices/svc:rollout",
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

func TestActionPatchResizeIsNotAPatchForNonDevBox(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/trainjobs/job-1:resize",
		strings.NewReader(`{"instanceType":"cpu-2c4g"}`))
	if _, err := actionPatch(req, "resize"); err == nil {
		t.Fatal("expected NOT_A_PATCH error when :resize reaches actionPatch directly")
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
	s := newStandaloneTestServer(t, "http://127.0.0.1:6443")
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/devboxes?cluster=gpu-bj-1&workspace=team-alpha", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+testSecret)
	c, err := s.resolveCall(req)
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
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/devboxes?cluster=other&workspace=team-alpha", http.NoBody)
	req2.Header.Set("Authorization", "Bearer "+testSecret)
	req2.Header.Set(api.HeaderCluster, "gpu-bj-1")
	req2.Header.Set(api.HeaderWorkspace, "team-beta")
	c2, err := s.resolveCall(req2)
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
	s := newStandaloneTestServer(t, "http://127.0.0.1:6443")
	handler := server.New(s.Routes(), s.log).Handler()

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

func TestResolveCommitTargetAndActionGuard(t *testing.T) {
	cases := []struct {
		name string
		req  commitImageRequest
		want string
	}{
		{name: "explicit targetImage", req: commitImageRequest{TargetImage: "cr.internal/team/app:v2"}, want: "cr.internal/team/app:v2"},
		{name: "repository and tags", req: commitImageRequest{Repository: "qwen3-train", Tags: []string{"v1.0"}}, want: "qwen3-train:v1.0"},
		{name: "repository and tag", req: commitImageRequest{Repository: "cr.internal:5000/team/app", Tag: "v3"}, want: "cr.internal:5000/team/app:v3"},
		{name: "repository with embedded tag", req: commitImageRequest{Repository: "cr.internal:5000/team/app:v4"}, want: "cr.internal:5000/team/app:v4"},
		{name: "repository default tag", req: commitImageRequest{Repository: "team/app"}, want: "team/app:latest"},
		{name: "empty", req: commitImageRequest{}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveCommitTarget(&tc.req); got != tc.want {
				t.Fatalf("resolveCommitTarget = %q, want %q", got, tc.want)
			}
		})
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/trainjobs/job:commitImage", strings.NewReader(`{}`))
	if _, err := actionPatch(req, "commitImage"); err == nil {
		t.Fatal("expected NOT_A_PATCH error when :commitImage reaches actionPatch for non-DevBox")
	}
}

func TestActionPatchEnableDisable(t *testing.T) {
	for _, tc := range []struct {
		action string
		want   bool
	}{
		{action: "enable", want: false},
		{action: "disable", want: true},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/networkaccesspolicies/p1:"+tc.action, http.NoBody)
		patchBytes, err := actionPatch(req, tc.action)
		if err != nil {
			t.Fatalf("actionPatch(%s) failed: %v", tc.action, err)
		}
		var got map[string]any
		if err := json.Unmarshal(patchBytes, &got); err != nil {
			t.Fatalf("unmarshal patch: %v", err)
		}
		spec, _ := got["spec"].(map[string]any)
		if spec["disabled"] != tc.want {
			t.Errorf("action %s spec.disabled = %v, want %v", tc.action, spec["disabled"], tc.want)
		}
	}

	// :start must clear AnnotationSuspendReason just like :resume/:unsuspend/:unfreeze.
	reqStart := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/devboxes/box-1:start", http.NoBody)
	startPatch, err := actionPatchForKind(reqStart, "DevBox", "start")
	if err != nil {
		t.Fatalf("actionPatchForKind(start) failed: %v", err)
	}
	if !strings.Contains(string(startPatch), `"kubeport.scclabs.dev/suspend-reason":null`) {
		t.Fatalf(":start patch missing suspend-reason clear: %s", startPatch)
	}

	// InferService must reject invalid :stop/:start actions.
	reqStop := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/inferservices/svc:stop", http.NoBody)
	if _, err := actionPatchForKind(reqStop, "InferService", "stop"); err == nil {
		t.Fatal("expected error for :stop on InferService")
	}
}

func TestDevBoxCommitImageCreatesSnapshotBuild(t *testing.T) {
	var createdBuild map[string]any
	kube := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveWorkspaceGet(w, r, nil) {
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box-1":
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a"},"spec":{"workspace":"team-a","image":"harbor.internal/public/pytorch:2.5"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
		case r.Method == http.MethodPost && r.URL.Path == "/apis/image.scclabs.dev/v1alpha1/namespaces/team-a/imagebuilds":
			if err := json.NewDecoder(r.Body).Decode(&createdBuild); err != nil {
				t.Errorf("decode imagebuild: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(createdBuild)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
		}
	}))
	defer kube.Close()

	s := newStandaloneTestServer(t, kube.URL)
	handler := server.New(s.Routes(), s.log).Handler()

	// Commit succeeds via /v1/workspaces/{ws}/devboxes/{box}:commitImage.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/devboxes/box-1:commitImage",
		strings.NewReader(`{"repository":"harbor.internal/team-a/qwen3-train","tags":["v1.0"]}`))
	req.Header.Set("Authorization", "Bearer "+testSecret)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST :commitImage = %d, body=%s", rec.Code, rec.Body.String())
	}
	spec, _ := createdBuild["spec"].(map[string]any)
	if spec["mode"] != "Snapshot" || spec["sourceRef"] != "box-1" || spec["workspace"] != "team-a" {
		t.Fatalf("unexpected ImageBuild spec: %+v", spec)
	}
	if spec["targetImage"] != "harbor.internal/team-a/qwen3-train:v1.0" {
		t.Fatalf("targetImage = %v", spec["targetImage"])
	}
	if spec["baseImage"] != "harbor.internal/public/pytorch:2.5" {
		t.Fatalf("baseImage should default from DevBox spec.image, got %v", spec["baseImage"])
	}

	// Missing DevBox returns 404.
	req404 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/devboxes/missing:commitImage",
		strings.NewReader(`{"targetImage":"harbor.internal/team-a/app:v1"}`))
	req404.Header.Set("Authorization", "Bearer "+testSecret)
	rec404 := httptest.NewRecorder()
	handler.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("missing devbox :commitImage = %d, want 404, body=%s", rec404.Code, rec404.Body.String())
	}
}

func TestDevBoxDirectCreateResizeAndQueueValidation(t *testing.T) {
	var created map[string]any
	var patchBody map[string]any
	kube := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/workspaces/team-a" {
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Workspace","metadata":{"name":"team-a"}}`))
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes":
			if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
				t.Errorf("decode created devbox: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(created)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/zero-box":
			if err := json.NewDecoder(r.Body).Decode(&patchBody); err != nil {
				t.Errorf("decode resize patch: %v", err)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"zero-box","namespace":"team-a"},"spec":{"workspace":"team-a","instanceType":"gpu-h800-1x"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/zero-box":
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"zero-box","namespace":"team-a"},"status":{"activeImage":"harbor.internal/public/pytorch:2.5"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/apis/image.scclabs.dev/v1alpha1/namespaces/team-a/imagebuilds":
			var ib map[string]any
			_ = json.NewDecoder(r.Body).Decode(&ib)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(ib)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer kube.Close()

	s := newStandaloneTestServer(t, kube.URL)
	handler := server.New(s.Routes(), s.log).Handler()

	// 1. Zero-arg DevBox create passes through cleanly and fills spec.workspace.
	reqCreate := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/devboxes",
		strings.NewReader(`{"name":"zero-box"}`))
	reqCreate.Header.Set("Authorization", "Bearer "+testSecret)
	reqCreate.Header.Set("Content-Type", "application/json")
	recCreate := httptest.NewRecorder()
	handler.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("POST devbox = %d, body=%s", recCreate.Code, recCreate.Body.String())
	}
	spec, _ := created["spec"].(map[string]any)
	if spec["workspace"] != "team-a" {
		t.Fatalf("expected spec.workspace=team-a, got %+v", spec)
	}

	// 2. Spot queue is rejected at create.
	reqSpot := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/devboxes",
		strings.NewReader(`{"name":"spot-box","queue":"spot"}`))
	reqSpot.Header.Set("Authorization", "Bearer "+testSecret)
	reqSpot.Header.Set("Content-Type", "application/json")
	recSpot := httptest.NewRecorder()
	handler.ServeHTTP(recSpot, reqSpot)
	if recSpot.Code != http.StatusBadRequest {
		t.Fatalf("POST devbox with queue=spot = %d, want 400", recSpot.Code)
	}

	// 3. :resize without resourcePool emits spec.resourcePool=null to clear prior pool pin.
	reqResize := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/devboxes/zero-box:resize",
		strings.NewReader(`{"instanceType":"gpu-h800-1x"}`))
	reqResize.Header.Set("Authorization", "Bearer "+testSecret)
	reqResize.Header.Set("Content-Type", "application/json")
	recResize := httptest.NewRecorder()
	handler.ServeHTTP(recResize, reqResize)
	if recResize.Code != http.StatusOK {
		t.Fatalf("POST :resize = %d, body=%s", recResize.Code, recResize.Body.String())
	}
	patchSpec, _ := patchBody["spec"].(map[string]any)
	if patchSpec["instanceType"] != "gpu-h800-1x" {
		t.Fatalf("patch spec.instanceType = %v, want gpu-h800-1x", patchSpec["instanceType"])
	}
	if val, exists := patchSpec["resourcePool"]; !exists || val != nil {
		t.Fatalf("expected patch spec.resourcePool=nil when omitted, got exists=%v val=%v", exists, val)
	}

	// 4. :commitImage falls back to status.activeImage when spec.image is empty.
	reqCommit := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/devboxes/zero-box:commitImage",
		strings.NewReader(`{"targetImage":"harbor.internal/team-a/zero:v1"}`))
	reqCommit.Header.Set("Authorization", "Bearer "+testSecret)
	reqCommit.Header.Set("Content-Type", "application/json")
	recCommit := httptest.NewRecorder()
	handler.ServeHTTP(recCommit, reqCommit)
	if recCommit.Code != http.StatusCreated {
		t.Fatalf("POST :commitImage = %d, body=%s", recCommit.Code, recCommit.Body.String())
	}
	var ibResp map[string]any
	_ = json.Unmarshal(recCommit.Body.Bytes(), &ibResp)
	ibSpec, _ := ibResp["spec"].(map[string]any)
	if ibSpec["baseImage"] != "harbor.internal/public/pytorch:2.5" {
		t.Fatalf("expected commitImage to inherit status.activeImage, got %v", ibSpec["baseImage"])
	}
}

func TestCreateFlatBodyStripsNamespaceAndFillsWorkspace(t *testing.T) {
	var created map[string]any
	kube := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/workspaces/team-a" {
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Workspace","metadata":{"name":"team-a"}}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/apis/train.scclabs.dev/v1alpha1/namespaces/team-a/trainjobs" {
			if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
				t.Errorf("decode created trainjob: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(created)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer kube.Close()

	s := newStandaloneTestServer(t, kube.URL)
	handler := server.New(s.Routes(), s.log).Handler()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/team-a/trainjobs",
		strings.NewReader(`{"name":"tj-flat","namespace":"default","framework":"Torchrun","image":"pytorch:2.5","workers":2,"instanceType":"cpu-2c4g"}`))
	req.Header.Set("Authorization", "Bearer "+testSecret)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST trainjob = %d, body=%s", rec.Code, rec.Body.String())
	}

	meta, _ := created["metadata"].(map[string]any)
	if meta["name"] != "tj-flat" || meta["namespace"] != "team-a" {
		t.Fatalf("unexpected metadata: %+v", meta)
	}
	spec, _ := created["spec"].(map[string]any)
	if spec["workspace"] != "team-a" {
		t.Fatalf("expected auto-filled spec.workspace=team-a, got %+v", spec)
	}
	if _, leakedNS := spec["namespace"]; leakedNS {
		t.Fatalf("flat namespace must not leak into spec.namespace, got %+v", spec)
	}
}
