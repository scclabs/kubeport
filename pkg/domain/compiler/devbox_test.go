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

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

func TestCompileDevBoxAndResizeDropsGPUFields(t *testing.T) {
	gpuIT := &ParsedInstanceType{
		Name:         "gpu-5090-rdma-1x",
		CPU:          15,
		Memory:       "123Gi",
		GPUs:         1,
		GPUModel:     "NVIDIA-GeForce-RTX-5090",
		RDMA:         true,
		NodeSelector: map[string]string{"scclabs.dev/gpu": "5090"},
		Toleration:   map[string]any{"key": "nvidia.com/gpu", "operator": "Exists", "effect": "NoSchedule"},
	}
	pool := &ParsedResourcePool{
		Name:         "elastic-5090-rdma",
		NodeSelector: map[string]string{"workspace.scclabs.dev/auto-pool": "elastic-5090-rdma"},
	}

	bundle, err := CompileDevBox("team-a", &domainv1.DevBoxCreateRequest{
		Name:         "pt-dev",
		Image:        "pytorch:25.08",
		InstanceType: gpuIT.Name,
		SSH:          &domainv1.DevBoxSSHConfig{Enabled: true},
	}, gpuIT, pool, []string{"ssh-ed25519 AAAA test"}, &domainv1.PlatformDefaults{StorageClass: "block-nvme"}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, hasPreemptible, _ := unstructured.NestedFieldNoCopy(bundle.Core.Object, "spec", "preemptible"); hasPreemptible {
		t.Fatalf("DevBox spec must not carry the removed preemptible field: %+v", bundle.Core.Object)
	}
	if _, hasEnv, _ := unstructured.NestedSlice(bundle.Core.Object, "spec", "env"); hasEnv {
		t.Fatalf("DevBox spec must not synthesize model-mount env vars: %+v", bundle.Core.Object)
	}
	if _, hasNodeSel, _ := unstructured.NestedStringMap(bundle.InstanceType.Object, "spec", "nodeSelector"); !hasNodeSel {
		t.Fatal("expected GPU instance type patch to include nodeSelector")
	}

	// Resizing to CPU-only flavor produces an InstanceType SSA payload without gpuModel, nodeSelector, or tolerations.
	cpuIT := &ParsedInstanceType{Name: "cpu-4c15g", CPU: 4, Memory: "15Gi", GPUs: 0}
	cpuPatch := CompileDevBoxResourcePatchObj("team-a", "pt-dev", cpuIT, nil, nil)
	if _, hasGPUModel, _ := unstructured.NestedString(cpuPatch.Object, "spec", "resources", "gpuModel"); hasGPUModel {
		t.Fatalf("CPU resize must omit gpuModel so SSA removes it: %+v", cpuPatch.Object)
	}
	if _, hasNodeSel, _ := unstructured.NestedMap(cpuPatch.Object, "spec", "nodeSelector"); hasNodeSel {
		t.Fatalf("CPU resize must omit nodeSelector so SSA removes it: %+v", cpuPatch.Object)
	}
	if _, hasTol, _ := unstructured.NestedSlice(cpuPatch.Object, "spec", "tolerations"); hasTol {
		t.Fatalf("CPU resize must omit tolerations so SSA removes them: %+v", cpuPatch.Object)
	}

	// Companion SSHRoute keeps the DevBox name so historical SSH configs still work.
	bundle.Core.SetUID("uid-123")
	route := CompileDevBoxSSHRoute(bundle.Core, "default", "kubeport-system", []string{"ssh-ed25519 AAAA user"}, []string{"10.0.0.0/8"})
	if route == nil || route.GetName() != "pt-dev" {
		t.Fatalf("expected companion SSHRoute pt-dev, got %v", route)
	}
	if owners := route.GetOwnerReferences(); len(owners) != 1 || owners[0].Name != "pt-dev" {
		t.Fatalf("expected non-controller ownerRef pointing to pt-dev, got %v", owners)
	}
}
