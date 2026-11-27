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
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func TestCohortProjectionAndWorkspaceQueues(t *testing.T) {
	s := workspaceTestScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta2"}})
	v := tenancy.VersionsFor("v1beta2")
	mapper.Add(v.ResourceFlavor, meta.RESTScopeRoot)
	mapper.Add(v.ClusterQueue, meta.RESTScopeRoot)
	mapper.Add(v.Cohort, meta.RESTScopeRoot)
	mapper.Add(v.LocalQueue, meta.RESTScopeNamespace)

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
			SubQueues: []workspacev1alpha1.WorkspaceSubQueue{
				{
					Name:                "eval",
					DisplayName:         "Evaluation",
					QueueClass:          "OnDemand",
					BorrowLimitByFlavor: map[string]int32{"h800-rdma": 8},
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(tidalPool, wsAlpha).
		WithObjects(mkNode("n1"), mkNode("n2"), mkNode("n3"), mkNode("n4"), tidalPool, wsAlpha).
		Build()

	cr := &CohortProjectionReconciler{Client: c, RESTMapper: mapper, DefaultHotSpareNodes: 1}
	if _, err := cr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: wellknown.DefaultComputeCohort}}); err != nil {
		t.Fatalf("CohortProjection Reconcile: %v", err)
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

	// Reconcile WorkspaceReconciler: materializes ondemand, spot, and subQueue eval directly as ClusterQueue + LocalQueue.
	wr := &WorkspaceReconciler{Client: c, RESTMapper: mapper, DefaultHotSpareNodes: 1}
	if _, err := wr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(wsAlpha)}); err != nil {
		t.Fatalf("Workspace Reconcile: %v", err)
	}
	var gotWS workspacev1alpha1.Workspace
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(wsAlpha), &gotWS); err != nil {
		t.Fatal(err)
	}
	if len(gotWS.Status.Queues) != 3 || gotWS.Status.Queues[0].Name != "eval" || gotWS.Status.Queues[1].Name != wellknown.QueueOnDemand || gotWS.Status.Queues[2].Name != wellknown.QueueSpot {
		t.Fatalf("unexpected wsAlpha Status.Queues: %+v", gotWS.Status.Queues)
	}
	if cond := kubeutil.IsConditionTrue(gotWS.Status.Conditions, condQueues); !cond {
		t.Fatalf("expected QueuesProjected=True, got %+v", gotWS.Status.Conditions)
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

	var cqOD, cqSpot, cqEval unstructured.Unstructured
	cqOD.SetGroupVersionKind(v.ClusterQueue)
	cqSpot.SetGroupVersionKind(v.ClusterQueue)
	cqEval.SetGroupVersionKind(v.ClusterQueue)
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
	if err := c.Get(t.Context(), client.ObjectKey{Name: "ws-alpha-eval"}, &cqEval); err != nil {
		t.Fatalf("expected ws-alpha-eval ClusterQueue: %v", err)
	}
}

func TestWorkspaceReconcilerPrunesDisabledSpotAndRemovedSubQueues(t *testing.T) {
	s := workspaceTestScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta2"}})
	v := tenancy.VersionsFor("v1beta2")
	mapper.Add(v.ResourceFlavor, meta.RESTScopeRoot)
	mapper.Add(v.ClusterQueue, meta.RESTScopeRoot)
	mapper.Add(v.Cohort, meta.RESTScopeRoot)
	mapper.Add(v.LocalQueue, meta.RESTScopeNamespace)

	disabled := false
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-beta", UID: types.UID("uid-ws-beta")},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Beta",
			SpotQuota:   &workspacev1alpha1.WorkspaceSpotQuota{Enabled: &disabled},
		},
	}
	staleSpotCQ := tenancy.ClusterQueue(v.ClusterQueue, &tenancy.ClusterQueueSpecOptions{
		Workspace: "ws-beta",
		Namespace: "ws-beta",
		QueueName: wellknown.QueueSpot,
		Flavors:   []tenancy.FlavorQuota{{Name: "cpu-ondemand"}},
	})
	staleSpotLQ := tenancy.LocalQueue(v.LocalQueue, "ws-beta", "ws-beta", wellknown.QueueSpot)

	c := fake.NewClientBuilder().WithScheme(s).
		WithStatusSubresource(ws).
		WithObjects(ws, staleSpotCQ, staleSpotLQ).
		Build()
	wr := &WorkspaceReconciler{Client: c, RESTMapper: mapper}
	if _, err := wr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}); err != nil {
		t.Fatalf("Workspace Reconcile: %v", err)
	}

	var lqList unstructured.UnstructuredList
	lqList.SetGroupVersionKind(v.LocalQueue.GroupVersion().WithKind("LocalQueueList"))
	if err := c.List(t.Context(), &lqList, client.InNamespace("ws-beta")); err != nil {
		t.Fatal(err)
	}
	if len(lqList.Items) != 1 || lqList.Items[0].GetName() != wellknown.QueueOnDemand {
		t.Fatalf("expected only ondemand LocalQueue to survive, got %+v", lqList.Items)
	}
	var gotWS workspacev1alpha1.Workspace
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(ws), &gotWS); err != nil {
		t.Fatal(err)
	}
	if len(gotWS.Status.Queues) != 1 || gotWS.Status.Queues[0].Name != wellknown.QueueOnDemand {
		t.Fatalf("expected only ondemand in Status.Queues, got %+v", gotWS.Status.Queues)
	}
	if !kubeutil.IsConditionTrue(gotWS.Status.Conditions, condQueues) {
		t.Fatalf("expected QueuesProjected=True, got %+v", gotWS.Status.Conditions)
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
