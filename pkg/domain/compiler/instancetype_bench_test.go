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
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type benchCluster struct {
	types []ParsedInstanceType
	pools []ParsedResourcePool
	nodes []unstructured.Unstructured
	pods  []unstructured.Unstructured
}

func makeBenchCluster(numTypes, numNodes, numPods int) benchCluster {
	types := make([]ParsedInstanceType, numTypes)
	for i := range types {
		types[i] = ParsedInstanceType{
			Name:        fmt.Sprintf("gpu-type-%d", i),
			DisplayName: fmt.Sprintf("GPU Type %d", i),
			CPU:         8,
			CPUMillis:   8000,
			Memory:      "32Gi",
			MemoryBytes: 32 * 1024 * 1024 * 1024,
			GPUs:        1,
			GPUModel:    "5090",
		}
	}
	pools := []ParsedResourcePool{
		{
			Name:         "pool-5090",
			GPUModel:     "5090",
			NodeSelector: map[string]string{"pool": "5090"},
		},
	}
	nodes := make([]unstructured.Unstructured, numNodes)
	for i := range nodes {
		nodes[i] = unstructured.Unstructured{
			Object: map[string]any{
				"metadata": map[string]any{
					"name":   fmt.Sprintf("node-%d", i),
					"labels": map[string]any{"pool": "5090"},
				},
				"status": map[string]any{
					"conditions": []any{
						map[string]any{"type": "Ready", "status": "True"},
					},
					"allocatable": map[string]any{
						"cpu":            "64",
						"memory":         "256Gi",
						"nvidia.com/gpu": "8",
					},
				},
			},
		}
	}
	pods := make([]unstructured.Unstructured, numPods)
	for i := range pods {
		pods[i] = unstructured.Unstructured{
			Object: map[string]any{
				"metadata": map[string]any{
					"name":      fmt.Sprintf("pod-%d", i),
					"namespace": "team-a",
				},
				"spec": map[string]any{
					"nodeName": fmt.Sprintf("node-%d", i%numNodes),
					"containers": []any{
						map[string]any{
							"name": "main",
							"resources": map[string]any{
								"requests": map[string]any{
									"cpu":            "4",
									"memory":         "16Gi",
									"nvidia.com/gpu": "1",
								},
							},
						},
					},
				},
				"status": map[string]any{
					"phase": "Running",
				},
			},
		}
	}
	return benchCluster{types: types, pools: pools, nodes: nodes, pods: pods}
}

func benchProjectAll(b *testing.B, numTypes, numNodes, numPods int) {
	c := makeBenchCluster(numTypes, numNodes, numPods)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		nodeCaps := BuildNodeCapacities(c.nodes, c.pods)
		for i := range c.types {
			_ = ProjectInstanceTypeViewWithCapacities(&c.types[i], c.pools, false, nodeCaps)
		}
	}
}

func BenchmarkProjectInstanceTypes_Scale100(b *testing.B) {
	benchProjectAll(b, 50, 10, 100)
}

func BenchmarkProjectInstanceTypes_Scale10000(b *testing.B) {
	benchProjectAll(b, 100, 500, 10000)
}
