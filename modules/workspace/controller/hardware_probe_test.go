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

package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/nodealloc"
)

func TestSynthesizeInstanceTypesFromNodesMarksMaxAsResourceSpec(t *testing.T) {
	gpuNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "gpu-h20-node",
			Labels: map[string]string{"nvidia.com/gpu.product": "NVIDIA-H20-96GB"},
		},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("64"),
				corev1.ResourceMemory:                 resource.MustParse("512Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("64"),
				corev1.ResourceMemory:                 resource.MustParse("512Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
		},
	}

	s := workspaceTestScheme(t)
	// Pre-seed a manually customized 1x flavor to verify auto-probe does not overwrite it.
	g1 := int32(1)
	manual := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-h20-1x"},
		Spec: workspacev1alpha1.InstanceTypeSpec{
			DisplayName: "Custom 1x H20",
			CPU:         12,
			Memory:      "96Gi",
			GPU:         &g1,
			GPUType:     "NVIDIA-H20-96GB",
		},
	}

	fc := fake.NewClientBuilder().WithScheme(s).WithObjects(manual).Build()
	r := &ResourcePoolReconciler{Client: fc}
	r.ensureHardwareInstanceTypes(t.Context(), []*corev1.Node{gpuNode})

	var list workspacev1alpha1.InstanceTypeList
	if err := fc.List(t.Context(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 4 {
		t.Fatalf("expected 4 slices (1x, 2x, 4x, 8x), got %d", len(list.Items))
	}

	var got1x, got8x workspacev1alpha1.InstanceType
	if err := fc.Get(t.Context(), client.ObjectKey{Name: "gpu-h20-1x"}, &got1x); err != nil {
		t.Fatal(err)
	}
	if got1x.Spec.DisplayName != "Custom 1x H20" || got1x.Spec.CPU != 12 {
		t.Fatalf("manual InstanceType was overwritten: %+v", got1x.Spec)
	}

	if err := fc.Get(t.Context(), client.ObjectKey{Name: "gpu-h20-8x"}, &got8x); err != nil {
		t.Fatal(err)
	}
	if !got8x.Spec.IsResourceSpec {
		t.Fatal("expected max whole-node slice gpu-h20-8x to have IsResourceSpec=true")
	}
	if got8x.Spec.GPU == nil || *got8x.Spec.GPU != 8 || got8x.Spec.CPU != 64 {
		t.Fatalf("unexpected 8x spec: %+v", got8x.Spec)
	}
}

func TestNodeHardwareProbeReconcilerSynthesizesInstanceTypesWithoutPool(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "gn-5090-01",
			Labels: map[string]string{"nvidia.com/gpu.product": "NVIDIA-GeForce-RTX-5090"},
		},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("128"),
				corev1.ResourceMemory:                 resource.MustParse("1007Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("128"),
				corev1.ResourceMemory:                 resource.MustParse("1007Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
		},
	}

	s := workspaceTestScheme(t)
	fc := fake.NewClientBuilder().WithScheme(s).WithObjects(node).Build()
	r := &NodeHardwareProbeReconciler{Client: fc}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: node.Name}}); err != nil {
		t.Fatalf("Reconcile node: %v", err)
	}

	for _, name := range []string{"gpu-5090-1x", "gpu-5090-2x", "gpu-5090-4x", "gpu-5090-8x"} {
		var got workspacev1alpha1.InstanceType
		if err := fc.Get(t.Context(), client.ObjectKey{Name: name}, &got); err != nil {
			t.Fatalf("expected %s to be synthesized without ResourcePool: %v", name, err)
		}
		wantRS := name == "gpu-5090-8x"
		if got.Spec.IsResourceSpec != wantRS {
			t.Fatalf("%s IsResourceSpec = %v, want %v", name, got.Spec.IsResourceSpec, wantRS)
		}
	}

	var pool workspacev1alpha1.ResourcePool
	if err := fc.Get(t.Context(), client.ObjectKey{Name: "elastic-5090"}, &pool); err != nil {
		t.Fatalf("expected auto elastic pool elastic-5090: %v", err)
	}
	if pool.Spec.BillingMode != wellknown.BillingElastic || pool.Annotations[wellknown.AnnotationAutoManaged] != "true" {
		t.Fatalf("unexpected elastic-5090 pool: %+v", pool)
	}
	if len(pool.Spec.ReservedForWorkspaces) != 0 {
		t.Fatalf("elastic pool must be shared across all workspaces, got %v", pool.Spec.ReservedForWorkspaces)
	}
}

func TestNodeHardwareProbeCreatesHomogeneousPoolsPriorityClassesAndSkipsDedicated(t *testing.T) {
	s := workspaceTestScheme(t)
	if err := schedulingv1.AddToScheme(s); err != nil {
		t.Fatalf("schedulingv1 AddToScheme: %v", err)
	}

	h800RDMANode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "gn-h800-01",
			Labels: map[string]string{
				"nvidia.com/gpu.product":    "NVIDIA-H800",
				"kubeport.scclabs.dev/rdma": "true",
			},
		},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("128"),
				corev1.ResourceMemory:                 resource.MustParse("1024Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("128"),
				corev1.ResourceMemory:                 resource.MustParse("1024Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
		},
	}
	cpuNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-01"},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("32"),
				corev1.ResourceMemory: resource.MustParse("128Gi"),
			},
		},
	}
	controlPlane := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "cp-01",
			Labels: map[string]string{"node-role.kubernetes.io/control-plane": ""},
		},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("8"),
				corev1.ResourceMemory: resource.MustParse("32Gi"),
			},
		},
	}
	dedicatedNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "ded-h800-01",
			Labels: map[string]string{
				"nvidia.com/gpu.product": "NVIDIA-H800",
				wellknown.LabelNodePool:  "vip-pool",
			},
		},
		Status: h800RDMANode.Status,
	}

	fc := fake.NewClientBuilder().WithScheme(s).WithObjects(h800RDMANode, cpuNode, controlPlane, dedicatedNode).Build()
	r := &NodeHardwareProbeReconciler{Client: fc}
	for _, n := range []*corev1.Node{h800RDMANode, cpuNode, controlPlane, dedicatedNode} {
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: n.Name}}); err != nil {
			t.Fatalf("Reconcile %s: %v", n.Name, err)
		}
	}

	// Verify PriorityClasses created.
	for _, pcName := range []string{
		wellknown.PriorityInferHigh,
		wellknown.PriorityDevBox,
		wellknown.PriorityTrain,
		wellknown.PriorityTidalBatch,
		wellknown.PrioritySpotOpportunistic,
	} {
		var pc schedulingv1.PriorityClass
		if err := fc.Get(t.Context(), client.ObjectKey{Name: pcName}, &pc); err != nil {
			t.Fatalf("expected PriorityClass %s: %v", pcName, err)
		}
		if pcName == wellknown.PriorityTidalBatch && (pc.Value != -500 || pc.PreemptionPolicy == nil || *pc.PreemptionPolicy != corev1.PreemptLowerPriority) {
			t.Fatalf("unexpected tidal PriorityClass: %+v", pc)
		}
		if pcName == wellknown.PrioritySpotOpportunistic && (pc.Value != -1000 || pc.PreemptionPolicy == nil || *pc.PreemptionPolicy != corev1.PreemptNever) {
			t.Fatalf("unexpected spot PriorityClass: %+v", pc)
		}
	}

	// Verify normalized mutually-exclusive flavor labels on GPU RDMA and CPU nodes.
	var gotH800, gotCPU corev1.Node
	_ = fc.Get(t.Context(), client.ObjectKey{Name: "gn-h800-01"}, &gotH800)
	if gotH800.Labels[wellknown.LabelGPUModel] != "h800" ||
		gotH800.Labels[wellknown.LabelNetworkRDMA] != "true" ||
		gotH800.Labels[wellknown.LabelCapacityProvisioning] != wellknown.ProvisioningOnDemand {
		t.Fatalf("unexpected normalized labels on h800 node: %v", gotH800.Labels)
	}
	_ = fc.Get(t.Context(), client.ObjectKey{Name: "cpu-01"}, &gotCPU)
	if gotCPU.Labels[wellknown.LabelGPUModel] != wellknown.GPUModelCPU ||
		gotCPU.Labels[wellknown.LabelNetworkRDMA] != "false" ||
		gotCPU.Labels[wellknown.LabelCapacityProvisioning] != wellknown.ProvisioningOnDemand {
		t.Fatalf("unexpected normalized labels on cpu node: %v", gotCPU.Labels)
	}

	// Verify homogeneous pools created: elastic-h800-rdma and elastic-cpu.
	var h800Pool workspacev1alpha1.ResourcePool
	if err := fc.Get(t.Context(), client.ObjectKey{Name: "elastic-h800-rdma"}, &h800Pool); err != nil {
		t.Fatalf("expected elastic-h800-rdma: %v", err)
	}
	if !h800Pool.Spec.RDMAEnabled {
		t.Fatal("expected RDMAEnabled=true on elastic-h800-rdma")
	}
	for _, wantIT := range []string{"gpu-h800-rdma-1x", "gpu-h800-rdma-2x", "gpu-h800-rdma-4x", "gpu-h800-rdma-8x"} {
		var it workspacev1alpha1.InstanceType
		if err := fc.Get(t.Context(), client.ObjectKey{Name: wantIT}, &it); err != nil {
			t.Fatalf("expected RDMA InstanceType %s: %v", wantIT, err)
		}
		if !it.Spec.RDMA {
			t.Fatalf("expected %s Spec.RDMA=true", wantIT)
		}
	}
	var cpuPool workspacev1alpha1.ResourcePool
	if err := fc.Get(t.Context(), client.ObjectKey{Name: "elastic-cpu"}, &cpuPool); err != nil {
		t.Fatalf("expected elastic-cpu: %v", err)
	}

	// Verify control-plane and dedicated nodes were NOT tagged with auto-pool.
	var gotCP, gotDed corev1.Node
	_ = fc.Get(t.Context(), client.ObjectKey{Name: "cp-01"}, &gotCP)
	_ = fc.Get(t.Context(), client.ObjectKey{Name: "ded-h800-01"}, &gotDed)
	if gotCP.Labels[wellknown.LabelAutoPool] != "" || gotDed.Labels[wellknown.LabelAutoPool] != "" {
		t.Fatalf("control-plane or dedicated node must not receive auto-pool label: cp=%v ded=%v", gotCP.Labels, gotDed.Labels)
	}
}

func TestInstanceTypesUseAllocatableCPUAndMemory(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "gn-alloc",
			Labels: map[string]string{"nvidia.com/gpu.product": "NVIDIA-H100"},
		},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("64"),
				corev1.ResourceMemory:                 resource.MustParse("512Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("48"),
				corev1.ResourceMemory:                 resource.MustParse("400Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
		},
	}
	its := nodealloc.InstanceTypesForNode(node)
	var maxIT *workspacev1alpha1.InstanceType
	for _, it := range its {
		if it.Name == "gpu-h100-8x" {
			maxIT = it
			break
		}
	}
	if maxIT == nil {
		t.Fatal("expected gpu-h100-8x")
	}
	if maxIT.Spec.CPU != 48 || maxIT.Spec.Memory != "400Gi" {
		t.Fatalf("whole-node spec = %dC/%s, want Allocatable 48C/400Gi", maxIT.Spec.CPU, maxIT.Spec.Memory)
	}
}

func TestNodeHardwareProbeSkipsTidalNodes(t *testing.T) {
	s := workspaceTestScheme(t)
	if err := schedulingv1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	tidalByLifecycle := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "tidal-01",
			Labels: map[string]string{
				"nvidia.com/gpu.product":     "NVIDIA-H800",
				"kubeport.scclabs.dev/rdma":  "true",
				wellknown.LabelNodeLifecycle: wellknown.NodeLifecycleTidal,
			},
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("128"),
				corev1.ResourceMemory:                 resource.MustParse("1024Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
		},
	}
	tidalByPool := tidalByLifecycle.DeepCopy()
	tidalByPool.Name = "tidal-02"
	tidalByPool.Labels = map[string]string{
		"nvidia.com/gpu.product": "NVIDIA-H800",
		wellknown.LabelNodePool:  "tidal-h800-rdma",
	}

	fc := fake.NewClientBuilder().WithScheme(s).WithObjects(tidalByLifecycle, tidalByPool).Build()
	r := &NodeHardwareProbeReconciler{Client: fc}
	for _, n := range []*corev1.Node{tidalByLifecycle, tidalByPool} {
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: n.Name}}); err != nil {
			t.Fatalf("Reconcile %s: %v", n.Name, err)
		}
	}

	var pools workspacev1alpha1.ResourcePoolList
	if err := fc.List(t.Context(), &pools); err != nil {
		t.Fatal(err)
	}
	if len(pools.Items) != 0 {
		t.Fatalf("expected 0 auto elastic pools for tidal nodes, got %+v", pools.Items)
	}
	for _, name := range []string{"tidal-01", "tidal-02"} {
		var got corev1.Node
		_ = fc.Get(t.Context(), client.ObjectKey{Name: name}, &got)
		if got.Labels[wellknown.LabelAutoPool] != "" {
			t.Fatalf("tidal node %s must not receive auto-pool label, got %v", name, got.Labels)
		}
		if got.Labels[wellknown.LabelCapacityProvisioning] != wellknown.ProvisioningTidal || got.Labels[wellknown.LabelGPUModel] != "h800" {
			t.Fatalf("tidal node %s missing normalized tidal labels: %v", name, got.Labels)
		}
	}
}

func TestNodeHardwareProbeLabelsManualOnDemandPoolWithOverlappingSharedDevBox(t *testing.T) {
	s := workspaceTestScheme(t)
	if err := schedulingv1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	cpuShared := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-shared"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			Mode:         workspacev1alpha1.ResourcePoolModeSharedDevBox,
			BillingMode:  wellknown.BillingElastic,
			NodeSelector: map[string]string{"node-role.kubernetes.io/gpu": "true"},
		},
	}
	manualGPU := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "rtx5090-gpu"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			Mode:         workspacev1alpha1.ResourcePoolModeDedicated,
			BillingMode:  wellknown.BillingElastic,
			NodeSelector: map[string]string{"nvidia.com/gpu.product": "NVIDIA-GeForce-RTX-5090"},
		},
	}
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "gn-10-243-145-103",
			Labels: map[string]string{
				"node-role.kubernetes.io/gpu": "true",
				"nvidia.com/gpu.product":      "NVIDIA-GeForce-RTX-5090",
			},
		},
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{{Key: "scclabs.dev/vgpu", Effect: corev1.TaintEffectNoSchedule}},
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("128"),
				corev1.ResourceMemory:                 resource.MustParse("1007Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
				corev1.ResourceName("rdma/hca"):       resource.MustParse("100"),
			},
		},
	}

	fc := fake.NewClientBuilder().WithScheme(s).WithObjects(cpuShared, manualGPU, node).Build()
	r := &NodeHardwareProbeReconciler{Client: fc}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: node.Name}}); err != nil {
		t.Fatalf("Reconcile %s: %v", node.Name, err)
	}

	var got corev1.Node
	if err := fc.Get(t.Context(), client.ObjectKey{Name: node.Name}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Labels[wellknown.LabelGPUModel] != "5090" {
		t.Fatalf("%s = %q, want 5090", wellknown.LabelGPUModel, got.Labels[wellknown.LabelGPUModel])
	}
	if got.Labels[wellknown.LabelNetworkRDMA] != "true" {
		t.Fatalf("%s = %q, want true", wellknown.LabelNetworkRDMA, got.Labels[wellknown.LabelNetworkRDMA])
	}
	if got.Labels[wellknown.LabelCapacityProvisioning] != wellknown.ProvisioningOnDemand {
		t.Fatalf("%s = %q, want %s", wellknown.LabelCapacityProvisioning, got.Labels[wellknown.LabelCapacityProvisioning], wellknown.ProvisioningOnDemand)
	}
	if got.Labels[wellknown.LabelAutoPool] != "" {
		t.Fatalf("manual pool node must not receive auto-pool label, got %v", got.Labels)
	}
}
