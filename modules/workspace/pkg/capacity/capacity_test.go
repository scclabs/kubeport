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

package capacity

import (
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func makeH800Node(name string) corev1.Node {
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			Labels: map[string]string{
				wellknown.LabelGPUModel:             "h800",
				wellknown.LabelNetworkRDMA:          "true",
				wellknown.LabelCapacityProvisioning: wellknown.ProvisioningOnDemand,
			},
		},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			Allocatable: corev1.ResourceList{
				corev1.ResourceName("nvidia.com/gpu"): *resource.NewQuantity(8, resource.DecimalSI),
			},
		},
	}
}

func TestComputeClusterCapacityHotSpareAndFaultDegradation(t *testing.T) {
	opts := ClusterCapacityOptions{DefaultHotSpareNodes: 1}
	workspaces := []workspacev1alpha1.Workspace{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "ws-alpha"},
			Spec: workspacev1alpha1.WorkspaceSpec{
				ComputeQuotas: []workspacev1alpha1.WorkspaceComputeQuota{
					{GPUModel: "h800", RDMA: true, GuaranteedGPUs: 16},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "ws-beta"},
			Spec: workspacev1alpha1.WorkspaceSpec{
				ComputeQuotas: []workspacev1alpha1.WorkspaceComputeQuota{
					{GPUModel: "h800", RDMA: true, GuaranteedGPUs: 8},
				},
			},
		},
	}

	// 4 nodes * 8 GPUs = 32 GPUs; 1 hot-spare node (8 GPUs); sum guarantees = 24 -> Ready, 0 elastic, 0 shortfall.
	nodes := []corev1.Node{
		makeH800Node("n1"),
		makeH800Node("n2"),
		makeH800Node("n3"),
		makeH800Node("n4"),
	}
	res := ComputeClusterCapacity(opts, nodes, nil, workspaces)
	if res.Phase != "Ready" || !res.InvariantHeld || len(res.Flavors) != 1 {
		t.Fatalf("4-node Ready check failed: %+v", res)
	}
	fl := res.Flavors[0]
	if fl.SchedulableGPUs != 32 || fl.HotSpareGPUs != 8 || fl.ReservedWorkspaceGPUs != 24 || fl.EffectiveCohortGPUs != 0 {
		t.Fatalf("unexpected 4-node flavor status: %+v", fl)
	}

	// Add 1 more node -> 40 healthy GPUs -> 8 GPUs elastic & sellable headroom!
	nodes = append(nodes, makeH800Node("n5"))
	res5 := ComputeClusterCapacity(opts, nodes, nil, workspaces)
	if res5.Phase != "Ready" || res5.Flavors[0].EffectiveCohortGPUs != 8 || res5.Flavors[0].SellableGuaranteeGPUs != 8 {
		t.Fatalf("5-node elastic check failed: %+v", res5)
	}

	// Lose 2 nodes out of 5 -> 24 healthy GPUs (breaches 8-GPU hot spare, still covers 24 reserved) -> Degraded, elastic=0.
	nodes[0].Status.Conditions[0].Status = corev1.ConditionFalse
	nodes[1].Spec.Unschedulable = true
	resDeg := ComputeClusterCapacity(opts, nodes, nil, workspaces)
	if resDeg.Phase != "Degraded" || !resDeg.InvariantHeld || resDeg.Flavors[0].EffectiveCohortGPUs != 0 || resDeg.Flavors[0].DegradedShortfallGPUs != 8 {
		t.Fatalf("degraded check failed: %+v", resDeg)
	}

	// Lose 3rd node -> 16 healthy GPUs < 24 reserved -> Oversubscribed, InvariantHeld=false.
	nodes[2].Status.Conditions[0].Status = corev1.ConditionFalse
	resOver := ComputeClusterCapacity(opts, nodes, nil, workspaces)
	if resOver.Phase != "Oversubscribed" || resOver.InvariantHeld || resOver.Flavors[0].DegradedShortfallGPUs != 8 {
		t.Fatalf("oversubscribed check failed: %+v", resOver)
	}
}

func TestComputeClusterCapacityTidalIaaSSpotAndSubQueues(t *testing.T) {
	pools := []workspacev1alpha1.ResourcePool{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "h800-rdma-tidal"},
			Spec: workspacev1alpha1.ResourcePoolSpec{
				GPUModel:     "h800",
				RDMAEnabled:  true,
				Provisioning: wellknown.ProvisioningTidal,
				Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal},
			},
			Status: workspacev1alpha1.ResourcePoolStatus{
				AvailabilityState: workspacev1alpha1.ResourcePoolAvailabilityStateOnline,
				SchedulableNodes:  4,
				SchedulableGPU:    32,
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "h800-rdma-iaas-spot"},
			Spec: workspacev1alpha1.ResourcePoolSpec{
				GPUModel:       "h800",
				RDMAEnabled:    true,
				Provisioning:   wellknown.ProvisioningIaaSSpot,
				IaaSCapGPUs:    32,
				AdmissionCheck: "kueue-spot-check",
			},
		},
	}
	nodes := []corev1.Node{makeH800Node("od-1")}
	res := ComputeClusterCapacity(ClusterCapacityOptions{}, nodes, pools, nil)
	byFlavor := map[string]FlavorStatus{}
	for _, fl := range res.Flavors {
		byFlavor[fl.Flavor] = fl
	}
	if byFlavor["h800-rdma-tidal"].EffectiveCohortGPUs != 32 {
		t.Fatalf("online tidal EffectiveCohortGPUs = %d, want 32", byFlavor["h800-rdma-tidal"].EffectiveCohortGPUs)
	}
	if byFlavor["h800-rdma-iaas-spot"].EffectiveCohortGPUs != 32 {
		t.Fatalf("iaas spot EffectiveCohortGPUs = %d, want 32", byFlavor["h800-rdma-iaas-spot"].EffectiveCohortGPUs)
	}

	// PreDrain zeroes tidal effective quota immediately even before nodes vanish.
	pools[0].Status.AvailabilityState = workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain
	resPreDrain := ComputeClusterCapacity(ClusterCapacityOptions{}, nodes, pools, nil)
	for _, fl := range resPreDrain.Flavors {
		if fl.Flavor == "h800-rdma-tidal" && fl.EffectiveCohortGPUs != 0 {
			t.Fatalf("PreDrain tidal EffectiveCohortGPUs = %d, want 0", fl.EffectiveCohortGPUs)
		}
	}

	zero := int32(0)
	borrow32 := int32(32)
	allow := true
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-alpha"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			ComputeQuotas: []workspacev1alpha1.WorkspaceComputeQuota{
				{GPUModel: "h800", RDMA: true, GuaranteedGPUs: 16, BorrowLimitGPUs: &borrow32, LendingLimitGPUs: &zero},
			},
			SpotQuota: &workspacev1alpha1.WorkspaceSpotQuota{
				Enabled:             &allow,
				AllowTidal:          &allow,
				AllowIaaSSpot:       &allow,
				BorrowLimitByFlavor: map[string]int32{"h800-rdma": 16},
			},
			SubQueues: []workspacev1alpha1.WorkspaceSubQueue{
				{
					Name:                "eval",
					DisplayName:         "Eval Queue",
					QueueClass:          "OnDemand",
					BorrowLimitByFlavor: map[string]int32{"h800-rdma": 4},
				},
			},
		},
	}
	qs := BuildWorkspaceQueues(ws, &res, pools)
	if len(qs) != 3 {
		t.Fatalf("expected 3 workspace queues (ondemand, spot, eval), got %d", len(qs))
	}
	if qs[0].Name != "ondemand" || qs[0].QueueClass != "OnDemand" || *qs[0].BorrowMaxPriorityThreshold != -100 {
		t.Fatalf("unexpected ondemand queue: %+v", qs[0])
	}
	if qs[0].Flavors[0].NominalGPU != 16 || *qs[0].Flavors[0].LendingLimit != 0 {
		t.Fatalf("unexpected ondemand flavor quotas: %+v", qs[0].Flavors[0])
	}
	if qs[1].Name != "spot" || qs[1].QueueClass != "Spot" || len(qs[1].Flavors) != 3 {
		t.Fatalf("unexpected spot queue: %+v", qs[1])
	}
	gotOrder := fmt.Sprintf("%s,%s,%s", qs[1].Flavors[0].Name, qs[1].Flavors[1].Name, qs[1].Flavors[2].Name)
	if gotOrder != "h800-rdma-ondemand,h800-rdma-tidal,h800-rdma-iaas-spot" {
		t.Fatalf("spot waterfall order = %s", gotOrder)
	}
	if len(qs[1].AdmissionChecks) != 1 || qs[1].AdmissionChecks[0] != "kueue-spot-check" {
		t.Fatalf("spot admission checks = %v", qs[1].AdmissionChecks)
	}
	if qs[2].Name != "eval" || qs[2].QueueClass != "OnDemand" || *qs[2].Flavors[0].BorrowLimitPtr != 4 {
		t.Fatalf("unexpected subqueue eval: %+v", qs[2])
	}
}

func makeRTX5090RDMANode(name string) corev1.Node {
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			Labels: map[string]string{
				"node-role.kubernetes.io/gpu": "true",
				"nvidia.com/gpu.product":      "NVIDIA-GeForce-RTX-5090",
			},
		},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			Allocatable: corev1.ResourceList{
				corev1.ResourceName("nvidia.com/gpu"): *resource.NewQuantity(8, resource.DecimalSI),
				corev1.ResourceName("rdma/hca"):       *resource.NewQuantity(100, resource.DecimalSI),
			},
		},
	}
}

func TestOverlappingSharedDevBoxAndManualGPUPools(t *testing.T) {
	pools := []workspacev1alpha1.ResourcePool{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "cpu-shared"},
			Spec: workspacev1alpha1.ResourcePoolSpec{
				Provisioning: wellknown.ProvisioningSharedDevBox,
				NodeSelector: map[string]string{"node-role.kubernetes.io/gpu": "true"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "rtx5090-gpu"},
			Spec: workspacev1alpha1.ResourcePoolSpec{
				Provisioning: wellknown.ProvisioningOnDemand,
				NodeSelector: map[string]string{"nvidia.com/gpu.product": "NVIDIA-GeForce-RTX-5090"},
			},
		},
	}
	nodes := []corev1.Node{
		makeRTX5090RDMANode("gn-103"),
		makeRTX5090RDMANode("gn-105"),
		makeRTX5090RDMANode("gn-106"),
	}

	res := ComputeClusterCapacity(ClusterCapacityOptions{DefaultHotSpareNodes: 1}, nodes, pools, nil)
	if res.Phase != "Ready" || !res.InvariantHeld {
		t.Fatalf("unexpected cluster capacity result: %+v", res)
	}
	if len(res.Flavors) != 1 || res.Flavors[0].Flavor != "5090-rdma-ondemand" {
		t.Fatalf("expected single 5090-rdma-ondemand flavor, got %+v", res.Flavors)
	}
	fl := res.Flavors[0]
	if fl.HealthyNodes != 3 || fl.SchedulableGPUs != 24 || fl.HotSpareGPUs != 8 || fl.EffectiveCohortGPUs != 16 {
		t.Fatalf("unexpected 5090-rdma-ondemand capacity: %+v", fl)
	}

	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "demo"}}
	qs := BuildWorkspaceQueues(ws, &res, pools)
	if len(qs) != 2 {
		t.Fatalf("expected 2 workspace queues, got %d", len(qs))
	}
	for _, q := range qs {
		if len(q.Flavors) != 1 || q.Flavors[0].Name != "5090-rdma-ondemand" {
			t.Fatalf("queue %s expected only 5090-rdma-ondemand flavor, got %+v", q.Name, q.Flavors)
		}
	}
}
