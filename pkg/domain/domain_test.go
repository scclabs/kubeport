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

package domain

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/pkg/wellknown"
)

func TestDomainComponentSchemasPopulated(t *testing.T) {
	schemas := DomainComponentSchemas()
	for _, want := range []string{
		"CapabilitiesResponse",
		"PlatformDefaults",
		"ConditionView",
		"InstanceTypeView",
		"StorageClassView",
		"StorageClassListResponse",
		"FileSessionRequest",
		"FileSessionResponse",
		"DiagnoseResponse",
		"PublicImageListResponse",
		"ImageQuotaResponse",
		"ImageRepositoryListResponse",
		"ImageArtifactListResponse",
		"ImageRobotListResponse",
		"ImageRobotCreateRequest",
		"ImageRobotCreateResponse",
	} {
		raw, ok := schemas[want].(map[string]any)
		if !ok {
			t.Fatalf("missing schema %q", want)
		}
		props, _ := raw["properties"].(map[string]any)
		if len(props) == 0 {
			t.Fatalf("schema %q has no properties", want)
		}
	}
	if _, exists := schemas["UsageQueryResponse"]; exists {
		t.Fatal("retired UsageQueryResponse DTO must not be exported")
	}
}

func TestCatalogLookupAndReplaceDiscoveredEmpty(t *testing.T) {
	cat := NewCatalog(Kind{
		Name:       "devbox",
		Kind:       "DevBox",
		Group:      "devbox.scclabs.dev",
		Version:    "v1alpha1",
		Plural:     "devboxes",
		Namespaced: true,
		Aliases:    []string{"db"},
	})
	if _, ok := cat.Lookup("devboxes.devbox.scclabs.dev"); !ok {
		t.Fatal("expected lookup by plural.group")
	}
	if _, ok := cat.Lookup("db"); !ok {
		t.Fatal("expected lookup by alias")
	}
	cat.ReplaceDiscovered(nil)
	if _, ok := cat.Lookup("devboxes.devbox.scclabs.dev"); ok {
		t.Fatal("ReplaceDiscovered(nil) must clear uninstalled non-builtin CRDs")
	}
	if _, ok := cat.Lookup("pod"); !ok {
		t.Fatal("builtin core kinds must remain after ReplaceDiscovered(nil)")
	}
}

func TestComputeSchedulableCountFromResourcePoolNodeSlots(t *testing.T) {
	// Two 8-GPU nodes each have 4 free GPUs -> 4-GPU flavor yields 2 slots, 8-GPU flavor yields 0.
	pools := []ParsedResourcePool{
		{
			Name:          "pool-gpu",
			InstanceTypes: []string{"gpu-4x", "gpu-8x"},
			NodeSlots: []NodeSlotSnapshot{
				{Node: "n1", FreeCPU: 96, FreeMemoryGiB: 800, FreeGPU: 4},
				{Node: "n2", FreeCPU: 96, FreeMemoryGiB: 800, FreeGPU: 4},
			},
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
	if got := ComputeSchedulableCount(&it4, pools, false); got != 2 {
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
	if got := ComputeSchedulableCount(&it8, pools, false); got != 0 {
		t.Fatalf("gpu-8x schedulableCount = %d, want 0", got)
	}
}

func TestScopeToAllowedPoolsAndHardwareFamilyMatching(t *testing.T) {
	pool5090 := ParseResourcePool(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "elastic-5090-rdma"},
		"spec":     map[string]any{"gpuModel": "5090", "rdma": true},
		"status": map[string]any{
			"nodeSlots": []any{map[string]any{"node": "n-5090", "freeCPU": int64(128), "freeMemoryGiB": int64(1000), "freeGPU": int64(8)}},
		},
	}})
	poolH800 := ParseResourcePool(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "elastic-h800-rdma"},
		"spec":     map[string]any{"gpuModel": "h800", "rdma": true},
		"status": map[string]any{
			"nodeSlots": []any{map[string]any{"node": "n-h800", "freeCPU": int64(128), "freeMemoryGiB": int64(1000), "freeGPU": int64(8)}},
		},
	}})

	it5090, _ := ParseInstanceType(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "gpu-5090-rdma-1x"},
		"spec":     map[string]any{"cpu": "15", "memory": "123Gi", "gpu": int64(1), "gpuModel": "5090", "rdma": map[string]any{"mode": "IB"}},
	}})
	itH800, _ := ParseInstanceType(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "gpu-h800-rdma-1x"},
		"spec":     map[string]any{"cpu": "16", "memory": "128Gi", "gpu": int64(1), "gpuModel": "h800", "rdma": true},
	}})
	itCPU, _ := ParseInstanceType(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "cpu-500m"},
		"spec":     map[string]any{"cpu": "500m", "memory": "1Gi"},
	}})

	scopedPools, scopedTypes, restricted := ScopeToAllowedPools(
		[]string{"elastic-5090-rdma"},
		[]ParsedResourcePool{pool5090, poolH800},
		[]ParsedInstanceType{it5090, itH800, itCPU},
	)
	if !restricted || len(scopedPools) != 1 || len(scopedTypes) != 2 {
		t.Fatalf("scopedPools=%d scopedTypes=%d restricted=%v", len(scopedPools), len(scopedTypes), restricted)
	}
	v5090 := ProjectInstanceTypeView(&scopedTypes[0], scopedPools, restricted)
	if v5090.SchedulableCount != 8 || !v5090.RDMA {
		t.Fatalf("v5090 = %+v, want schedulableCount=8 rdma=true", v5090)
	}
	vCPU := ProjectInstanceTypeView(&scopedTypes[1], scopedPools, restricted)
	if vCPU.SchedulableCount != 256 {
		t.Fatalf("vCPU = %+v, want schedulableCount=256", vCPU)
	}
}

func TestFindVolumeConsumersTopologyDecoupledAndPVCClassification(t *testing.T) {
	devboxPod := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":            "box-1-0",
			"ownerReferences": []any{map[string]any{"kind": "DevBox", "name": "box-1"}},
		},
		"spec": map[string]any{
			"volumes": []any{map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "datasets"}}},
		},
		"status": map[string]any{"phase": "Running"},
	}}
	fsPod := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":   "fileserver-default",
			"labels": map[string]any{"app.kubernetes.io/name": "fileserver"},
		},
		"spec": map[string]any{
			"volumes": []any{map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "datasets"}}},
		},
		"status": map[string]any{"phase": "Running"},
	}}
	consumers := FindVolumeConsumers("datasets", []*unstructured.Unstructured{devboxPod, fsPod}, func(u *unstructured.Unstructured) string {
		refs := u.GetOwnerReferences()
		if len(refs) > 0 {
			return "devbox/" + refs[0].Name
		}
		return ""
	})
	if len(consumers) != 1 || consumers[0] != "devbox/box-1" {
		t.Fatalf("consumers = %v, want [devbox/box-1]", consumers)
	}

	trashed := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":   "old-data",
			"labels": map[string]any{wellknown.LabelVolumeState: wellknown.VolumeStateTrashed},
		},
	}}
	if !IsTrashedPVC(trashed) {
		t.Fatal("expected Trashed PVC")
	}
	sys := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":   "box-1-rootdisk",
			"labels": map[string]any{wellknown.LabelVolumeRole: wellknown.VolumeRoleRootDisk},
		},
	}}
	if !IsInternalOrSystemPVC(sys) {
		t.Fatal("expected internal rootdisk PVC")
	}
}

func TestBuildDiagnosisNodeNameRedaction(t *testing.T) {
	pods := []corev1.Pod{{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1-worker-0", Namespace: "team-a"},
		Spec:       corev1.PodSpec{NodeName: "gpu-worker-07"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "trainer",
				RestartCount: 1,
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"},
				},
			}},
		},
	}}
	tenantDiag := BuildDiagnosis("TrainTask", "run-1", "team-a", nil, nil, pods, nil, nil, false)
	if len(tenantDiag.Pods) != 1 || tenantDiag.Pods[0].NodeName != "" {
		t.Fatalf("tenant diagnosis leaked NodeName: %+v", tenantDiag.Pods)
	}
	adminDiag := BuildDiagnosis("TrainTask", "run-1", "team-a", nil, nil, pods, nil, nil, true)
	if adminDiag.Pods[0].NodeName != "gpu-worker-07" {
		t.Fatalf("admin diagnosis missing NodeName: %+v", adminDiag.Pods)
	}
}

func TestStorageClassCatalogAndFilter(t *testing.T) {
	raw := []unstructured.Unstructured{
		{Object: map[string]any{
			"metadata":    map[string]any{"name": "block-nvme", "annotations": map[string]any{"storageclass.kubernetes.io/is-default-class": "true"}},
			"provisioner": "rbd.csi.ceph.com",
		}},
		{Object: map[string]any{
			"metadata":    map[string]any{"name": "block-vast-cs"},
			"provisioner": "block.csi.vastdata.com",
		}},
		{Object: map[string]any{
			"metadata":    map[string]any{"name": "shared-gpfs"},
			"provisioner": "spectrumscale.csi.ibm.com",
		}},
		{Object: map[string]any{
			"metadata": map[string]any{
				"name":        "custom-csi",
				"annotations": map[string]any{wellknown.AnnotationAccessModes: "ReadWriteMany, ReadWriteOnce, invalid"},
			},
			"provisioner": "csi.arcio.io",
		}},
		{Object: map[string]any{
			"metadata":    map[string]any{"name": "shared-fs"},
			"provisioner": "cephfs.csi.ceph.com",
		}},
	}
	views := BuildStorageClassCatalog(raw, nil, "", "shared-fs")
	if len(views) != 5 {
		t.Fatalf("views = %+v", views)
	}
	byName := make(map[string]*StorageClassView, len(views))
	for i := range views {
		byName[views[i].Name] = &views[i]
	}
	// block.csi.vastdata.com must stay RWO despite containing "vast".
	if !StorageClassSupportsMode(byName["block-vast-cs"], "ReadWriteOnce") || StorageClassSupportsMode(byName["block-vast-cs"], "ReadWriteMany") {
		t.Fatalf("block-vast-cs should be RWO-only, got %+v", byName["block-vast-cs"].SupportedAccessModes)
	}
	// spectrumscale.csi.ibm.com (IBM GPFS) must support RWX, RWO, and ROX.
	if !StorageClassSupportsMode(byName["shared-gpfs"], "ReadWriteMany") || !StorageClassSupportsMode(byName["shared-gpfs"], "ReadWriteOnce") {
		t.Fatalf("shared-gpfs should support RWX and RWO, got %+v", byName["shared-gpfs"].SupportedAccessModes)
	}
	// kubeport.scclabs.dev/access-modes overrides unknown CSI provisioners and strips invalid modes.
	if got := byName["custom-csi"].SupportedAccessModes; len(got) != 2 || got[0] != "ReadWriteMany" || got[1] != "ReadWriteOnce" {
		t.Fatalf("custom-csi annotated access modes = %+v", got)
	}
	filtered := FilterStorageClassesByAllowedPools([]string{"shared-fs"}, views)
	if len(filtered) != 1 || filtered[0].Name != "shared-fs" || !filtered[0].IsDefaultShared {
		t.Fatalf("filtered = %+v", filtered)
	}
}
