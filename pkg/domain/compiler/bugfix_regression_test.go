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

package compiler

import (
	"math"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestParseInstanceTypeSupportsObjectRDMA(t *testing.T) {
	u := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "gpu-h100-rdma-8x"},
		"spec": map[string]any{
			"cpu":      "64",
			"memory":   "512Gi",
			"gpu":      int64(8),
			"gpuModel": "H100",
			"rdma": map[string]any{
				"mode":      "Shared",
				"resources": map[string]any{"rdma/hca": "8"},
			},
		},
	}}
	parsed, err := ParseInstanceType(u)
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.RDMA {
		t.Fatal("expected ParseInstanceType to detect object spec.rdma as RDMA=true")
	}
}

func TestAggregateUsageSmallRecordsAndInstanceTypeGroupBy(t *testing.T) {
	items := make([]unstructured.Unstructured, 1000)
	for i := range items {
		kind := "DevBox"
		if i%2 == 1 {
			kind = "TrainTask"
		}
		items[i] = unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{
				"name":      "u",
				"namespace": "team-a",
				"labels":    map[string]any{"workspace.scclabs.dev/instance-type": "gpu-5090-1x"},
			},
			"spec": map[string]any{
				"workloadRef": map[string]any{"kind": kind, "name": "w"},
			},
			"status": map[string]any{
				"activeSeconds": int64(1), // ~0.000277h; 100m CPU -> 0.0000277 core-hours (< 0.00005, previously rounded to 0 each record!)
				"usage": map[string]any{
					"cpuMilliCoreSeconds": int64(100),
				},
			},
		}}
	}
	resp := AggregateUsage("team-a", items, nil, nil, "instanceType")
	// 1000 * 100 / 3,600,000 = 0.02777... -> round4 = 0.0278 (previously 0!)
	if math.Abs(resp.Totals.CPUCoreHours-0.0278) > 1e-6 {
		t.Fatalf("CPUCoreHours = %v, want 0.0278 (small records must not round to 0 per item)", resp.Totals.CPUCoreHours)
	}
	if len(resp.Buckets) != 1 {
		t.Fatalf("expected 1 bucket, got %d", len(resp.Buckets))
	}
	if resp.Buckets[0].Kind != "" {
		t.Fatalf("groupBy=instanceType bucket Kind = %q, want empty", resp.Buckets[0].Kind)
	}
}
