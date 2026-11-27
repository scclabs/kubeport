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

package nodealloc

import (
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func h800Node(name string, extraLabels map[string]string) corev1.Node {
	l := map[string]string{"nvidia.com/gpu.product": "NVIDIA-H800"}
	for k, v := range extraLabels {
		l[k] = v
	}
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: l},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("64"),
				corev1.ResourceMemory:                 resource.MustParse("512Gi"),
				corev1.ResourceName("nvidia.com/gpu"): *resource.NewQuantity(8, resource.DecimalSI),
			},
		},
	}
}

func h800Flavor() *workspacev1alpha1.InstanceType {
	g := int32(8)
	return &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-h800-8x"},
		Spec: workspacev1alpha1.InstanceTypeSpec{
			CPU: 32, Memory: "256Gi", GPU: &g, GPUType: "NVIDIA-H800", IsResourceSpec: true,
		},
	}
}

func TestSelectIdleNodesRejectsBusyWorkloadAndGPUNodes(t *testing.T) {
	nodes := []corev1.Node{
		h800Node("busy-workload", map[string]string{wellknown.LabelAutoPool: "elastic-h800"}),
		h800Node("busy-gpu-unlabelled", map[string]string{wellknown.LabelAutoPool: "elastic-h800"}),
		h800Node("daemonset-only", map[string]string{wellknown.LabelAutoPool: "elastic-h800"}),
		h800Node("finished-pod", map[string]string{}),
		h800Node("dedicated-node", map[string]string{wellknown.LabelNodePool: "vip-pool"}),
	}
	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "devbox-a", Namespace: "acme",
				Labels: map[string]string{wellknown.LabelWorkloadKind: wellknown.WorkloadDevBox},
			},
			Spec:   corev1.PodSpec{NodeName: "busy-workload"},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "raw-gpu-pod", Namespace: "default"},
			Spec: corev1.PodSpec{
				NodeName: "busy-gpu-unlabelled",
				Containers: []corev1.Container{{
					Name: "c",
					Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
						corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
					}},
				}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "nvidia-plugin-ds", Namespace: "kube-system"},
			Spec:       corev1.PodSpec{NodeName: "daemonset-only"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "done-job", Namespace: "acme",
				Labels: map[string]string{wellknown.LabelWorkloadKind: wellknown.WorkloadTrain},
			},
			Spec:   corev1.PodSpec{NodeName: "finished-pod"},
			Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
	}

	got, err := SelectIdleNodes(nodes, pods, nil, h800Flavor(), 2)
	if err != nil {
		t.Fatalf("SelectIdleNodes: %v", err)
	}
	if len(got) != 2 || got[0] != "daemonset-only" || got[1] != "finished-pod" {
		t.Fatalf("selected = %v, want [daemonset-only finished-pod]", got)
	}

	if avail := CountIdleNodes(nodes, pods, nil, h800Flavor()); avail != 2 {
		t.Fatalf("CountIdleNodes = %d, want 2", avail)
	}

	_, err = SelectIdleNodes(nodes, pods, nil, h800Flavor(), 3)
	var capErr *CapacityError
	if !errors.As(err, &capErr) || capErr.Found != 2 || capErr.Needed != 3 {
		t.Fatalf("expected CapacityError(needed=3, found=2), got %v", err)
	}
}

func TestCPUOnlyFlavorNeverSelectsGPUNode(t *testing.T) {
	nodes := []corev1.Node{h800Node("n-gpu", nil)}
	cpuIT := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-32c64g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 16, Memory: "64Gi", IsResourceSpec: true},
	}
	if avail := CountIdleNodes(nodes, nil, nil, cpuIT); avail != 0 {
		t.Fatalf("CPU-only flavor matched %d GPU node(s), want 0", avail)
	}
}

func TestSelectIdleNodesExcludesTidalNodesAndSpotPools(t *testing.T) {
	tidalByLifecycle := h800Node("tidal-lifecycle", map[string]string{wellknown.LabelNodeLifecycle: wellknown.NodeLifecycleTidal})
	tidalByPool := h800Node("tidal-pool-node", map[string]string{"rack": "tidal-1"})
	spotNode := h800Node("spot-node", map[string]string{"tier": "cloud-spot"})
	residentNode := h800Node("resident-node", map[string]string{wellknown.LabelAutoPool: "elastic-h800"})

	pools := []workspacev1alpha1.ResourcePool{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "tidal-h800",
				Annotations: map[string]string{wellknown.AnnotationAutoManaged: "true"},
			},
			Spec: workspacev1alpha1.ResourcePoolSpec{
				NodeSelector: map[string]string{"rack": "tidal-1"},
				Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
					Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "cloud-spot",
				Annotations: map[string]string{wellknown.AnnotationAutoManaged: "true"},
			},
			Spec: workspacev1alpha1.ResourcePoolSpec{
				NodeSelector: map[string]string{"tier": "cloud-spot"},
				BillingMode:  wellknown.BillingSpot,
			},
		},
	}

	got, err := SelectIdleNodes([]corev1.Node{tidalByLifecycle, tidalByPool, spotNode, residentNode}, nil, pools, h800Flavor(), 1)
	if err != nil {
		t.Fatalf("SelectIdleNodes: %v", err)
	}
	if len(got) != 1 || got[0] != "resident-node" {
		t.Fatalf("selected = %v, want only [resident-node]", got)
	}
	if avail := CountIdleNodes([]corev1.Node{tidalByLifecycle, tidalByPool, spotNode, residentNode}, nil, pools, h800Flavor()); avail != 1 {
		t.Fatalf("CountIdleNodes = %d, want 1", avail)
	}
}

func TestNodeWarmingReadyChecksGPUAndRDMA(t *testing.T) {
	rdmaPool := &workspacev1alpha1.ResourcePool{
		Spec: workspacev1alpha1.ResourcePoolSpec{RDMAEnabled: true},
	}
	n := h800Node("warm-1", nil)
	if NodeWarmingReady(&n, rdmaPool) {
		t.Fatal("expected NodeWarmingReady=false before RDMA is advertised")
	}
	n.Labels["kubeport.scclabs.dev/rdma"] = "true"
	if !NodeWarmingReady(&n, rdmaPool) {
		t.Fatal("expected NodeWarmingReady=true once Ready, GPU, and RDMA are present")
	}
	n.Status.Allocatable[corev1.ResourceName("nvidia.com/gpu")] = resource.MustParse("0")
	if n.Status.Capacity != nil {
		n.Status.Capacity[corev1.ResourceName("nvidia.com/gpu")] = resource.MustParse("0")
	}
	if NodeWarmingReady(&n, rdmaPool) {
		t.Fatal("expected NodeWarmingReady=false while GPU device plugin reports 0 GPUs")
	}
}

func TestInstanceTypesForNodeRDMAAwareNamingAndFlag(t *testing.T) {
	rdmaNode := h800Node("gn-rdma", map[string]string{"kubeport.scclabs.dev/rdma": "true"})
	rdmaITs := InstanceTypesForNode(&rdmaNode)
	if len(rdmaITs) != 4 {
		t.Fatalf("expected 4 RDMA slices (1,2,4,8), got %d", len(rdmaITs))
	}
	if rdmaITs[0].Name != "gpu-h800-rdma-1x" || !rdmaITs[0].Spec.RDMA || rdmaITs[0].Spec.IsResourceSpec {
		t.Fatalf("unexpected RDMA 1x slice: %+v %+v", rdmaITs[0].Name, rdmaITs[0].Spec)
	}
	if rdmaITs[3].Name != "gpu-h800-rdma-8x" || !rdmaITs[3].Spec.RDMA || !rdmaITs[3].Spec.IsResourceSpec {
		t.Fatalf("unexpected RDMA 8x slice: %+v %+v", rdmaITs[3].Name, rdmaITs[3].Spec)
	}

	plainNode := h800Node("gn-plain", nil)
	plainITs := InstanceTypesForNode(&plainNode)
	if len(plainITs) != 4 {
		t.Fatalf("expected 4 non-RDMA slices, got %d", len(plainITs))
	}
	if plainITs[0].Name != "gpu-h800-1x" || plainITs[0].Spec.RDMA {
		t.Fatalf("unexpected non-RDMA 1x slice: %+v %+v", plainITs[0].Name, plainITs[0].Spec)
	}
	if plainITs[3].Name != "gpu-h800-8x" || plainITs[3].Spec.RDMA || !plainITs[3].Spec.IsResourceSpec {
		t.Fatalf("unexpected non-RDMA 8x slice: %+v %+v", plainITs[3].Name, plainITs[3].Spec)
	}
}
