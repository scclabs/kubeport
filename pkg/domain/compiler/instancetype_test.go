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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestComputeSchedulableCountHandlesFragmentation(t *testing.T) {
	// Two 8-GPU nodes each have 4 free GPUs -> 4-GPU flavor yields 2 slots, 8-GPU flavor yields 0.
	nodes := []unstructured.Unstructured{
		{
			Object: map[string]any{
				"metadata": map[string]any{"name": "n1", "labels": map[string]any{"pool": "gpu"}},
				"status": map[string]any{
					"conditions":  []any{map[string]any{"type": "Ready", "status": "True"}},
					"allocatable": map[string]any{"cpu": "128", "memory": "1000Gi", "nvidia.com/gpu": "8"},
				},
			},
		},
		{
			Object: map[string]any{
				"metadata": map[string]any{"name": "n2", "labels": map[string]any{"pool": "gpu"}},
				"status": map[string]any{
					"conditions":  []any{map[string]any{"type": "Ready", "status": "True"}},
					"allocatable": map[string]any{"cpu": "128", "memory": "1000Gi", "nvidia.com/gpu": "8"},
				},
			},
		},
		{
			Object: map[string]any{
				"metadata": map[string]any{"name": "n3-unsched", "labels": map[string]any{"pool": "gpu"}},
				"spec":     map[string]any{"unschedulable": true},
				"status": map[string]any{
					"conditions":  []any{map[string]any{"type": "Ready", "status": "True"}},
					"allocatable": map[string]any{"cpu": "128", "memory": "1000Gi", "nvidia.com/gpu": "8"},
				},
			},
		},
	}

	pods := []unstructured.Unstructured{
		{
			Object: map[string]any{
				"spec": map[string]any{
					"nodeName": "n1",
					"containers": []any{
						map[string]any{"resources": map[string]any{"requests": map[string]any{"cpu": "32", "memory": "200Gi", "nvidia.com/gpu": "4"}}},
					},
				},
				"status": map[string]any{"phase": "Running"},
			},
		},
		{
			Object: map[string]any{
				"spec": map[string]any{
					"nodeName": "n2",
					"containers": []any{
						map[string]any{"resources": map[string]any{"requests": map[string]any{"cpu": "32", "memory": "200Gi", "nvidia.com/gpu": "4"}}},
					},
				},
				"status": map[string]any{"phase": "Running"},
			},
		},
		// Terminal pod must not subtract capacity.
		{
			Object: map[string]any{
				"spec": map[string]any{
					"nodeName": "n1",
					"containers": []any{
						map[string]any{"resources": map[string]any{"requests": map[string]any{"nvidia.com/gpu": "4"}}},
					},
				},
				"status": map[string]any{"phase": "Succeeded"},
			},
		},
	}

	pools := []ParsedResourcePool{
		{
			Name:          "pool-gpu",
			InstanceTypes: []string{"gpu-4x", "gpu-8x"},
			NodeSelector:  map[string]string{"pool": "gpu"},
		},
	}

	it4, err := ParseInstanceType(&unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{"name": "gpu-4x"},
			"spec":     map[string]any{"cpu": int64(30), "memory": "200Gi", "gpu": int64(4)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := ComputeSchedulableCount(&it4, pools, nodes, pods); got != 2 {
		t.Fatalf("gpu-4x schedulableCount = %d, want 2", got)
	}

	it8, err := ParseInstanceType(&unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{"name": "gpu-8x"},
			"spec":     map[string]any{"cpu": int64(60), "memory": "400Gi", "gpu": int64(8)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := ComputeSchedulableCount(&it8, pools, nodes, pods); got != 0 {
		t.Fatalf("gpu-8x schedulableCount = %d, want 0 (fragmented across 2 nodes)", got)
	}
}
