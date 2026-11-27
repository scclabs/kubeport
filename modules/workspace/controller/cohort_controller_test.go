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
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/capacity"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func TestComputeCohortReconcilerProjectsKueueCohortAndManagedQueues(t *testing.T) {
	s := workspaceTestScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta2"}})
	v := tenancy.VersionsFor("v1beta2")
	mapper.Add(v.ResourceFlavor, meta.RESTScopeRoot)
	mapper.Add(v.ClusterQueue, meta.RESTScopeRoot)
	mapper.Add(v.Cohort, meta.RESTScopeRoot)
	mapper.Add(v.LocalQueue, meta.RESTScopeNamespace)

	cohort := &workspacev1alpha1.ComputeCohort{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.DefaultComputeCohort, UID: types.UID("uid-cohort")},
		Spec: workspacev1alpha1.ComputeCohortSpec{
			DisplayName:      "Root Pool",
			HotSpareDefaults: &workspacev1alpha1.ComputeCohortHotSpareSpec{DefaultNodes: 1},
		},
	}
	mkNode := func(name string) *corev1.Node {
		return &corev1.Node{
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
					corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
				},
			},
		}
	}
	tidalPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "h800-rdma-tidal", UID: types.UID("uid-tidal")},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			GPUModel:     "h800",
			RDMAEnabled:  true,
			Provisioning: wellknown.ProvisioningTidal,
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal},
		},
		Status: workspacev1alpha1.ResourcePoolStatus{
			AvailabilityState: workspacev1alpha1.ResourcePoolAvailabilityStateOnline,
			SchedulableNodes:  2,
			SchedulableGPU:    16,
		},
	}
	borrow32 := int32(32)
	wsAlpha := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-alpha", UID: types.UID("uid-ws-alpha")},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Alpha",
			ComputeQuotas: []workspacev1alpha1.WorkspaceComputeQuota{
				{GPUModel: "h800", RDMA: true, GuaranteedGPUs: 16, BorrowLimitGPUs: &borrow32},
			},
			SpotQuota: &workspacev1alpha1.WorkspaceSpotQuota{
				BorrowLimitByFlavor: map[string]int32{"h800-rdma": 24},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(cohort, tidalPool, wsAlpha, &workspacev1alpha1.Queue{}).
		WithObjects(cohort, mkNode("n1"), mkNode("n2"), mkNode("n3"), mkNode("n4"), tidalPool, wsAlpha).
		Build()

	cr := &ComputeCohortReconciler{Client: c, RESTMapper: mapper}
	if _, err := cr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cohort)}); err != nil {
		t.Fatalf("ComputeCohort Reconcile: %v", err)
	}

	var gotCohort workspacev1alpha1.ComputeCohort
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(cohort), &gotCohort); err != nil {
		t.Fatal(err)
	}
	// 4 nodes * 8 = 32 healthy; 1 hot-spare = 8; 16 guaranteed -> 8 elastic GPUs.
	if gotCohort.Status.Phase != "Ready" || len(gotCohort.Status.Flavors) != 2 {
		t.Fatalf("unexpected cohort status: %+v", gotCohort.Status)
	}
	var kCohort unstructured.Unstructured
	kCohort.SetGroupVersionKind(v.Cohort)
	if err := c.Get(t.Context(), client.ObjectKey{Name: wellknown.DefaultComputeCohort}, &kCohort); err != nil {
		t.Fatalf("expected Kueue Cohort: %v", err)
	}
	var rfTidal unstructured.Unstructured
	rfTidal.SetGroupVersionKind(v.ResourceFlavor)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "h800-rdma-tidal"}, &rfTidal); err != nil {
		t.Fatalf("expected ResourceFlavor h800-rdma-tidal: %v", err)
	}
	if tols, found, _ := unstructured.NestedSlice(rfTidal.Object, "spec", "tolerations"); !found || len(tols) == 0 {
		t.Fatalf("expected tidal ResourceFlavor to carry tolerations, got %+v", rfTidal.Object["spec"])
	}

	// Now reconcile WorkspaceReconciler and QueueReconciler to materialize ondemand + spot queues.
	wr := &WorkspaceReconciler{Client: c}
	if _, err := wr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(wsAlpha)}); err != nil {
		t.Fatalf("Workspace Reconcile: %v", err)
	}
	var gotWS workspacev1alpha1.Workspace
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(wsAlpha), &gotWS); err != nil {
		t.Fatal(err)
	}
	if gotWS.Status.EffectiveCohort != wellknown.DefaultComputeCohort {
		t.Fatalf("wsAlpha Status.EffectiveCohort = %q, want %s", gotWS.Status.EffectiveCohort, wellknown.DefaultComputeCohort)
	}
	if len(gotWS.Status.ManagedQueues) != 2 || gotWS.Status.ManagedQueues[0].Name != wellknown.QueueOnDemand || gotWS.Status.ManagedQueues[1].Name != wellknown.QueueSpot {
		t.Fatalf("unexpected wsAlpha Status.ManagedQueues: %+v", gotWS.Status.ManagedQueues)
	}
	if cond := kubeutil.IsConditionTrue(gotWS.Status.Conditions, condManagedQueues); !cond {
		t.Fatalf("expected ManagedQueuesReady=True, got %+v", gotWS.Status.Conditions)
	}
	for _, nsName := range []string{"ws-alpha", wellknown.BuildNamespace("ws-alpha")} {
		var nsObj corev1.Namespace
		if err := c.Get(t.Context(), client.ObjectKey{Name: nsName}, &nsObj); err != nil {
			t.Fatalf("expected namespace %s: %v", nsName, err)
		}
		if nsObj.Labels[wellknown.LabelCohort] != wellknown.DefaultComputeCohort {
			t.Fatalf("namespace %s cohort label = %q, want %s", nsName, nsObj.Labels[wellknown.LabelCohort], wellknown.DefaultComputeCohort)
		}
	}
	qr := &QueueReconciler{Client: c, RESTMapper: mapper}
	for _, qName := range []string{wellknown.QueueOnDemand, wellknown.QueueSpot} {
		if _, err := qr.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "ws-alpha", Name: qName}}); err != nil {
			t.Fatalf("Queue %s Reconcile: %v", qName, err)
		}
	}

	var cqOD, cqSpot unstructured.Unstructured
	cqOD.SetGroupVersionKind(v.ClusterQueue)
	cqSpot.SetGroupVersionKind(v.ClusterQueue)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "ws-alpha-ondemand"}, &cqOD); err != nil {
		t.Fatalf("expected ws-alpha-ondemand ClusterQueue: %v", err)
	}
	if cn, _, _ := unstructured.NestedString(cqOD.Object, "spec", "cohortName"); cn != wellknown.DefaultComputeCohort {
		t.Fatalf("ondemand cohortName = %q, want %s", cn, wellknown.DefaultComputeCohort)
	}
	if thr, _, _ := unstructured.NestedInt64(cqOD.Object, "spec", "preemption", "borrowWithinCohort", "maxPriorityThreshold"); thr != -100 {
		t.Fatalf("ondemand maxPriorityThreshold = %d, want -100", thr)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Name: "ws-alpha-spot"}, &cqSpot); err != nil {
		t.Fatalf("expected ws-alpha-spot ClusterQueue: %v", err)
	}
	if bp, _, _ := unstructured.NestedString(cqSpot.Object, "spec", "preemption", "borrowWithinCohort", "policy"); bp != "Never" {
		t.Fatalf("spot borrow policy = %q, want Never", bp)
	}
}

func TestWorkspaceReconcilerPrunesManagedQueuesWhenDisabled(t *testing.T) {
	s := workspaceTestScheme(t)
	cohort := &workspacev1alpha1.ComputeCohort{ObjectMeta: metav1.ObjectMeta{Name: wellknown.DefaultComputeCohort}}
	disabled := false
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-beta"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName:   "Beta",
			ManagedQueues: &disabled,
		},
	}
	staleSpot := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{
			Name:        wellknown.QueueSpot,
			Namespace:   "ws-beta",
			Annotations: map[string]string{capacity.ManagedQueueAnnotation: "true"},
		},
		Spec: workspacev1alpha1.QueueSpec{Workspace: "ws-beta"},
	}
	manualQueue := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "custom", Namespace: "ws-beta"},
		Spec:       workspacev1alpha1.QueueSpec{Workspace: "ws-beta"},
	}

	c := fake.NewClientBuilder().WithScheme(s).
		WithStatusSubresource(ws).
		WithObjects(cohort, ws, staleSpot, manualQueue).
		Build()
	wr := &WorkspaceReconciler{Client: c}
	if _, err := wr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}); err != nil {
		t.Fatalf("Workspace Reconcile: %v", err)
	}

	var list workspacev1alpha1.QueueList
	if err := c.List(t.Context(), &list, client.InNamespace("ws-beta")); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Name != "custom" {
		t.Fatalf("expected only manual queue to survive, got %+v", list.Items)
	}
	var gotWS workspacev1alpha1.Workspace
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(ws), &gotWS); err != nil {
		t.Fatal(err)
	}
	if len(gotWS.Status.ManagedQueues) != 0 {
		t.Fatalf("expected empty Status.ManagedQueues when disabled, got %+v", gotWS.Status.ManagedQueues)
	}
	if !kubeutil.IsConditionTrue(gotWS.Status.Conditions, condManagedQueues) {
		t.Fatalf("expected ManagedQueuesReady=True (Disabled), got %+v", gotWS.Status.Conditions)
	}
}

func TestResourcePoolTidalCordonPreservesManualCordon(t *testing.T) {
	s := workspaceTestScheme(t)
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-h800"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:  "Tidal H800",
			GPUModel:     "h800",
			Provisioning: wellknown.ProvisioningTidal,
			NodeSelector: map[string]string{wellknown.LabelNodePool: "tidal-h800"},
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
				Kind:            workspacev1alpha1.ResourcePoolAvailabilityTidal,
				Timezone:        "Asia/Shanghai",
				OnlineCron:      "0 21 * * *",
				DrainStartCron:  "30 7 * * *",
				OfflineCron:     "0 8 * * *",
				PreDrainSeconds: kubeutil.PtrTo[int32](600),
			},
		},
	}
	mkNode := func(name string, manualCordon bool) *corev1.Node {
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: name,
				Labels: map[string]string{
					wellknown.LabelNodePool:    "tidal-h800",
					wellknown.LabelGPUModel:    "h800",
					wellknown.LabelNetworkRDMA: "false",
				},
			},
			Spec: corev1.NodeSpec{Unschedulable: manualCordon},
			Status: corev1.NodeStatus{
				Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
				Allocatable: corev1.ResourceList{corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("8")},
			},
		}
	}
	nAuto := mkNode("tidal-auto", false)
	nManual := mkNode("tidal-manual", true)

	sh, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 11, 27, 7, 45, 0, 0, sh) // Draining
	c := fake.NewClientBuilder().WithScheme(s).
		WithStatusSubresource(pool).
		WithObjects(pool, nAuto, nManual).
		Build()
	r := &ResourcePoolReconciler{Client: c, Now: func() time.Time { return now }}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)}
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Draining reconcile: %v", err)
	}

	var gotAuto, gotManual corev1.Node
	_ = c.Get(t.Context(), client.ObjectKey{Name: "tidal-auto"}, &gotAuto)
	_ = c.Get(t.Context(), client.ObjectKey{Name: "tidal-manual"}, &gotManual)
	if !gotAuto.Spec.Unschedulable || gotAuto.Annotations[wellknown.AnnotationTidalCordoned] != "tidal-h800" {
		t.Fatalf("expected tidal-auto cordoned with tidal annotation, got unsched=%v ann=%v", gotAuto.Spec.Unschedulable, gotAuto.Annotations)
	}
	if !gotManual.Spec.Unschedulable || gotManual.Annotations[wellknown.AnnotationTidalCordoned] != "" {
		t.Fatalf("manual cordon must not gain tidal-cordoned annotation: %v", gotManual.Annotations)
	}

	// Reopen window -> tidal-auto is uncordoned, tidal-manual stays unschedulable.
	now = time.Date(2026, 11, 27, 21, 15, 0, 0, sh)
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Online reconcile: %v", err)
	}
	_ = c.Get(t.Context(), client.ObjectKey{Name: "tidal-auto"}, &gotAuto)
	_ = c.Get(t.Context(), client.ObjectKey{Name: "tidal-manual"}, &gotManual)
	if gotAuto.Spec.Unschedulable || gotAuto.Annotations[wellknown.AnnotationTidalCordoned] != "" {
		t.Fatalf("expected tidal-auto uncordoned and tag cleared, got unsched=%v ann=%v", gotAuto.Spec.Unschedulable, gotAuto.Annotations)
	}
	if !gotManual.Spec.Unschedulable {
		t.Fatalf("manual admin cordon must be preserved on window reopen")
	}
}

func TestQueueReconcilerSpotWaterfallWhenTidalDrains(t *testing.T) {
	s := workspaceTestScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta2"}})
	v := tenancy.VersionsFor("v1beta2")
	mapper.Add(v.ResourceFlavor, meta.RESTScopeRoot)
	mapper.Add(v.ClusterQueue, meta.RESTScopeRoot)
	mapper.Add(v.Cohort, meta.RESTScopeRoot)
	mapper.Add(v.LocalQueue, meta.RESTScopeNamespace)

	cohort := &workspacev1alpha1.ComputeCohort{ObjectMeta: metav1.ObjectMeta{Name: wellknown.DefaultComputeCohort}}
	tidalH800 := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-h800"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			GPUModel:     "h800",
			RDMAEnabled:  true,
			Provisioning: wellknown.ProvisioningTidal,
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal},
		},
		Status: workspacev1alpha1.ResourcePoolStatus{
			AvailabilityState: workspacev1alpha1.ResourcePoolAvailabilityStateDraining,
		},
	}
	// A different tidal family that is Online must NOT affect h800-rdma-tidal matching.
	tidalA100 := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-a100"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			GPUModel:     "a100",
			Provisioning: wellknown.ProvisioningTidal,
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal},
		},
		Status: workspacev1alpha1.ResourcePoolStatus{
			AvailabilityState: workspacev1alpha1.ResourcePoolAvailabilityStateOnline,
		},
	}

	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-spot"},
		Spec:       workspacev1alpha1.WorkspaceSpec{DisplayName: "Spot"},
	}
	spotQ := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.QueueSpot, Namespace: "ws-spot"},
		Spec: workspacev1alpha1.QueueSpec{
			Workspace:        "ws-spot",
			QueueClass:       wellknown.QueueClassSpot,
			PreemptionPolicy: "Never",
			FlavorFungibility: &workspacev1alpha1.QueueFlavorFungibility{
				WhenCanBorrow:  "MayStopSearch",
				WhenCanPreempt: "TryNextFlavor",
			},
			Flavors: []workspacev1alpha1.QueueFlavorQuota{
				{Name: "h800-rdma-ondemand", NominalQuota: 0},
				{Name: "h800-rdma-tidal", NominalQuota: 0},
			},
		},
	}
	tidalOnlyQ := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "h800-tidal-only", Namespace: "ws-spot"},
		Spec: workspacev1alpha1.QueueSpec{
			Workspace:        "ws-spot",
			QueueClass:       wellknown.QueueClassSpot,
			PreemptionPolicy: "Never",
			Flavors:          []workspacev1alpha1.QueueFlavorQuota{{Name: "h800-rdma-tidal", NominalQuota: 0}},
		},
	}

	c := fake.NewClientBuilder().WithScheme(s).
		WithStatusSubresource(spotQ, tidalOnlyQ).
		WithObjects(cohort, tidalH800, tidalA100, ws, spotQ, tidalOnlyQ).
		Build()
	qr := &QueueReconciler{Client: c, RESTMapper: mapper}

	if _, err := qr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(spotQ)}); err != nil {
		t.Fatalf("spotQ Reconcile: %v", err)
	}
	if _, err := qr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(tidalOnlyQ)}); err != nil {
		t.Fatalf("tidalOnlyQ Reconcile: %v", err)
	}

	var cqSpot, cqTidalOnly unstructured.Unstructured
	cqSpot.SetGroupVersionKind(v.ClusterQueue)
	cqTidalOnly.SetGroupVersionKind(v.ClusterQueue)
	_ = c.Get(t.Context(), client.ObjectKey{Name: "ws-spot-spot"}, &cqSpot)
	_ = c.Get(t.Context(), client.ObjectKey{Name: "ws-spot-h800-tidal-only"}, &cqTidalOnly)

	if sp, _, _ := unstructured.NestedString(cqSpot.Object, "spec", "stopPolicy"); sp != "None" {
		t.Fatalf("spot waterfall stopPolicy = %q, want None while ondemand fallback stays active", sp)
	}
	if sp, _, _ := unstructured.NestedString(cqTidalOnly.Object, "spec", "stopPolicy"); sp != "HoldAndDrain" {
		t.Fatalf("h800-tidal-only stopPolicy = %q, want HoldAndDrain when h800-rdma-tidal drains (a100 online must not leak)", sp)
	}
	if rw, _, _ := unstructured.NestedString(cqSpot.Object, "spec", "preemption", "reclaimWithinCohort"); rw != "Never" {
		t.Fatalf("spot reclaimWithinCohort = %q, want Never", rw)
	}
	if bw, _, _ := unstructured.NestedString(cqSpot.Object, "spec", "preemption", "borrowWithinCohort", "policy"); bw != "Never" {
		t.Fatalf("spot borrowWithinCohort.policy = %q, want Never", bw)
	}
	if wcp, _, _ := unstructured.NestedString(cqSpot.Object, "spec", "flavorFungibility", "whenCanPreempt"); wcp != "TryNextFlavor" {
		t.Fatalf("spot whenCanPreempt = %q, want TryNextFlavor", wcp)
	}
}
