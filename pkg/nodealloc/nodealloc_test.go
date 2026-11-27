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
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
	if rdmaITs[0].Name != "gpu-h800-rdma-1x" || !rdmaITs[0].Spec.RDMA {
		t.Fatalf("unexpected RDMA 1x slice: %+v %+v", rdmaITs[0].Name, rdmaITs[0].Spec)
	}
	if rdmaITs[3].Name != "gpu-h800-rdma-8x" || !rdmaITs[3].Spec.RDMA {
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
	if plainITs[3].Name != "gpu-h800-8x" || plainITs[3].Spec.RDMA {
		t.Fatalf("unexpected non-RDMA 8x slice: %+v %+v", plainITs[3].Name, plainITs[3].Spec)
	}
}
