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

package kubeutil

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func TestPlacementForMergesPoolAndInstanceType(t *testing.T) {
	pool := &workspacev1alpha1.ResourcePoolSpec{
		NodeSelector: map[string]string{"pool": "h800", "zone": "az1"},
		Taints: []workspacev1alpha1.ResourcePoolTaint{
			{Key: "dedicated", Value: "h800", Effect: "NoSchedule"},
		},
	}
	it := &workspacev1alpha1.InstanceTypeSpec{
		NodeSelector: map[string]string{"gpu": "h800"},
		Toleration:   &workspacev1alpha1.InstanceTypeToleration{Key: "nvidia.com/gpu", Operator: "Exists", Effect: "NoSchedule"},
	}

	sel, tols := PlacementFor(pool, it)
	if sel["pool"] != "h800" || sel["zone"] != "az1" || sel["gpu"] != "h800" {
		t.Fatalf("unexpected selector: %v", sel)
	}
	if len(tols) != 2 {
		t.Fatalf("expected 2 tolerations, got %d: %+v", len(tols), tols)
	}
}

func TestValidatePoolAccess(t *testing.T) {
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec:       workspacev1alpha1.WorkspaceSpec{ResourcePools: []string{"shared-a"}},
	}
	dedicatedPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "dedicated-acme"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			Mode:                  workspacev1alpha1.ResourcePoolModeSharedDevBox,
			NodeSelector:          map[string]string{wellknown.LabelNodePool: "dedicated-acme"},
			ReservedForWorkspaces: []string{"acme"},
		},
	}
	otherDedicatedPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "pool-b"},
		Spec:       workspacev1alpha1.ResourcePoolSpec{ReservedForWorkspaces: []string{"other"}},
	}
	sharedAllowed := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "shared-a"},
	}
	sharedDenied := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "shared-b"},
	}
	spotPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "cloud-spot"},
		Spec:       workspacev1alpha1.ResourcePoolSpec{BillingMode: wellknown.BillingSpot},
	}

	// Dedicated pool authorizes listed workspaces even without listing it in Workspace.spec.resourcePools.
	if err := ValidatePoolAccess(ws, dedicatedPool, wellknown.WorkloadDevBox); err != nil {
		t.Fatalf("devbox on dedicated pool should pass via ReservedForWorkspaces: %v", err)
	}
	if err := ValidatePoolAccess(ws, dedicatedPool, ""); err != nil {
		t.Fatalf("queue access on dedicated SharedDevBox pool should pass when workloadKind is empty: %v", err)
	}
	if err := ValidatePoolAccess(ws, dedicatedPool, wellknown.WorkloadTrain); err == nil {
		t.Fatal("train on SharedDevBox pool must be rejected")
	}
	if err := ValidatePoolAccess(ws, otherDedicatedPool, wellknown.WorkloadDevBox); err == nil {
		t.Fatal("unauthorized dedicated workspace pool must be rejected")
	}
	if err := ValidatePoolAccess(ws, sharedAllowed, wellknown.WorkloadTrain); err != nil {
		t.Fatalf("allowlisted shared pool should pass: %v", err)
	}
	if err := ValidatePoolAccess(ws, sharedDenied, wellknown.WorkloadTrain); err == nil {
		t.Fatal("shared pool outside Workspace.spec.resourcePools allowlist must be rejected")
	}
	openWS := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "open-ws"}}
	if err := ValidatePoolAccess(nil, spotPool, wellknown.WorkloadInfer); err == nil {
		t.Fatal("infer workload without workspace must be rejected")
	}
	if err := ValidatePoolAccess(nil, spotPool, wellknown.WorkloadTrain); err == nil {
		t.Fatal("train workload without workspace must be rejected")
	}
	if err := ValidatePoolAccess(openWS, spotPool, wellknown.WorkloadInfer); err == nil {
		t.Fatal("infer workload on spot-billed node pool must be rejected")
	}
	if err := ValidatePoolAccessWithOptions(openWS, spotPool, wellknown.WorkloadInfer, true); err != nil {
		t.Fatalf("infer workload with allowPreemptible=true on spot pool should be allowed: %v", err)
	}
	if err := ValidatePoolAccess(openWS, spotPool, wellknown.WorkloadTrain); err != nil {
		t.Fatalf("train workload on spot-billed node pool should be allowed: %v", err)
	}

	tidalPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-h800-rdma"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			NodeSelector: map[string]string{wellknown.LabelNodePool: "tidal-h800-rdma"},
			BillingMode:  wellknown.BillingElastic,
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
				Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
			},
		},
	}
	if err := ValidatePoolAccess(openWS, tidalPool, wellknown.WorkloadDevBox); err == nil {
		t.Fatal("devbox on default tidal pool must be rejected")
	}
	if err := ValidatePoolAccess(openWS, tidalPool, wellknown.WorkloadSandbox); err == nil {
		t.Fatal("sandbox on default tidal pool must be rejected")
	}
	if err := ValidatePoolAccess(openWS, tidalPool, wellknown.WorkloadInfer); err == nil {
		t.Fatal("non-preemptible infer on tidal pool must be rejected")
	}
	if err := ValidatePoolAccessWithOptions(openWS, tidalPool, wellknown.WorkloadInfer, true); err != nil {
		t.Fatalf("preemptible infer on tidal pool should be allowed: %v", err)
	}
	if err := ValidatePoolAccess(openWS, tidalPool, wellknown.WorkloadTrain); err != nil {
		t.Fatalf("train on tidal pool should be allowed: %v", err)
	}
	if err := ValidatePoolAccess(openWS, tidalPool, wellknown.WorkloadRL); err != nil {
		t.Fatalf("rl on tidal pool should be allowed: %v", err)
	}

	// Custom allowedWorkloads list is respected.
	tidalCustom := tidalPool.DeepCopy()
	tidalCustom.Spec.Availability.AllowedWorkloads = []string{wellknown.WorkloadDevBox, wellknown.WorkloadTrain}
	if err := ValidatePoolAccess(openWS, tidalCustom, wellknown.WorkloadDevBox); err != nil {
		t.Fatalf("explicitly allowed devbox on custom tidal pool should pass: %v", err)
	}
	if err := ValidatePoolAccess(openWS, tidalCustom, wellknown.WorkloadRL); err == nil {
		t.Fatal("rl not in custom allowedWorkloads must be rejected")
	}
}

func TestEffectivePoolSpecAddsDedicatedTaintAndToleration(t *testing.T) {
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-pro-h800"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			NodeSelector:          map[string]string{wellknown.LabelNodePool: "ws-pro-h800"},
			ReservedForWorkspaces: []string{"ws-pro"},
		},
	}
	eff := EffectivePoolSpec(pool)
	if len(eff.Taints) != 1 {
		t.Fatalf("expected 1 dedicated taint, got %+v", eff.Taints)
	}
	if eff.Taints[0].Key != wellknown.TaintDedicatedPool || eff.Taints[0].Value != "ws-pro-h800" || eff.Taints[0].Effect != "NoSchedule" {
		t.Fatalf("unexpected dedicated taint: %+v", eff.Taints[0])
	}
	if len(pool.Spec.Taints) != 0 {
		t.Fatal("EffectivePoolSpec must not mutate original pool spec")
	}
	_, tols := PlacementFor(eff, nil)
	if len(tols) != 1 || tols[0].Key != wellknown.TaintDedicatedPool || tols[0].Value != "ws-pro-h800" || tols[0].Effect != corev1.TaintEffectNoSchedule {
		t.Fatalf("expected dedicated toleration from PlacementFor, got %+v", tols)
	}

	autoPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "auto-pro-h800"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			AutoAllocate:          &workspacev1alpha1.ResourcePoolAutoAllocate{InstanceType: "gpu-h800-8x", NodeCount: 2},
			ReservedForWorkspaces: []string{"ws-pro"},
		},
	}
	autoEff := EffectivePoolSpec(autoPool)
	if autoEff.NodeSelector[wellknown.LabelNodePool] != "auto-pro-h800" {
		t.Fatalf("expected synthesized nodeSelector on AutoAllocate pool, got %+v", autoEff.NodeSelector)
	}
	if len(autoEff.Taints) != 1 || autoEff.Taints[0].Key != wellknown.TaintDedicatedPool {
		t.Fatalf("expected dedicated taint on AutoAllocate pool, got %+v", autoEff.Taints)
	}

	tidalPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-h800-rdma"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			NodeSelector: map[string]string{wellknown.LabelNodePool: "tidal-h800-rdma"},
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
				Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
			},
		},
	}
	tidalEff := EffectivePoolSpec(tidalPool)
	if len(tidalEff.Taints) != 1 || tidalEff.Taints[0].Key != wellknown.TaintTidalPool || tidalEff.Taints[0].Value != "tidal-h800-rdma" {
		t.Fatalf("expected tidal taint on Tidal pool, got %+v", tidalEff.Taints)
	}
	_, tidalTols := PlacementFor(tidalEff, nil)
	if len(tidalTols) != 1 || tidalTols[0].Key != wellknown.TaintTidalPool || tidalTols[0].Value != "tidal-h800-rdma" {
		t.Fatalf("expected tidal toleration from PlacementFor, got %+v", tidalTols)
	}
}

func TestApplyWorkloadQoSOrthogonalWithTidalPool(t *testing.T) {
	residentPool := &workspacev1alpha1.ResourcePoolSpec{
		BillingMode: wellknown.BillingElastic,
		Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
			Kind: workspacev1alpha1.ResourcePoolAvailabilityAlwaysOn,
		},
	}
	tidalPool := &workspacev1alpha1.ResourcePoolSpec{
		BillingMode: wellknown.BillingElastic,
		Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
			Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
		},
	}

	// 1. AlwaysOn + preemptible=false -> kp-train + elastic
	p1 := &corev1.Pod{}
	ApplyWorkloadQoSWithDefault(p1, residentPool, "", wellknown.PriorityTrain, false)
	if p1.Spec.PriorityClassName != wellknown.PriorityTrain || p1.Labels[wellknown.LabelBillingMode] != wellknown.BillingElastic {
		t.Fatalf("AlwaysOn non-preemptible = priority:%q labels:%v", p1.Spec.PriorityClassName, p1.Labels)
	}

	// 2. AlwaysOn + preemptible=true -> kp-spot-opportunistic + spot
	p2 := &corev1.Pod{}
	ApplyWorkloadQoSWithDefault(p2, residentPool, "", wellknown.PriorityTrain, true)
	if p2.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic || p2.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot {
		t.Fatalf("AlwaysOn spot = priority:%q labels:%v", p2.Spec.PriorityClassName, p2.Labels)
	}

	// 3. Tidal + preemptible=false -> kp-train + elastic (NOT collapsed into spot priority!)
	p3 := &corev1.Pod{}
	ApplyWorkloadQoSWithDefault(p3, tidalPool, "", wellknown.PriorityTrain, false)
	if p3.Spec.PriorityClassName != wellknown.PriorityTrain || p3.Labels[wellknown.LabelBillingMode] != wellknown.BillingElastic {
		t.Fatalf("Tidal non-preemptible = priority:%q labels:%v", p3.Spec.PriorityClassName, p3.Labels)
	}

	// 4. Tidal + preemptible=true -> kp-spot-opportunistic + spot
	p4 := &corev1.Pod{}
	ApplyWorkloadQoSWithDefault(p4, tidalPool, "", wellknown.PriorityTrain, true)
	if p4.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic || p4.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot {
		t.Fatalf("Tidal spot = priority:%q labels:%v", p4.Spec.PriorityClassName, p4.Labels)
	}
}

func TestApplyWorkloadQoS(t *testing.T) {
	elasticPool := &workspacev1alpha1.ResourcePoolSpec{BillingMode: wellknown.BillingElastic}
	subPool := &workspacev1alpha1.ResourcePoolSpec{BillingMode: wellknown.BillingSubscription}

	// Regular workload inherits pool billingMode and leaves PriorityClassName empty when unspecified.
	p1 := &corev1.Pod{}
	ApplyWorkloadQoS(p1, subPool, "", false)
	if p1.Labels[wellknown.LabelBillingMode] != wellknown.BillingSubscription || p1.Spec.PriorityClassName != "" {
		t.Fatalf("regular pod QoS = labels:%v priority:%q", p1.Labels, p1.Spec.PriorityClassName)
	}

	// Preemptible workload overrides billing-mode to spot and assigns kp-spot-opportunistic.
	p2 := &corev1.Pod{}
	ApplyWorkloadQoS(p2, elasticPool, "", true)
	if p2.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot || p2.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic {
		t.Fatalf("spot pod QoS = labels:%v priority:%q", p2.Labels, p2.Spec.PriorityClassName)
	}

	// Explicit priority overrides default spot class while preserving spot billing.
	p3 := &corev1.Pod{}
	ApplyWorkloadQoS(p3, elasticPool, "custom-prio", true)
	if p3.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot || p3.Spec.PriorityClassName != "custom-prio" {
		t.Fatalf("explicit priority pod QoS = labels:%v priority:%q", p3.Labels, p3.Spec.PriorityClassName)
	}
}

func TestPodShmAndDNS(t *testing.T) {
	pod := Pod(&PodOptions{
		Name:      "worker-0",
		Namespace: "acme",
		Image:     "pytorch:2.4",
		Hostname:  "worker-0",
		Subdomain: "job-master",
		EnableShm: true,
		Resources: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("8Gi"),
		},
	})
	if pod.Spec.Hostname != "worker-0" || pod.Spec.Subdomain != "job-master" {
		t.Fatalf("hostname/subdomain not propagated: %s / %s", pod.Spec.Hostname, pod.Spec.Subdomain)
	}
	var foundVol bool
	for _, v := range pod.Spec.Volumes {
		if v.Name == "dshm" && v.EmptyDir != nil && v.EmptyDir.Medium == corev1.StorageMediumMemory {
			if v.EmptyDir.SizeLimit == nil || v.EmptyDir.SizeLimit.Value() != 4<<30 {
				t.Fatalf("expected 4Gi shm sizeLimit, got %v", v.EmptyDir.SizeLimit)
			}
			foundVol = true
		}
	}
	if !foundVol {
		t.Fatal("expected dshm memory emptyDir volume")
	}
	var foundMount bool
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.Name == "dshm" && m.MountPath == "/dev/shm" {
			foundMount = true
		}
	}
	if !foundMount {
		t.Fatal("expected /dev/shm mount on main container")
	}
}

func TestExcludeNodesAffinity(t *testing.T) {
	aff := ExcludeNodesAffinity(nil, []string{"node-bad-1", "node-bad-2"})
	if aff == nil || aff.NodeAffinity == nil || aff.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		t.Fatal("expected required node affinity")
	}
	terms := aff.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) != 1 || len(terms[0].MatchExpressions) != 1 {
		t.Fatalf("unexpected terms: %+v", terms)
	}
	expr := terms[0].MatchExpressions[0]
	if expr.Key != corev1.LabelHostname || expr.Operator != corev1.NodeSelectorOpNotIn || len(expr.Values) != 2 {
		t.Fatalf("unexpected expr: %+v", expr)
	}
}

func TestHardwareNodeSelectorAndPlacementForQueue(t *testing.T) {
	gpus := int32(8)
	itGPU := &workspacev1alpha1.InstanceTypeSpec{
		GPUType:      "NVIDIA H800",
		GPU:          &gpus,
		RDMA:         true,
		NodeSelector: map[string]string{"topology.kubernetes.io/zone": "az1"},
		Toleration:   &workspacev1alpha1.InstanceTypeToleration{Key: "nvidia.com/gpu", Operator: "Exists", Effect: "NoSchedule"},
	}

	hw := HardwareNodeSelector(itGPU)
	if hw[wellknown.LabelGPUModel] != "h800" || hw[wellknown.LabelNetworkRDMA] != "true" {
		t.Fatalf("unexpected HardwareNodeSelector: %v", hw)
	}
	if _, hasProv := hw[wellknown.LabelCapacityProvisioning]; hasProv {
		t.Fatalf("HardwareNodeSelector must never set capacity.scclabs.dev/provisioning: %v", hw)
	}

	sel, tols := PlacementForQueue(nil, itGPU, wellknown.QueueOnDemand)
	if sel[wellknown.LabelGPUModel] != "h800" || sel[wellknown.LabelNetworkRDMA] != "true" || sel["topology.kubernetes.io/zone"] != "az1" {
		t.Fatalf("unexpected PlacementForQueue selector: %v", sel)
	}
	if _, hasProv := sel[wellknown.LabelCapacityProvisioning]; hasProv {
		t.Fatalf("PlacementForQueue must omit provisioning label: %v", sel)
	}
	if len(tols) != 1 || tols[0].Key != "nvidia.com/gpu" {
		t.Fatalf("expected instance type toleration preserved, got %+v", tols)
	}

	itCPU := &workspacev1alpha1.InstanceTypeSpec{CPU: 8}
	hwCPU := HardwareNodeSelector(itCPU)
	if hwCPU[wellknown.LabelGPUModel] != wellknown.GPUModelCPU || hwCPU[wellknown.LabelNetworkRDMA] != "false" {
		t.Fatalf("unexpected CPU HardwareNodeSelector: %v", hwCPU)
	}

	// Legacy pass-through when pool != nil or queueName == "".
	pool := &workspacev1alpha1.ResourcePoolSpec{NodeSelector: map[string]string{"pool": "legacy"}}
	selLegacy, _ := PlacementForQueue(pool, itGPU, wellknown.QueueOnDemand)
	if selLegacy["pool"] != "legacy" {
		t.Fatalf("expected pool pass-through when pool != nil, got %v", selLegacy)
	}
	if _, hasModel := selLegacy[wellknown.LabelGPUModel]; hasModel {
		t.Fatalf("did not expect synthesized hardware selector when explicit pool is set: %v", selLegacy)
	}
}

func TestResolveDefaultQueueAndValidateQueueAdmission(t *testing.T) {
	if got := ResolveDefaultQueue("custom", true, true, true); got != "custom" {
		t.Fatalf("explicit queue must win, got %q", got)
	}
	if got := ResolveDefaultQueue("", true, true, true); got != wellknown.QueueSpot {
		t.Fatalf("preemptible should default to spot, got %q", got)
	}
	if got := ResolveDefaultQueue("", false, true, true); got != wellknown.QueueOnDemand {
		t.Fatalf("non-preemptible should default to ondemand, got %q", got)
	}
	if got := ResolveDefaultQueue("", false, false, true); got != "" {
		t.Fatalf("expected empty when workspace has no ondemand queue, got %q", got)
	}

	if err := ValidateQueueAdmission(wellknown.WorkloadDevBox, wellknown.QueueSpot, true); err == nil {
		t.Fatal("devbox must be rejected on spot queue")
	}
	if err := ValidateQueueAdmission(wellknown.WorkloadInfer, wellknown.QueueSpot, false); err == nil {
		t.Fatal("non-preemptible infer must be rejected on spot queue")
	}
	if err := ValidateQueueAdmission(wellknown.WorkloadInfer, wellknown.QueueSpot, true); err != nil {
		t.Fatalf("preemptible infer should be allowed on spot queue: %v", err)
	}
	if err := ValidateQueueAdmission(wellknown.WorkloadTrain, wellknown.QueueSpot, false); err != nil {
		t.Fatalf("train should be allowed on spot queue: %v", err)
	}
}

func TestEnforceQueueQoS(t *testing.T) {
	// Spot clamps high priority to PrioritySpotOpportunistic.
	p1 := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "w1"}}
	EnforceQueueQoS(p1, nil, wellknown.QueueSpot, wellknown.PriorityInferHigh, wellknown.PriorityTrain, false)
	if p1.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic {
		t.Fatalf("spot priority = %q, want %s", p1.Spec.PriorityClassName, wellknown.PrioritySpotOpportunistic)
	}
	if p1.Labels[wellknown.LabelQueueClass] != wellknown.QueueClassSpot || p1.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot {
		t.Fatalf("unexpected spot labels: %v", p1.Labels)
	}

	// Spot preserves PriorityTidalBatch (-500).
	p2 := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "w2"}}
	EnforceQueueQoS(p2, nil, wellknown.QueueSpot, wellknown.PriorityTidalBatch, wellknown.PriorityTrain, true)
	if p2.Spec.PriorityClassName != wellknown.PriorityTidalBatch {
		t.Fatalf("spot should allow PriorityTidalBatch, got %q", p2.Spec.PriorityClassName)
	}

	// OnDemand preserves defaultPriority and sets OnDemand labels.
	p3 := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "w3"}}
	EnforceQueueQoS(p3, nil, wellknown.QueueOnDemand, "", wellknown.PriorityTrain, false)
	if p3.Spec.PriorityClassName != wellknown.PriorityTrain {
		t.Fatalf("ondemand priority = %q, want %s", p3.Spec.PriorityClassName, wellknown.PriorityTrain)
	}
	if p3.Labels[wellknown.LabelQueueClass] != wellknown.QueueClassOnDemand || p3.Labels[wellknown.LabelBillingMode] != wellknown.BillingElastic {
		t.Fatalf("unexpected ondemand labels: %v", p3.Labels)
	}
}
