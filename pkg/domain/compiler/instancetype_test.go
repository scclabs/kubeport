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

func gpuNode(name, pool string) unstructured.Unstructured {
	return unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": name, "labels": map[string]any{"pool": pool}},
		"status": map[string]any{
			"conditions":  []any{map[string]any{"type": "Ready", "status": "True"}},
			"allocatable": map[string]any{"cpu": "128", "memory": "1000Gi", "nvidia.com/gpu": "8"},
		},
	}}
}

func workspaceCR(name, ns string, pools ...string) unstructured.Unstructured {
	spec := map[string]any{}
	if len(pools) > 0 {
		list := make([]any, 0, len(pools))
		for _, p := range pools {
			list = append(list, p)
		}
		spec["resourcePools"] = list
	}
	return unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": name},
		"spec":     spec,
		"status":   map[string]any{"namespace": ns},
	}}
}

// TestScopeToNamespaceHidesOtherPools checks that a tenant whose Workspace
// whitelists one pool neither sees another pool's name nor counts its free
// capacity, including for InstanceTypes shared by both pools or by none.
func TestScopeToNamespaceHidesOtherPools(t *testing.T) {
	nodes := []unstructured.Unstructured{gpuNode("int-1", "internal"), gpuNode("ext-1", "external")}
	pools := []ParsedResourcePool{
		{Name: "pool-internal", InstanceTypes: []string{"gpu-1x", "gpu-int"}, NodeSelector: map[string]string{"pool": "internal"}},
		{Name: "pool-external", InstanceTypes: []string{"gpu-1x"}, NodeSelector: map[string]string{"pool": "external"}},
	}
	mk := func(name string) ParsedInstanceType {
		it, err := ParseInstanceType(&unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"cpu": int64(8), "memory": "64Gi", "gpu": int64(1)},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	types := []ParsedInstanceType{mk("gpu-1x"), mk("gpu-int"), mk("gpu-free")}
	workspaces := []unstructured.Unstructured{workspaceCR("acme", "ext-acme", "pool-external")}

	scopedPools, scopedTypes, restricted := ScopeToNamespace("ext-acme", workspaces, pools, types)
	if !restricted || len(scopedPools) != 1 || scopedPools[0].Name != "pool-external" {
		t.Fatalf("scoped pools = %+v restricted=%v", scopedPools, restricted)
	}
	views := map[string]int{}
	for i := range scopedTypes {
		v := ProjectInstanceTypeViewScoped(&scopedTypes[i], scopedPools, restricted, nodes, nil)
		for _, p := range v.ResourcePools {
			if p == "pool-internal" {
				t.Fatalf("%s leaks internal pool name: %v", v.Name, v.ResourcePools)
			}
		}
		views[v.Name] = v.SchedulableCount
	}
	if _, ok := views["gpu-int"]; ok {
		t.Fatal("InstanceType claimed only by another pool must be hidden")
	}
	// One external 8-GPU node: 8 slots of a 1-GPU flavor, not 16.
	if views["gpu-1x"] != 8 {
		t.Fatalf("gpu-1x schedulableCount = %d, want 8 (external pool only)", views["gpu-1x"])
	}
	if views["gpu-free"] != 8 {
		t.Fatalf("pool-less gpu-free schedulableCount = %d, want 8 (allowed pools' nodes only)", views["gpu-free"])
	}

	// Without a whitelist the full catalog and cluster capacity apply.
	allPools, allTypes, restricted := ScopeToNamespace("team-a", workspaces, pools, types)
	if restricted || len(allPools) != 2 || len(allTypes) != 3 {
		t.Fatalf("unrestricted scope = %d pools %d types restricted=%v", len(allPools), len(allTypes), restricted)
	}
}

func TestWorkspaceForNamespacePrefersExplicitNamespace(t *testing.T) {
	named := unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "ext-acme"}}}
	owner := workspaceCR("acme", "ext-acme")
	other := workspaceCR("ext-acme-old", "ext-acme-old")
	got := WorkspaceForNamespace("ext-acme", []unstructured.Unstructured{named, other, owner})
	if got == nil || got.GetName() != "acme" {
		t.Fatalf("WorkspaceForNamespace = %v, want acme (explicit status.namespace wins)", got)
	}
	// A Workspace that records a different namespace never claims ns by name.
	renamed := workspaceCR("team-a", "team-a-v2")
	if ws := WorkspaceForNamespace("team-a", []unstructured.Unstructured{renamed}); ws != nil {
		t.Fatalf("Workspace with status.namespace=team-a-v2 must not own team-a, got %s", ws.GetName())
	}
	if ws := WorkspaceForNamespace("", []unstructured.Unstructured{owner}); ws != nil {
		t.Fatal("empty namespace must match nothing")
	}
}

func TestWorkspaceV010HardwareFamilyMatchingAndStringCPU(t *testing.T) {
	nodes := []unstructured.Unstructured{
		gpuNode("n-5090", "elastic-5090-rdma"),
		gpuNode("n-h800", "elastic-h800-rdma"),
	}
	pool5090 := ParseResourcePool(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "elastic-5090-rdma"},
		"spec": map[string]any{
			"gpuModel":     "5090",
			"rdma":         true,
			"nodeSelector": map[string]any{"pool": "elastic-5090-rdma"},
		},
	}})
	poolH800 := ParseResourcePool(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "elastic-h800-rdma"},
		"spec": map[string]any{
			"gpuModel":     "h800",
			"rdma":         true,
			"nodeSelector": map[string]any{"pool": "elastic-h800-rdma"},
		},
	}})
	pools := []ParsedResourcePool{pool5090, poolH800}

	it5090, err := ParseInstanceType(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "gpu-5090-rdma-1x"},
		"spec": map[string]any{
			"cpu":      "15",
			"memory":   "123Gi",
			"gpu":      int64(1),
			"gpuModel": "5090",
			"rdma":     true,
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if it5090.GPUModel != "5090" || it5090.CPUMillis != 15000 || !it5090.RDMA {
		t.Fatalf("parsed 5090 flavor = %+v", it5090)
	}

	itH800, err := ParseInstanceType(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "gpu-h800-rdma-1x"},
		"spec": map[string]any{
			"cpu":      "16",
			"memory":   "128Gi",
			"gpu":      int64(1),
			"gpuModel": "h800",
			"rdma":     true,
		},
	}})
	if err != nil {
		t.Fatal(err)
	}

	itFractionalCPU, err := ParseInstanceType(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "cpu-500m"},
		"spec": map[string]any{
			"cpu":    "500m",
			"memory": "1Gi",
		},
	}})
	if err != nil {
		t.Fatal(err)
	}

	workspaces := []unstructured.Unstructured{workspaceCR("acme", "acme", "elastic-5090-rdma")}
	scopedPools, scopedTypes, restricted := ScopeToNamespace("acme", workspaces, pools, []ParsedInstanceType{it5090, itH800, itFractionalCPU})
	if !restricted || len(scopedPools) != 1 || scopedPools[0].Name != "elastic-5090-rdma" {
		t.Fatalf("scopedPools = %+v restricted=%v", scopedPools, restricted)
	}
	if len(scopedTypes) != 2 {
		t.Fatalf("expected 5090 and cpu-500m only, got %+v", scopedTypes)
	}

	view5090 := ProjectInstanceTypeViewScoped(&scopedTypes[0], scopedPools, restricted, nodes, nil)
	if view5090.CPU != "15" || view5090.GPUModel != "5090" || view5090.SchedulableCount != 8 {
		t.Fatalf("view5090 = %+v", view5090)
	}
	if len(view5090.ResourcePools) != 1 || view5090.ResourcePools[0] != "elastic-5090-rdma" {
		t.Fatalf("view5090.ResourcePools = %v, want [elastic-5090-rdma]", view5090.ResourcePools)
	}

	viewCPU := ProjectInstanceTypeViewScoped(&scopedTypes[1], scopedPools, restricted, nodes, nil)
	if viewCPU.CPU != "500m" || viewCPU.SchedulableCount != 256 {
		t.Fatalf("viewCPU = %+v, want cpu=500m schedulableCount=256 (128 cores / 0.5)", viewCPU)
	}
}
