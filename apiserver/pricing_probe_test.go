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
	if len(specs) != 2 || specs[0].InstanceType != "gpu-h20-1x" || specs[1].InstanceType != "gpu-h20-8x" {
		t.Fatalf("unexpected GPU node specs: %+v", specs)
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
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/workspace.scclabs.dev/v1alpha1/instancetypes":
			_, _ = w.Write([]byte(`{
				"apiVersion":"workspace.scclabs.dev/v1alpha1",
				"kind":"InstanceTypeList",
				"items":[
					{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"InstanceType","metadata":{"name":"gpu-a800-1x"},"spec":{"cpu":16,"memory":"128Gi","gpu":1,"gpuType":"NVIDIA-A800-80GB"}}
				]
			}`))
		case "/api/v1/nodes":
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

	// 1. Auto-sync probes InstanceTypes + Nodes and generates Volcengine reference prices.
	st, body := postJSONStatus(t, srv, "/v1/pricing?action=sync", testSecret, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("sync pricing status = %d, body = %s", st, body)
	}
	var resp struct {
		Created int               `json:"created"`
		Skipped int               `json:"skipped"`
		Items   []SpecPriceRecord `json:"items"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode sync response: %v", err)
	}
	if resp.Created < 3 {
		t.Fatalf("expected at least 3 generated rules (a800, l20, storage), got %+v", resp)
	}

	// 2. Manually adjust gpu-a800-1x price.
	st, body = postJSONStatus(t, srv, "/v1/pricing", testSecret, map[string]any{
		"instanceType": "gpu-a800-1x",
		"metric":       "gpu-hour",
		"unitPrice":    "19.99",
		"currency":     "CNY",
		"description":  "custom negotiated price",
	})
	if st != http.StatusOK && st != http.StatusCreated {
		t.Fatalf("manual price edit status = %d, body = %s", st, body)
	}

	// 3. Re-running sync without overwrite must preserve the manual price.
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
	found := false
	for _, item := range resp2.Items {
		if item.InstanceType == "gpu-a800-1x" && item.Metric == "gpu-hour" {
			found = true
			if item.UnitPrice != "19.99" {
				t.Fatalf("manual price was overwritten: got %q, want 19.99", item.UnitPrice)
			}
		}
	}
	if !found {
		t.Fatalf("gpu-a800-1x rule missing after second sync: %+v", resp2.Items)
	}
}
