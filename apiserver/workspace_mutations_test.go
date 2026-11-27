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
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kinds"
)

func allKindListMap() map[schema.GroupVersionResource]string {
	m := make(map[schema.GroupVersionResource]string, len(kinds.Kinds))
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		m[kinds.GVR(k)] = k.Kind + "List"
	}
	return m
}

func doJSONMethod(t *testing.T, method string, srv *httptest.Server, path string, body any) (status int, respBody []byte) {
	t.Helper()
	var rdr io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s read: %v", method, path, err)
	}
	return resp.StatusCode, respBody
}

func TestWorkspaceCreateDefaults(t *testing.T) {
	rootCohort := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "ComputeCohort",
		"metadata":   map[string]any{"name": wellknown.DefaultComputeCohort},
	}}

	// Case 1: with root-gpu-pool present, cohort defaults to root-gpu-pool and managedQueues=true.
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), allKindListMap(), rootCohort)
	s := newStandaloneTestServer(t, "http://127.0.0.1:1")
	s.localDyn = dyn
	srv := newTestHTTPServer(t, s)

	st, body := doJSONMethod(t, http.MethodPost, srv, "/v1/workspaces", map[string]any{
		"name":        "team-alpha",
		"displayName": "Team Alpha",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /v1/workspaces status = %d, want 201 (body=%s)", st, body)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	spec := got["spec"].(map[string]any)
	if spec["cohort"] != wellknown.DefaultComputeCohort {
		t.Fatalf("spec.cohort = %v, want %q", spec["cohort"], wellknown.DefaultComputeCohort)
	}
	if spec["managedQueues"] != true {
		t.Fatalf("spec.managedQueues = %v, want true", spec["managedQueues"])
	}

	// Case 2: explicit cohort and managedQueues=false are preserved.
	st, body = doJSONMethod(t, http.MethodPost, srv, "/v1/workspaces", map[string]any{
		"name":          "team-beta",
		"displayName":   "Team Beta",
		"cohort":        "custom-cohort",
		"managedQueues": false,
	})
	if st != http.StatusCreated {
		t.Fatalf("POST explicit status = %d, want 201 (body=%s)", st, body)
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	spec = got["spec"].(map[string]any)
	if spec["cohort"] != "custom-cohort" || spec["managedQueues"] != false {
		t.Fatalf("explicit values overwritten: spec=%+v", spec)
	}

	// Case 3: without root-gpu-pool, cohort remains empty while managedQueues defaults to true.
	dynNoRoot := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), allKindListMap())
	sNoRoot := newStandaloneTestServer(t, "http://127.0.0.1:1")
	sNoRoot.localDyn = dynNoRoot
	srvNoRoot := newTestHTTPServer(t, sNoRoot)

	st, body = doJSONMethod(t, http.MethodPost, srvNoRoot, "/v1/workspaces", map[string]any{
		"name":        "team-gamma",
		"displayName": "Team Gamma",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST without cohort status = %d, want 201 (body=%s)", st, body)
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	spec = got["spec"].(map[string]any)
	if _, hasCohort := spec["cohort"]; hasCohort {
		t.Fatalf("expected cohort omitted when root-gpu-pool missing, got %v", spec["cohort"])
	}
	if spec["managedQueues"] != true {
		t.Fatalf("spec.managedQueues = %v, want true", spec["managedQueues"])
	}
}

func TestWorkspacePatchAndQuotaAdmission(t *testing.T) {
	cohort := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "ComputeCohort",
		"metadata":   map[string]any{"name": wellknown.DefaultComputeCohort},
		"status": map[string]any{
			"phase": "Ready",
			"flavors": []any{
				map[string]any{
					"flavor":          "h800-rdma-ondemand",
					"gpuModel":        "h800",
					"rdma":            true,
					"provisioning":    "ondemand",
					"schedulableGPUs": int64(16),
					"hotSpareGPUs":    int64(4), // usable = 12
				},
			},
		},
	}}
	wsA := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "ws-a"},
		"spec": map[string]any{
			"displayName":   "WS A",
			"cohort":        wellknown.DefaultComputeCohort,
			"computeQuotas": []any{map[string]any{"gpuModel": "h800", "rdma": true, "guaranteedGPUs": int64(8)}},
			"quota":         map[string]any{"maxPods": int64(10)},
		},
		"status": map[string]any{"phase": "Active"},
	}}
	devboxA := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind":       "DevBox",
		"metadata":   map[string]any{"name": "box-a", "namespace": "ws-a"},
		"spec":       map[string]any{"workspace": "ws-a", "image": "ubuntu:24.04"},
	}}

	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), allKindListMap(), cohort, wsA)
	devboxGVR := kinds.GVR(&kinds.Kind{Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes"})
	if _, err := dyn.Resource(devboxGVR).Namespace("ws-a").Create(t.Context(), devboxA, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	s := newStandaloneTestServer(t, "http://127.0.0.1:1")
	s.localDyn = dyn
	srv := newTestHTTPServer(t, s)

	// 1. N+1 admission rejects creating ws-b with 5 guaranteedGPUs (8 + 5 = 13 > 12 usable).
	st, body := doJSONMethod(t, http.MethodPost, srv, "/v1/workspaces", map[string]any{
		"name":        "ws-b",
		"displayName": "WS B",
		"computeQuotas": []any{
			map[string]any{"gpuModel": "NVIDIA H800", "rdma": true, "guaranteedGPUs": 5},
		},
	})
	if st != http.StatusConflict {
		t.Fatalf("over-capacity POST status = %d, want 409 (body=%s)", st, body)
	}

	// 2. Bad input (negative / duplicate computeQuotas) returns 400.
	st, _ = doJSONMethod(t, http.MethodPost, srv, "/v1/workspaces", map[string]any{
		"name":          "ws-bad-neg",
		"computeQuotas": []any{map[string]any{"gpuModel": "h800", "rdma": true, "guaranteedGPUs": -1}},
	})
	if st != http.StatusBadRequest {
		t.Fatalf("negative guaranteedGPUs status = %d, want 400", st)
	}
	st, _ = doJSONMethod(t, http.MethodPost, srv, "/v1/workspaces", map[string]any{
		"name": "ws-bad-dup",
		"computeQuotas": []any{
			map[string]any{"gpuModel": "h800", "rdma": true, "guaranteedGPUs": 2},
			map[string]any{"gpuModel": "NVIDIA H800", "rdma": true, "guaranteedGPUs": 2},
		},
	})
	if st != http.StatusBadRequest {
		t.Fatalf("duplicate computeQuotas status = %d, want 400", st)
	}

	// 3. Exact headroom (4 GPUs) creates ws-b.
	st, body = doJSONMethod(t, http.MethodPost, srv, "/v1/workspaces", map[string]any{
		"name":        "ws-b",
		"displayName": "WS B",
		"computeQuotas": []any{
			map[string]any{"gpuModel": "h800", "rdma": true, "guaranteedGPUs": 4},
		},
	})
	if st != http.StatusCreated {
		t.Fatalf("fitting POST status = %d, want 201 (body=%s)", st, body)
	}

	// 4. PATCH ws-b increasing 4 -> 5 fails N+1 guard (409).
	st, _ = doJSONMethod(t, http.MethodPatch, srv, "/v1/workspaces/ws-b", map[string]any{
		"spec": map[string]any{
			"computeQuotas": []any{map[string]any{"gpuModel": "h800", "rdma": true, "guaranteedGPUs": 5}},
		},
	})
	if st != http.StatusConflict {
		t.Fatalf("over-capacity PATCH status = %d, want 409", st)
	}

	// 5. /v1/apply trying to exceed cohort headroom also fails (409).
	applyManifest := map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "ws-b"},
		"spec": map[string]any{
			"displayName":   "WS B",
			"cohort":        wellknown.DefaultComputeCohort,
			"computeQuotas": []any{map[string]any{"gpuModel": "h800", "rdma": true, "guaranteedGPUs": 6}},
		},
	}
	rawApply, _ := json.Marshal(applyManifest)
	st, _ = doJSONMethod(t, http.MethodPost, srv, "/v1/apply", map[string]any{"manifest": string(rawApply)})
	if st != http.StatusConflict {
		t.Fatalf("over-capacity /v1/apply status = %d, want 409", st)
	}

	// 6. Simulate cluster degradation (schedulableGPUs=0): decreasing ws-b 4 -> 2 and patching ws-a metadata succeed.
	cohortObj, err := dyn.Resource(kinds.GVR(&kinds.Kind{Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "computecohorts"})).Get(t.Context(), wellknown.DefaultComputeCohort, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = unstructured.SetNestedSlice(cohortObj.Object, []any{
		map[string]any{
			"flavor": "h800-rdma-ondemand", "gpuModel": "h800", "rdma": true, "provisioning": "ondemand",
			"schedulableGPUs": int64(0), "hotSpareGPUs": int64(0),
		},
	}, "status", "flavors")
	if _, err := dyn.Resource(kinds.GVR(&kinds.Kind{Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "computecohorts"})).UpdateStatus(t.Context(), cohortObj, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}

	st, body = doJSONMethod(t, http.MethodPatch, srv, "/v1/workspaces/ws-b", map[string]any{
		"spec": map[string]any{
			"displayName":   "WS B Updated",
			"computeQuotas": []any{map[string]any{"gpuModel": "h800", "rdma": true, "guaranteedGPUs": 2}},
		},
		"status": map[string]any{"phase": "Tampered"}, // stripped cleanly
	})
	if st != http.StatusOK {
		t.Fatalf("decrease during outage PATCH status = %d, want 200 (body=%s)", st, body)
	}
	var patched map[string]any
	if err := json.Unmarshal(body, &patched); err != nil {
		t.Fatal(err)
	}
	if statusMap, _ := patched["status"].(map[string]any); statusMap != nil && statusMap["phase"] == "Tampered" {
		t.Fatalf("status field in PATCH was not stripped: %+v", statusMap)
	}

	// 7. Generic PATCH on ws-a non-quota fields succeeds during degradation & updates quota.maxPods.
	st, body = doJSONMethod(t, http.MethodPatch, srv, "/v1/workspaces/ws-a", map[string]any{
		"spec": map[string]any{"quota": map[string]any{"maxPods": 24}},
	})
	if st != http.StatusOK {
		t.Fatalf("ws-a maxPods PATCH status = %d, want 200 (body=%s)", st, body)
	}

	// 8. Generic PATCH on a namespaced kind works and PATCH on missing object returns 404.
	st, body = doJSONMethod(t, http.MethodPatch, srv, "/v1/workspaces/ws-a/devboxes/box-a", map[string]any{
		"spec": map[string]any{"suspend": true},
	})
	if st != http.StatusOK {
		t.Fatalf("devbox PATCH status = %d, want 200 (body=%s)", st, body)
	}
	st, _ = doJSONMethod(t, http.MethodPatch, srv, "/v1/workspaces/no-such-ws", map[string]any{
		"spec": map[string]any{"displayName": "x"},
	})
	if st != http.StatusNotFound {
		t.Fatalf("missing workspace PATCH status = %d, want 404", st)
	}
}

func TestWorkspaceDeleteProtection(t *testing.T) {
	wsEmpty := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "ws-empty"},
		"spec":       map[string]any{"displayName": "Empty"},
	}}
	// Managed queue and historical usage record inside ws-empty should NOT block delete.
	managedQ := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Queue",
		"metadata": map[string]any{
			"name":        "on-demand",
			"namespace":   "ws-empty",
			"annotations": map[string]any{managedQueueAnnotation: "true"},
		},
	}}
	usageRec := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "metering.scclabs.dev/v1alpha1",
		"kind":       "UsageRecord",
		"metadata":   map[string]any{"name": "u1", "namespace": "ws-empty"},
	}}

	wsBusy := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "ws-busy"},
		"spec":       map[string]any{"displayName": "Busy"},
	}}
	busyDevBox := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind":       "DevBox",
		"metadata":   map[string]any{"name": "box-1", "namespace": "ws-busy"},
	}}

	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(), allKindListMap(),
		wsEmpty, managedQ, usageRec, wsBusy,
	)
	devboxGVR := kinds.GVR(&kinds.Kind{Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes"})
	if _, err := dyn.Resource(devboxGVR).Namespace("ws-busy").Create(t.Context(), busyDevBox, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	s := newStandaloneTestServer(t, "http://127.0.0.1:1")
	s.localDyn = dyn
	srv := newTestHTTPServer(t, s)

	// Workspace with only managed queue + usage record deletes cleanly without --force.
	st, body := doJSONMethod(t, http.MethodDelete, srv, "/v1/workspaces/ws-empty", nil)
	if st != http.StatusOK {
		t.Fatalf("empty workspace DELETE status = %d, want 200 (body=%s)", st, body)
	}

	// Non-empty workspace returns 409 WORKSPACE_NOT_EMPTY.
	st, body = doJSONMethod(t, http.MethodDelete, srv, "/v1/workspaces/ws-busy", nil)
	if st != http.StatusConflict {
		t.Fatalf("busy workspace DELETE status = %d, want 409 (body=%s)", st, body)
	}
	var errResp map[string]any
	if err := json.Unmarshal(body, &errResp); err != nil {
		t.Fatal(err)
	}
	if errResp["code"] != "WORKSPACE_NOT_EMPTY" {
		t.Fatalf("unexpected error payload: %s", body)
	}

	// ?force=true bypasses non-empty protection.
	st, body = doJSONMethod(t, http.MethodDelete, srv, "/v1/workspaces/ws-busy?force=true", nil)
	if st != http.StatusOK {
		t.Fatalf("forced workspace DELETE status = %d, want 200 (body=%s)", st, body)
	}
}
