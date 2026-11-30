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
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestAggregateUsage(t *testing.T) {
	usages := []unstructured.Unstructured{
		{
			Object: map[string]any{
				"metadata": map[string]any{"name": "u1", "namespace": "team-a"},
				"spec": map[string]any{
					"windowStart": "2026-11-30T00:00:00Z",
					"resourceRef": map[string]any{"kind": "DevBox", "name": "box-1"},
				},
				"status": map[string]any{
					"cpuCoreSeconds":    int64(7200),
					"gpuSeconds":        int64(3600),
					"memoryByteSeconds": int64(3600) * 1024 * 1024 * 1024 * 8,
					"runningHours":      "1.0",
					"cost":              "2.50",
					"instanceType":      "gpu-5090-1x",
					"allocations":       map[string]any{"rdma": int64(1)},
				},
			},
		},
		{
			Object: map[string]any{
				"metadata": map[string]any{"name": "u2", "namespace": "team-a"},
				"spec": map[string]any{
					"windowStart": "2026-11-28T00:00:00Z",
					"resourceRef": map[string]any{"kind": "TrainTask", "name": "t1"},
				},
				"status": map[string]any{
					"cpuCoreSeconds": int64(3600),
					"runningHours":   "1.0",
				},
			},
		},
	}

	from := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	res := AggregateUsage("team-a", usages, &from, nil, "instanceType")
	if res.RecordCount != 1 || res.Totals.GPUHours != 1 || res.Totals.CPUCoreHours != 2 || res.Totals.EstimatedCost != 2.5 {
		t.Fatalf("unexpected usage aggregation: %+v", res)
	}
	if len(res.Buckets) != 1 || res.Buckets[0].Key != "gpu-5090-1x" {
		t.Fatalf("unexpected buckets: %+v", res.Buckets)
	}
}
