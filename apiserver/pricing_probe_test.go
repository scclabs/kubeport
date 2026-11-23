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
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHardwareSpecsFromNodeAndVolcengineReferencePrice(t *testing.T) {
	gpuNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "gpu-node-1",
			Labels: map[string]string{"nvidia.com/gpu.product": "NVIDIA-H20-96GB"},
		},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("64"),
				corev1.ResourceMemory:                 resource.MustParse("512Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
		},
	}
	specs := hardwareSpecsFromNode(gpuNode)
	if len(specs) != 4 || specs[0].InstanceType != "gpu-h20-1x" || specs[1].InstanceType != "gpu-h20-2x" ||
		specs[2].InstanceType != "gpu-h20-4x" || specs[3].InstanceType != "gpu-h20-8x" {
		t.Fatalf("unexpected GPU node specs: %+v", specs)
	}
	if specs[0].IsResourceSpec || specs[1].IsResourceSpec || specs[2].IsResourceSpec || !specs[3].IsResourceSpec {
		t.Fatalf("expected only whole-node 8x slice to be marked isResourceSpec, got %+v", specs)
	}
	ref := volcengineReferencePrice(&specs[0])
	if ref.Metric != "gpu-hour" || ref.UnitPrice != "32.00" || ref.Currency != "CNY" {
		t.Fatalf("unexpected H20 ref price: %+v", ref)
	}

	cpuNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-node-1"},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("32"),
				corev1.ResourceMemory: resource.MustParse("64Gi"),
			},
		},
	}
	cpuSpecs := hardwareSpecsFromNode(cpuNode)
	if len(cpuSpecs) != 1 || cpuSpecs[0].InstanceType != "cpu-16c32g" {
		t.Fatalf("unexpected CPU node specs: %+v", cpuSpecs)
	}
	cpuRef := volcengineReferencePrice(&cpuSpecs[0])
	if cpuRef.Metric != "cpu-hour" || cpuRef.UnitPrice != "0.25" {
		t.Fatalf("unexpected CPU ref price: %+v", cpuRef)
	}
}

func TestSyncSpecPricesProbesHardwareAndPreservesManualAdjustments(t *testing.T) {
	// Stateful fake Kubernetes apiserver storing InstanceType CRDs.
	store := map[string]map[string]any{
		"gpu-a800-1x": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "gpu-a800-1x"},
			"spec":       map[string]any{"cpu": 16, "memory": "128Gi", "gpu": 1, "gpuType": "NVIDIA-A800-80GB"},
		},
	}

	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes" && r.Method == http.MethodGet:
			items := make([]map[string]any, 0, len(store))
			for _, v := range store {
				items = append(items, v)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "workspace.scclabs.dev/v1alpha1",
				"kind":       "InstanceTypeList",
				"items":      items,
			})
		case r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes" && r.Method == http.MethodPost:
			var obj map[string]any
			_ = json.NewDecoder(r.Body).Decode(&obj)
			meta, _ := obj["metadata"].(map[string]any)
			name, _ := meta["name"].(string)
			store[name] = obj
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(obj)
		case len(r.URL.Path) > len("/apis/workspace.scclabs.dev/v1alpha1/instancetypes/") && r.Method == http.MethodPut:
			var obj map[string]any
			_ = json.NewDecoder(r.Body).Decode(&obj)
			meta, _ := obj["metadata"].(map[string]any)
			name, _ := meta["name"].(string)
			store[name] = obj
			_ = json.NewEncoder(w).Encode(obj)
		case r.URL.Path == "/api/v1/nodes":
			_, _ = w.Write([]byte(`{
				"apiVersion":"v1",
				"kind":"NodeList",
				"items":[
					{
						"metadata":{"name":"n1","labels":{"nvidia.com/gpu.product":"NVIDIA-L20"}},
						"status":{"capacity":{"cpu":"32","memory":"128Gi","nvidia.com/gpu":"4"}}
					}
				]
			}`))
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// 1. Auto-sync probes InstanceTypes + Nodes, creates L20 slices (1x/2x/4x) and seeds Volcengine reference prices.
	st, body := postJSONStatus(t, srv, "/v1/pricing?action=sync", testSecret, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("sync pricing status = %d, body = %s", st, body)
	}
	var resp struct {
		Created int               `json:"created"`
		Updated int               `json:"updated"`
		Skipped int               `json:"skipped"`
		Items   []SpecPriceRecord `json:"items"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode sync response: %v", err)
	}
	if resp.Created < 4 || resp.Updated < 1 {
		t.Fatalf("expected >=4 created (l20-1x/2x/4x + storage) and >=1 updated (a800-1x), got %+v", resp)
	}
	if _, ok := store["gpu-l20-4x"]; !ok {
		t.Fatalf("expected gpu-l20-4x InstanceType CRD to be created, store=%v", store)
	}

	// 2. Manually adjust gpu-a800-1x referencePrice directly on the InstanceType CRD.
	a800Spec := store["gpu-a800-1x"]["spec"].(map[string]any)
	a800Spec["referencePrice"] = map[string]any{
		"metric":      "gpu-hour",
		"unitPrice":   "19.99",
		"currency":    "CNY",
		"source":      "manual",
		"description": "custom negotiated price",
		"poolOverrides": map[string]any{
			"vip-pool": "24.50",
		},
	}

	// 3. Re-running sync without overwrite must preserve the manual CRD price.
	st, body = postJSONStatus(t, srv, "/v1/pricing?action=sync", testSecret, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("second sync status = %d, body = %s", st, body)
	}
	var resp2 struct {
		Items []SpecPriceRecord `json:"items"`
	}
	if err := json.Unmarshal(body, &resp2); err != nil {
		t.Fatal(err)
	}
	foundBase := false
	foundOverride := false
	for _, item := range resp2.Items {
		if item.InstanceType == "gpu-a800-1x" && item.ResourcePool == "" && item.Metric == "gpu-hour" {
			foundBase = true
			if item.UnitPrice != "19.99" {
				t.Fatalf("manual CRD price was overwritten: got %q, want 19.99", item.UnitPrice)
			}
		}
		if item.InstanceType == "gpu-a800-1x" && item.ResourcePool == "vip-pool" && item.Metric == "gpu-hour" {
			foundOverride = true
			if item.UnitPrice != "24.50" {
				t.Fatalf("pool override mismatch: got %q, want 24.50", item.UnitPrice)
			}
		}
	}
	if !foundBase || !foundOverride {
		t.Fatalf("expected base & pool override prices from InstanceType CRD, got %+v", resp2.Items)
	}
}
