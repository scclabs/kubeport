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
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func workspaceTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("corev1 AddToScheme: %v", err)
	}
	if err := networkingv1.AddToScheme(s); err != nil {
		t.Fatalf("networkingv1 AddToScheme: %v", err)
	}
	if err := workspacev1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("workspacev1alpha1 AddToScheme: %v", err)
	}
	if err := storagev1.AddToScheme(s); err != nil {
		t.Fatalf("storagev1 AddToScheme: %v", err)
	}
	return s
}

func TestResourcePoolAllocatableAndSchedulableGPU(t *testing.T) {
	s := workspaceTestScheme(t)
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "h100"},
		Spec:       workspacev1alpha1.ResourcePoolSpec{NodeSelector: map[string]string{"pool": "h100"}},
	}
	readyNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Labels: map[string]string{"pool": "h100"}},
		Status: corev1.NodeStatus{
			Capacity:    corev1.ResourceList{corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("8")},
			Allocatable: corev1.ResourceList{corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("6")},
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	cordonedNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "n2", Labels: map[string]string{"pool": "h100"}},
		Spec:       corev1.NodeSpec{Unschedulable: true},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("8")},
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "acme"},
		Spec: corev1.PodSpec{
			NodeName: "n1",
			InitContainers: []corev1.Container{{
				Name: "init",
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("4")},
				},
			}},
			Containers: []corev1.Container{{
				Name: "main",
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("2")},
				},
			}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(pool, &storagev1.VolumeAttachment{}).
		WithIndex(&corev1.Pod{}, "spec.nodeName", func(obj client.Object) []string {
			p := obj.(*corev1.Pod)
			if p.Spec.NodeName == "" {
				return nil
			}
			return []string{p.Spec.NodeName}
		}).
		WithObjects(pool, readyNode, cordonedNode, pod).
		Build()

	r := &ResourcePoolReconciler{Client: c}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "h100"}}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	var got workspacev1alpha1.ResourcePool
	if err := c.Get(context.Background(), types.NamespacedName{Name: "h100"}, &got); err != nil {
		t.Fatalf("Get pool: %v", err)
	}
	if got.Status.TotalGPU != 14 {
		t.Fatalf("TotalGPU = %d, want 14 (Allocatable 6+8)", got.Status.TotalGPU)
	}
	if got.Status.AllocatedGPU != 4 {
		t.Fatalf("AllocatedGPU = %d, want 4 (max of init 4 and container 2)", got.Status.AllocatedGPU)
	}
	if got.Status.FreeGPU != 2 {
		t.Fatalf("FreeGPU = %d, want 2 (6 schedulable - 4 allocated)", got.Status.FreeGPU)
	}
}

func TestWorkspaceFinalizerCleansProjectedQueuesAndStatusSync(t *testing.T) {
	s := workspaceTestScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta2"}})
	v := tenancy.VersionsFor("v1beta2")
	mapper.Add(v.ResourceFlavor, meta.RESTScopeRoot)
	mapper.Add(v.ClusterQueue, meta.RESTScopeRoot)
	mapper.Add(v.LocalQueue, meta.RESTScopeNamespace)

	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme", UID: types.UID("ws-acme")},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "ACME",
			ComputeQuotas: []workspacev1alpha1.WorkspaceComputeQuota{
				{GPUModel: "h100", GuaranteedGPUs: 8},
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(ws).WithObjects(ws).Build()
	r := &WorkspaceReconciler{Client: c, RESTMapper: mapper}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}); err != nil {
		t.Fatalf("Reconcile create: %v", err)
	}
	var gotWS workspacev1alpha1.Workspace
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(ws), &gotWS); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !kubeutil.HasFinalizer(&gotWS, wellknown.FinalizerWorkspace) {
		t.Fatalf("expected finalizer %q on workspace, got %v", wellknown.FinalizerWorkspace, gotWS.Finalizers)
	}

	// Simulate Kueue updating acme-ondemand ClusterQueue status and verify Workspace syncs it.
	var cq unstructured.Unstructured
	cq.SetGroupVersionKind(v.ClusterQueue)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "acme-ondemand"}, &cq); err != nil {
		t.Fatalf("get ClusterQueue: %v", err)
	}
	cq.Object["status"] = map[string]any{
		"admittedWorkloads": int64(2),
		"pendingWorkloads":  int64(1),
		"flavorsUsage": []any{map[string]any{
			"name": "h100-ondemand",
			"resources": []any{map[string]any{
				"name":  kubeutil.ResourceNVIDIA,
				"total": "8",
			}},
		}},
	}
	if err := c.Update(t.Context(), &cq); err != nil {
		t.Fatalf("update ClusterQueue status: %v", err)
	}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}); err != nil {
		t.Fatalf("Reconcile sync: %v", err)
	}
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(ws), &gotWS); err != nil {
		t.Fatal(err)
	}
	var odStatus *workspacev1alpha1.WorkspaceQueueStatus
	for i := range gotWS.Status.Queues {
		if gotWS.Status.Queues[i].Name == wellknown.QueueOnDemand {
			odStatus = &gotWS.Status.Queues[i]
		}
	}
	if odStatus == nil || odStatus.RunningJobs != 2 || odStatus.PendingJobs != 1 || odStatus.AdmittedGPU != 8 || odStatus.AdmittedByFlavor["h100-ondemand"] != 8 || odStatus.State != "Closed" {
		t.Fatalf("ondemand queue status = %+v, want RunningJobs=2 PendingJobs=1 AdmittedGPU=8 State=Closed", odStatus)
	}
	if gotWS.Status.AllocatedGPUs["h100"] != 8 {
		t.Fatalf("AllocatedGPUs = %+v, want map[h100:8]", gotWS.Status.AllocatedGPUs)
	}

	if err := c.Delete(context.Background(), &gotWS); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}); err != nil {
		t.Fatalf("Reconcile cleanup: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(ws), &gotWS); err == nil {
		t.Fatalf("expected workspace to be deleted after finalizer cleanup, finalizers=%v", gotWS.Finalizers)
	}
	var staleCQ unstructured.Unstructured
	staleCQ.SetGroupVersionKind(v.ClusterQueue)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "acme-ondemand"}, &staleCQ); err == nil {
		t.Fatalf("expected ClusterQueue acme-ondemand to be deleted by workspace finalizer")
	}
}

func TestWorkspaceForSSHKeyMapsToWorkspace(t *testing.T) {
	s := workspaceTestScheme(t)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(ws).Build()
	r := &WorkspaceReconciler{Client: c}
	reqs := r.workspaceForSSHKey(context.Background(), &workspacev1alpha1.SSHKey{
		ObjectMeta: metav1.ObjectMeta{Name: "alice", Namespace: "acme"},
	})
	if len(reqs) != 1 || reqs[0].Name != "acme" {
		t.Fatalf("workspaceForSSHKey = %+v, want [acme]", reqs)
	}
}

func TestResourcePoolSyncsManagedTaintsWithFinalizer(t *testing.T) {
	s := workspaceTestScheme(t)

	// Explicit pool taints are synced to matching nodes, strips auto-pool label,
	// preserves existing nvidia.com/gpu taint, and cleans up on deletion.
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-pro-h800"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:  "Pro H800",
			NodeSelector: map[string]string{wellknown.LabelNodePool: "ws-pro-h800"},
			Taints: []workspacev1alpha1.ResourcePoolTaint{
				{Key: wellknown.TaintDedicatedPool, Value: "ws-pro-h800", Effect: string(corev1.TaintEffectNoSchedule)},
			},
		},
	}
	node1 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "n1",
			Labels: map[string]string{
				wellknown.LabelNodePool: "ws-pro-h800",
				wellknown.LabelAutoPool: "elastic-h800",
			},
		},
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{{Key: kubeutil.ResourceNVIDIA, Value: "present", Effect: corev1.TaintEffectNoSchedule}},
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("8")},
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	c2 := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(pool).
		WithIndex(&corev1.Pod{}, "spec.nodeName", func(obj client.Object) []string {
			p := obj.(*corev1.Pod)
			if p.Spec.NodeName == "" {
				return nil
			}
			return []string{p.Spec.NodeName}
		}).
		WithObjects(pool, node1).
		Build()
	r2 := &ResourcePoolReconciler{Client: c2}
	if _, err := r2.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: pool.Name}}); err != nil {
		t.Fatalf("Reconcile pool: %v", err)
	}

	var gotNode corev1.Node
	if err := c2.Get(t.Context(), types.NamespacedName{Name: "n1"}, &gotNode); err != nil {
		t.Fatal(err)
	}
	if gotNode.Labels[wellknown.LabelAutoPool] != "" {
		t.Fatalf("auto-pool label was not stripped when dedicated pool claimed node: %v", gotNode.Labels)
	}
	if len(gotNode.Spec.Taints) != 2 {
		t.Fatalf("expected nvidia taint + dedicated taint, got %+v", gotNode.Spec.Taints)
	}
	var hasDedicated, hasNvidia bool
	for _, taint := range gotNode.Spec.Taints {
		if taint.Key == wellknown.TaintDedicatedPool && taint.Value == pool.Name && taint.Effect == corev1.TaintEffectNoSchedule {
			hasDedicated = true
		}
		if taint.Key == kubeutil.ResourceNVIDIA {
			hasNvidia = true
		}
	}
	if !hasDedicated || !hasNvidia {
		t.Fatalf("unexpected node taints: %+v", gotNode.Spec.Taints)
	}

	// Delete pool and verify dedicated taint is stripped while nvidia taint remains.
	var livePool workspacev1alpha1.ResourcePool
	if err := c2.Get(t.Context(), types.NamespacedName{Name: pool.Name}, &livePool); err != nil {
		t.Fatal(err)
	}
	if !kubeutil.HasFinalizer(&livePool, wellknown.FinalizerResourcePool) {
		t.Fatalf("expected finalizer %q on dedicated pool", wellknown.FinalizerResourcePool)
	}
	if err := c2.Delete(t.Context(), &livePool); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: pool.Name}}); err != nil {
		t.Fatalf("Reconcile delete dedicated pool: %v", err)
	}
	if err := c2.Get(t.Context(), types.NamespacedName{Name: "n1"}, &gotNode); err != nil {
		t.Fatal(err)
	}
	if len(gotNode.Spec.Taints) != 1 || gotNode.Spec.Taints[0].Key != kubeutil.ResourceNVIDIA {
		t.Fatalf("expected only nvidia taint after pool deletion, got %+v", gotNode.Spec.Taints)
	}
	if err := c2.Get(t.Context(), types.NamespacedName{Name: pool.Name}, &livePool); err == nil {
		t.Fatalf("expected pool to be deleted after cleanup, finalizers=%v", livePool.Finalizers)
	}
}

func TestSSHKeyDefaultsAndValidation(t *testing.T) {
	s := workspaceTestScheme(t)

	// Verify SSHKey InvalidSpec short-circuit and spec default persistence before status patch.
	emptyOwner := &workspacev1alpha1.SSHKey{
		ObjectMeta: metav1.ObjectMeta{Name: "k-invalid", Namespace: "acme"},
		Spec:       workspacev1alpha1.SSHKeySpec{PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl user@host"},
	}
	validKey := &workspacev1alpha1.SSHKey{
		ObjectMeta: metav1.ObjectMeta{Name: "k-valid", Namespace: "acme"},
		Spec: workspacev1alpha1.SSHKeySpec{
			Owner:     "alice",
			PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl alice@laptop",
		},
	}
	kc := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(emptyOwner, validKey).WithObjects(emptyOwner, validKey).Build()
	kr := &SSHKeyReconciler{Client: kc}
	if _, err := kr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(emptyOwner)}); err != nil {
		t.Fatal(err)
	}
	var gotInv workspacev1alpha1.SSHKey
	_ = kc.Get(t.Context(), client.ObjectKeyFromObject(emptyOwner), &gotInv)
	if gotInv.Status.Fingerprint != "" || gotInv.Spec.Type != "" {
		t.Fatalf("empty owner SSHKey fell through: type=%q fp=%q", gotInv.Spec.Type, gotInv.Status.Fingerprint)
	}
	if _, err := kr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(validKey)}); err != nil {
		t.Fatal(err)
	}
	var gotVal workspacev1alpha1.SSHKey
	_ = kc.Get(t.Context(), client.ObjectKeyFromObject(validKey), &gotVal)
	if gotVal.Spec.Type != "ssh-ed25519" || gotVal.Spec.Comment != "alice@laptop" || gotVal.Status.Fingerprint == "" {
		t.Fatalf("valid SSHKey defaults/status missing: spec=%+v status=%+v", gotVal.Spec, gotVal.Status)
	}
}

func TestResourcePoolHotSpareGPUAccounting(t *testing.T) {
	s := workspaceTestScheme(t)
	hotSpare := int32(1)
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "od-h800"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:   "OnDemand H800",
			Provisioning:  wellknown.ProvisioningOnDemand,
			HotSpareNodes: &hotSpare,
			NodeSelector:  map[string]string{wellknown.LabelAutoPool: "elastic-h800"},
		},
	}
	mkNode := func(name string) *corev1.Node {
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name:   name,
				Labels: map[string]string{"nvidia.com/gpu.product": "NVIDIA-H800", wellknown.LabelAutoPool: "elastic-h800"},
			},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
				Allocatable: corev1.ResourceList{
					corev1.ResourceCPU:                    resource.MustParse("64"),
					corev1.ResourceMemory:                 resource.MustParse("512Gi"),
					corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
				},
			},
		}
	}
	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(pool, &storagev1.VolumeAttachment{}).
		WithIndex(&corev1.Pod{}, "spec.nodeName", func(obj client.Object) []string {
			p := obj.(*corev1.Pod)
			if p.Spec.NodeName == "" {
				return nil
			}
			return []string{p.Spec.NodeName}
		}).
		WithObjects(pool, mkNode("n1"), mkNode("n2")).
		Build()
	r := &ResourcePoolReconciler{Client: c}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: pool.Name}}); err != nil {
		t.Fatalf("reconcile pool: %v", err)
	}
	var gotPool workspacev1alpha1.ResourcePool
	if err := c.Get(t.Context(), types.NamespacedName{Name: pool.Name}, &gotPool); err != nil {
		t.Fatal(err)
	}
	if gotPool.Status.Phase != wellknown.PhaseRunning || gotPool.Status.TotalGPU != 16 || gotPool.Status.HotSpareGPU != 8 {
		t.Fatalf("pool status = %+v, want Running TotalGPU=16 HotSpareGPU=8", gotPool.Status)
	}
}

func TestWorkspaceSyncDevBoxSuspension(t *testing.T) {
	s := workspaceTestScheme(t)
	if err := devboxv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme", UID: "ws-uid"},
		Spec:       workspacev1alpha1.WorkspaceSpec{Suspend: true},
	}
	ns := wellknown.WorkspaceNamespace("acme")
	runningBox := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "box-active", Namespace: ns},
		Spec:       devboxv1alpha1.DevBoxSpec{Image: "ubuntu:24.04"},
	}
	userPausedBox := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "box-user-paused", Namespace: ns},
		Spec: devboxv1alpha1.DevBoxSpec{
			Image:   "ubuntu:24.04",
			Suspend: kubeutil.PtrTo(true),
		},
	}

	c := fake.NewClientBuilder().WithScheme(s).WithObjects(ws, runningBox, userPausedBox).Build()
	r := &WorkspaceReconciler{Client: c}

	if err := r.syncDevBoxSuspension(t.Context(), ws, ns); err != nil {
		t.Fatalf("syncDevBoxSuspension(true): %v", err)
	}
	var gotActive, gotUser devboxv1alpha1.DevBox
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(runningBox), &gotActive)
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(userPausedBox), &gotUser)
	if gotActive.Spec.Suspend == nil || !*gotActive.Spec.Suspend || gotActive.Annotations[wellknown.AnnotationDiagnosisCode] != wellknown.DiagWorkspaceSuspended {
		t.Fatalf("active box not cascade-suspended: spec=%+v ann=%+v", gotActive.Spec.Suspend, gotActive.Annotations)
	}
	if _, tagged := gotUser.Annotations[wellknown.AnnotationDiagnosisCode]; tagged {
		t.Fatalf("user-paused box should not get workspace diagnosis tag, got %+v", gotUser.Annotations)
	}

	// Unsuspending the workspace resumes only the box it suspended.
	ws.Spec.Suspend = false
	if err := r.syncDevBoxSuspension(t.Context(), ws, ns); err != nil {
		t.Fatalf("syncDevBoxSuspension(false): %v", err)
	}
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(runningBox), &gotActive)
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(userPausedBox), &gotUser)
	if gotActive.Spec.Suspend == nil || *gotActive.Spec.Suspend {
		t.Fatalf("expected active box resumed, got suspend=%+v", gotActive.Spec.Suspend)
	}
	if _, tagged := gotActive.Annotations[wellknown.AnnotationDiagnosisCode]; tagged {
		t.Fatalf("expected workspace diagnosis annotation cleared, got %+v", gotActive.Annotations)
	}
	if gotUser.Spec.Suspend == nil || !*gotUser.Spec.Suspend {
		t.Fatalf("user-paused box must stay suspended, got %+v", gotUser.Spec.Suspend)
	}
}

func TestTidalResourcePoolDailyLifecycleWarmingAndVolumeAttachment(t *testing.T) {
	s := workspaceTestScheme(t)
	sh, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Validation: missing nodeSelector is rejected as Invalid.
	badNoSel := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-bad-sel"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName: "Bad Tidal",
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
				Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
			},
		},
	}
	cVal := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(badNoSel).WithObjects(badNoSel).Build()
	rVal := &ResourcePoolReconciler{Client: cVal}
	if _, err := rVal.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: badNoSel.Name}}); err != nil {
		t.Fatalf("Reconcile %s: %v", badNoSel.Name, err)
	}
	var gotBad workspacev1alpha1.ResourcePool
	_ = cVal.Get(t.Context(), client.ObjectKey{Name: badNoSel.Name}, &gotBad)
	if gotBad.Status.Phase != "Invalid" {
		t.Fatalf("%s phase = %q, want Invalid", badNoSel.Name, gotBad.Status.Phase)
	}
	cond := meta.FindStatusCondition(gotBad.Status.Conditions, condCapacity)
	if cond == nil || cond.Reason != "SelectorRequired" {
		t.Fatalf("%s cond = %+v, want reason SelectorRequired", badNoSel.Name, cond)
	}

	// 2. Full day-night lifecycle.
	preDrain := int32(600)
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-h800-rdma"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:  "Tidal H800 RDMA",
			Provisioning: wellknown.ProvisioningTidal,
			RDMAEnabled:  true,
			NodeSelector: map[string]string{wellknown.LabelNodePool: "tidal-h800-rdma"},
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
				Kind:            workspacev1alpha1.ResourcePoolAvailabilityTidal,
				DesiredState:    workspacev1alpha1.ResourcePoolDesiredAuto,
				Timezone:        "Asia/Shanghai",
				OnlineCron:      "0 21 * * *",
				DrainStartCron:  "30 7 * * *",
				OfflineCron:     "0 8 * * *",
				PreDrainSeconds: &preDrain,
			},
		},
	}
	mkTidalNode := func(name string, rdma bool) *corev1.Node {
		labels := map[string]string{
			wellknown.LabelNodePool:      "tidal-h800-rdma",
			wellknown.LabelNodeLifecycle: wellknown.NodeLifecycleTidal,
			"nvidia.com/gpu.product":     "NVIDIA-H800",
		}
		if rdma {
			labels["kubeport.scclabs.dev/rdma"] = "true"
		}
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
			Spec: corev1.NodeSpec{
				Taints: []corev1.Taint{
					{Key: wellknown.TaintTidalPool, Value: "tidal-h800-rdma", Effect: corev1.TaintEffectNoSchedule},
					{Key: wellknown.TaintNodeWarming, Value: "true", Effect: corev1.TaintEffectNoSchedule},
				},
			},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
				Allocatable: corev1.ResourceList{
					corev1.ResourceCPU:                    resource.MustParse("64"),
					corev1.ResourceMemory:                 resource.MustParse("512Gi"),
					corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
				},
			},
		}
	}
	nReady := mkTidalNode("tidal-n1", true)
	nUnwarmed := mkTidalNode("tidal-n2", false)

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "train-worker-0",
			Namespace: "acme",
			Labels:    map[string]string{wellknown.LabelWorkloadKind: wellknown.WorkloadTrain},
		},
		Spec:   corev1.PodSpec{NodeName: "tidal-n1"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	pvName := "pv-rwo-1"
	va := &storagev1.VolumeAttachment{
		ObjectMeta: metav1.ObjectMeta{Name: "va-1"},
		Spec: storagev1.VolumeAttachmentSpec{
			NodeName: "tidal-n1",
			Source:   storagev1.VolumeAttachmentSource{PersistentVolumeName: &pvName},
		},
		Status: storagev1.VolumeAttachmentStatus{Attached: true},
	}

	now := time.Date(2026, 11, 26, 21, 5, 0, 0, sh)
	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(pool, &storagev1.VolumeAttachment{}).
		WithIndex(&corev1.Pod{}, "spec.nodeName", func(obj client.Object) []string {
			p := obj.(*corev1.Pod)
			if p.Spec.NodeName == "" {
				return nil
			}
			return []string{p.Spec.NodeName}
		}).
		WithObjects(pool, nReady, nUnwarmed, pod, va).
		Build()
	r := &ResourcePoolReconciler{Client: c, Now: func() time.Time { return now }}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)}

	// 21:05 -> Online: n1 warming taint stripped, n2 keeps warming taint until RDMA is ready.
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Reconcile 21:05: %v", err)
	}
	var gotPool workspacev1alpha1.ResourcePool
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(pool), &gotPool)
	if gotPool.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStateOnline ||
		gotPool.Status.Phase != wellknown.PhaseRunning ||
		gotPool.Status.SchedulableNodes != 1 ||
		gotPool.Status.SchedulableGPU != 8 ||
		!kubeutil.IsConditionTrue(gotPool.Status.Conditions, condTidalWindow) ||
		kubeutil.IsConditionTrue(gotPool.Status.Conditions, condPoolDrained) {
		t.Fatalf("21:05 pool status = %+v conds=%+v", gotPool.Status, gotPool.Status.Conditions)
	}
	var gotN1, gotN2 corev1.Node
	_ = c.Get(t.Context(), client.ObjectKey{Name: "tidal-n1"}, &gotN1)
	_ = c.Get(t.Context(), client.ObjectKey{Name: "tidal-n2"}, &gotN2)
	if nodeHasTaint(gotN1.Spec.Taints, wellknown.TaintNodeWarming) {
		t.Fatalf("n1 should have warming taint removed once ready: %+v", gotN1.Spec.Taints)
	}
	if !nodeHasTaint(gotN2.Spec.Taints, wellknown.TaintNodeWarming) {
		t.Fatalf("n2 without RDMA must keep warming taint: %+v", gotN2.Spec.Taints)
	}

	// 07:35 -> PreDrain: adds TaintTidalDraining and zeroes schedulable capacity.
	now = time.Date(2026, 11, 27, 7, 35, 0, 0, sh)
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Reconcile 07:35: %v", err)
	}
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(pool), &gotPool)
	if gotPool.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain ||
		gotPool.Status.Phase != wellknown.PhaseDraining ||
		gotPool.Status.SchedulableGPU != 0 ||
		gotPool.Status.FreeGPU != 0 ||
		kubeutil.IsConditionTrue(gotPool.Status.Conditions, condTidalWindow) ||
		kubeutil.IsConditionTrue(gotPool.Status.Conditions, condPoolDrained) {
		t.Fatalf("07:35 PreDrain status = %+v conds=%+v", gotPool.Status, gotPool.Status.Conditions)
	}
	_ = c.Get(t.Context(), client.ObjectKey{Name: "tidal-n1"}, &gotN1)
	if !nodeHasTaint(gotN1.Spec.Taints, wellknown.TaintTidalDraining) {
		t.Fatalf("n1 should carry draining taint during PreDrain: %+v", gotN1.Spec.Taints)
	}

	// 07:45 -> Draining: 1 active pod + 1 attached VA => DrainingWorkloads=2, PoolDrained=False.
	now = time.Date(2026, 11, 27, 7, 45, 0, 0, sh)
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Reconcile 07:45 active: %v", err)
	}
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(pool), &gotPool)
	if gotPool.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStateDraining ||
		gotPool.Status.DrainingWorkloads != 2 ||
		kubeutil.IsConditionTrue(gotPool.Status.Conditions, condPoolDrained) {
		t.Fatalf("07:45 draining status = %+v conds=%+v", gotPool.Status, gotPool.Status.Conditions)
	}

	// Pod finishes, VA still attached -> still Draining.
	_ = c.Delete(t.Context(), pod)
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Reconcile pod deleted: %v", err)
	}
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(pool), &gotPool)
	if gotPool.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStateDraining ||
		gotPool.Status.DrainingWorkloads != 1 ||
		kubeutil.IsConditionTrue(gotPool.Status.Conditions, condPoolDrained) {
		t.Fatalf("after pod delete with VA attached status = %+v", gotPool.Status)
	}

	// VA detaches -> Drained (PoolDrained=True).
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(va), va); err != nil {
		t.Fatalf("get va: %v", err)
	}
	va.Status.Attached = false
	if err := c.Status().Update(t.Context(), va); err != nil {
		t.Fatalf("update va status: %v", err)
	}
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Reconcile VA detached: %v", err)
	}
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(pool), &gotPool)
	if gotPool.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStateDrained ||
		gotPool.Status.DrainingWorkloads != 0 ||
		!kubeutil.IsConditionTrue(gotPool.Status.Conditions, condPoolDrained) {
		t.Fatalf("after VA detach status = %+v conds=%+v", gotPool.Status, gotPool.Status.Conditions)
	}

	// 08:05 Nodes removed -> Phase=Offline, AvailabilityState=Offline.
	now = time.Date(2026, 11, 27, 8, 5, 0, 0, sh)
	_ = c.Delete(t.Context(), nReady)
	_ = c.Delete(t.Context(), nUnwarmed)
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Reconcile offline: %v", err)
	}
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(pool), &gotPool)
	if gotPool.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStateOffline ||
		gotPool.Status.Phase != wellknown.PhaseOffline ||
		!kubeutil.IsConditionTrue(gotPool.Status.Conditions, condPoolDrained) {
		t.Fatalf("offline status = %+v", gotPool.Status)
	}

	// 21:05 Next night: node rejoins with RDMA -> Online, draining taint cleared.
	now = time.Date(2026, 11, 27, 21, 5, 0, 0, sh)
	rejoined := mkTidalNode("tidal-n1", true)
	rejoined.Spec.Taints = append(rejoined.Spec.Taints, corev1.Taint{
		Key: wellknown.TaintTidalDraining, Value: "tidal-h800-rdma", Effect: corev1.TaintEffectNoSchedule,
	})
	_ = c.Create(t.Context(), rejoined)
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Reconcile rejoin: %v", err)
	}
	_ = c.Get(t.Context(), client.ObjectKeyFromObject(pool), &gotPool)
	if gotPool.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStateOnline ||
		gotPool.Status.SchedulableGPU != 8 {
		t.Fatalf("rejoin status = %+v", gotPool.Status)
	}
	_ = c.Get(t.Context(), client.ObjectKey{Name: "tidal-n1"}, &gotN1)
	if nodeHasTaint(gotN1.Spec.Taints, wellknown.TaintTidalDraining) || nodeHasTaint(gotN1.Spec.Taints, wellknown.TaintNodeWarming) {
		t.Fatalf("rejoined node should have warming/draining taints stripped, got %+v", gotN1.Spec.Taints)
	}
}

func nodeHasTaint(taints []corev1.Taint, key string) bool {
	for _, t := range taints {
		if t.Key == key {
			return true
		}
	}
	return false
}

func TestResourcePoolNodeSlotsAndReclaimableSpot(t *testing.T) {
	s := workspaceTestScheme(t)
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "elastic-h800-rdma"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:  "Elastic H800",
			RDMAEnabled:  true,
			GPUModel:     "h800",
			Provisioning: wellknown.ProvisioningOnDemand,
			NodeSelector: map[string]string{"pool": "h800"},
		},
	}
	n1 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-1", Labels: map[string]string{"pool": "h800"}},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                           resource.MustParse("64"),
				corev1.ResourceMemory:                        resource.MustParse("512Gi"),
				corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("4"),
			},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	n2 := n1.DeepCopy()
	n2.Name = "node-2"

	onDemandPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "od-1", Namespace: "ws-a",
			Labels: map[string]string{wellknown.LabelQueueClass: wellknown.QueueClassOnDemand},
		},
		Spec: corev1.PodSpec{
			NodeName:          "node-1",
			PriorityClassName: wellknown.PriorityDevBox,
			Containers: []corev1.Container{{
				Name: "c",
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceCPU:                           resource.MustParse("16"),
					corev1.ResourceMemory:                        resource.MustParse("128Gi"),
					corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("3"),
				}},
			}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	spotPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "spot-1", Namespace: "ws-b",
			Labels: map[string]string{wellknown.LabelQueueClass: wellknown.QueueClassSpot},
		},
		Spec: corev1.PodSpec{
			NodeName:          "node-2",
			PriorityClassName: wellknown.PrioritySpotOpportunistic,
			Containers: []corev1.Container{{
				Name: "c",
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceCPU:                           resource.MustParse("32"),
					corev1.ResourceMemory:                        resource.MustParse("256Gi"),
					corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("3"),
				}},
			}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(pool).
		WithIndex(&corev1.Pod{}, "spec.nodeName", func(obj client.Object) []string {
			p := obj.(*corev1.Pod)
			if p.Spec.NodeName == "" {
				return nil
			}
			return []string{p.Spec.NodeName}
		}).
		WithObjects(pool, n1, n2, onDemandPod, spotPod).
		Build()
	r := &ResourcePoolReconciler{Client: c}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	var got workspacev1alpha1.ResourcePool
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(pool), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.FreeGPU != 2 || got.Status.ReclaimableSpotGPU != 3 {
		t.Fatalf("FreeGPU=%d ReclaimableSpotGPU=%d, want 2 and 3", got.Status.FreeGPU, got.Status.ReclaimableSpotGPU)
	}
	if len(got.Status.NodeSlots) != 2 {
		t.Fatalf("len(NodeSlots) = %d, want 2", len(got.Status.NodeSlots))
	}
	if got.Status.NodeSlots[0].Node != "node-1" || got.Status.NodeSlots[0].FreeGPU != 1 || got.Status.NodeSlots[0].ReclaimableSpotGPU != 0 || got.Status.NodeSlots[0].FreeCPU != 48 {
		t.Fatalf("node-1 slot = %+v", got.Status.NodeSlots[0])
	}
	if got.Status.NodeSlots[1].Node != "node-2" || got.Status.NodeSlots[1].FreeGPU != 1 || got.Status.NodeSlots[1].ReclaimableSpotGPU != 3 || got.Status.NodeSlots[1].ReclaimableSpotCPU != 32 {
		t.Fatalf("node-2 slot = %+v", got.Status.NodeSlots[1])
	}
}

func TestWorkspaceAllocatedGPUsTracksOnDemandAndIgnoresSpot(t *testing.T) {
	s := workspaceTestScheme(t)
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "alpha"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Alpha",
			ComputeQuotas: []workspacev1alpha1.WorkspaceComputeQuota{
				{GPUModel: "h800", RDMA: true, GuaranteedGPUs: 8},
			},
		},
	}
	ns := wellknown.WorkspaceNamespace("alpha")
	odDevbox := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "box-1", Namespace: ns,
			Labels: map[string]string{wellknown.LabelQueueClass: wellknown.QueueClassOnDemand},
		},
		Spec: corev1.PodSpec{
			PriorityClassName: wellknown.PriorityDevBox,
			NodeSelector: map[string]string{
				wellknown.LabelGPUModel:    "h800",
				wellknown.LabelNetworkRDMA: "true",
			},
			Containers: []corev1.Container{{
				Name: "c",
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("2"),
				}},
			}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	spotTrain := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "spot-job", Namespace: ns,
			Labels: map[string]string{wellknown.LabelQueueClass: wellknown.QueueClassSpot},
		},
		Spec: corev1.PodSpec{
			PriorityClassName: wellknown.PrioritySpotOpportunistic,
			NodeSelector: map[string]string{
				wellknown.LabelGPUModel:    "h800",
				wellknown.LabelNetworkRDMA: "true",
			},
			Containers: []corev1.Container{{
				Name: "c",
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("4"),
				}},
			}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(ws).
		WithObjects(ws, odDevbox, spotTrain).
		Build()
	r := &WorkspaceReconciler{Client: c}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}); err != nil {
		t.Fatalf("Reconcile workspace: %v", err)
	}

	var got workspacev1alpha1.Workspace
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(ws), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.AllocatedGPUs["h800-rdma"] != 2 || len(got.Status.AllocatedGPUs) != 1 {
		t.Fatalf("AllocatedGPUs = %+v, want map[h800-rdma:2]", got.Status.AllocatedGPUs)
	}
}
