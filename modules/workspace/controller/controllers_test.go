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

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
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
		WithStatusSubresource(pool).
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

func TestQueueRejectsCrossTenantWorkspace(t *testing.T) {
	s := workspaceTestScheme(t)
	q := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "q1", Namespace: "acme"},
		Spec:       workspacev1alpha1.QueueSpec{Workspace: "other"},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(q).WithObjects(q).Build()
	r := &QueueReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var got workspacev1alpha1.Queue
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(q), &got); err != nil {
		t.Fatalf("Get queue: %v", err)
	}
	if got.Status.State != "Invalid" {
		t.Fatalf("State = %q, want Invalid", got.Status.State)
	}
}

func TestQueueFinalizerLifecycle(t *testing.T) {
	s := workspaceTestScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta2"}})
	mapper.Add(schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta2", Kind: "ResourceFlavor"}, meta.RESTScopeRoot)
	mapper.Add(schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta2", Kind: "ClusterQueue"}, meta.RESTScopeRoot)
	mapper.Add(schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta2", Kind: "LocalQueue"}, meta.RESTScopeNamespace)

	q := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "q1", Namespace: "acme"},
		Spec:       workspacev1alpha1.QueueSpec{Workspace: "acme", ResourcePool: "h100"},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(q).WithObjects(q).Build()
	r := &QueueReconciler{Client: c, RESTMapper: mapper}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Reconcile create: %v", err)
	}
	var got workspacev1alpha1.Queue
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(q), &got); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !kubeutil.HasFinalizer(&got, finalizerQueue) {
		t.Fatalf("expected finalizer %q on queue, got %v", finalizerQueue, got.Finalizers)
	}

	if err := c.Delete(context.Background(), &got); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Reconcile cleanup: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(q), &got); err == nil {
		t.Fatalf("expected queue to be deleted after finalizer cleanup, finalizers=%v", got.Finalizers)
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

func TestDedicatedPoolRequiresNodeSelectorAndSyncsTaintsWithFinalizer(t *testing.T) {
	s := workspaceTestScheme(t)

	// 1. Dedicated pool with empty nodeSelector is rejected as Invalid.
	badPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-dedicated"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:           "Bad Dedicated",
			ReservedForWorkspaces: []string{"ws-pro"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(badPool).WithObjects(badPool).Build()
	r := &ResourcePoolReconciler{Client: c}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: badPool.Name}}); err != nil {
		t.Fatalf("Reconcile bad pool: %v", err)
	}
	var gotBad workspacev1alpha1.ResourcePool
	if err := c.Get(t.Context(), types.NamespacedName{Name: badPool.Name}, &gotBad); err != nil {
		t.Fatal(err)
	}
	if gotBad.Status.Phase != "Invalid" {
		t.Fatalf("Phase = %q, want Invalid", gotBad.Status.Phase)
	}

	// 2. Dedicated pool with nodeSelector applies dedicated taint, strips auto-pool label,
	// preserves existing nvidia.com/gpu taint, and cleans up on node removal and deletion.
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-pro-h800"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:           "Pro H800",
			NodeSelector:          map[string]string{wellknown.LabelNodePool: "ws-pro-h800"},
			ReservedForWorkspaces: []string{"ws-pro"},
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
		t.Fatalf("Reconcile dedicated pool: %v", err)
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

func TestQueueRejectsUnauthorizedDedicatedPool(t *testing.T) {
	s := workspaceTestScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta2"}})
	mapper.Add(schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta2", Kind: "ResourceFlavor"}, meta.RESTScopeRoot)
	mapper.Add(schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta2", Kind: "ClusterQueue"}, meta.RESTScopeRoot)
	mapper.Add(schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta2", Kind: "LocalQueue"}, meta.RESTScopeNamespace)

	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "vip-h800"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			NodeSelector:          map[string]string{wellknown.LabelNodePool: "vip-h800"},
			ReservedForWorkspaces: []string{"other-ws"},
		},
	}
	q := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "q-vip", Namespace: "acme"},
		Spec:       workspacev1alpha1.QueueSpec{Workspace: "acme", ResourcePool: "vip-h800", NominalQuota: 4},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(q).WithObjects(ws, pool, q).Build()
	r := &QueueReconciler{Client: c, RESTMapper: mapper}

	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var got workspacev1alpha1.Queue
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(q), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.State != "Invalid" {
		t.Fatalf("Queue status.state = %q, want Invalid", got.Status.State)
	}
}

func TestQueueMaterializesResourceFlavorAndSyncsStatusAndSSHKeyDefaults(t *testing.T) {
	s := workspaceTestScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta2"}})
	mapper.Add(tenancy.VersionsFor("v1beta2").ResourceFlavor, meta.RESTScopeRoot)
	mapper.Add(tenancy.VersionsFor("v1beta2").ClusterQueue, meta.RESTScopeRoot)
	mapper.Add(tenancy.VersionsFor("v1beta2").LocalQueue, meta.RESTScopeNamespace)

	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "h100"},
		Spec:       workspacev1alpha1.ResourcePoolSpec{NodeSelector: map[string]string{"pool": "h100"}},
	}
	q := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "q-train", Namespace: "acme"},
		Spec:       workspacev1alpha1.QueueSpec{Workspace: "acme", ResourcePool: "h100", NominalQuota: 8},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(q).WithObjects(pool, q).Build()
	qr := &QueueReconciler{Client: c, RESTMapper: mapper}

	if _, err := qr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Queue Reconcile 1: %v", err)
	}
	var rf unstructured.Unstructured
	rf.SetGroupVersionKind(tenancy.VersionsFor("v1beta2").ResourceFlavor)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "h100"}, &rf); err != nil {
		t.Fatalf("expected ResourceFlavor h100: %v", err)
	}
	rfRV := rf.GetResourceVersion()

	// Populate ClusterQueue status and re-reconcile: ResourceFlavor should not be updated,
	// while Queue.Status reflects RunningJobs / PendingJobs / AdmittedGPU / State.
	var cq unstructured.Unstructured
	cq.SetGroupVersionKind(tenancy.VersionsFor("v1beta2").ClusterQueue)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "acme-q-train"}, &cq); err != nil {
		t.Fatalf("get ClusterQueue: %v", err)
	}
	cq.Object["status"] = map[string]any{
		"admittedWorkloads": int64(2),
		"pendingWorkloads":  int64(1),
		"flavorsUsage": []any{map[string]any{
			"name": "h100",
			"resources": []any{map[string]any{
				"name":  kubeutil.ResourceNVIDIA,
				"total": "8",
			}},
		}},
	}
	if err := c.Update(t.Context(), &cq); err != nil {
		t.Fatalf("update ClusterQueue status: %v", err)
	}
	if _, err := qr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Queue Reconcile 2: %v", err)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Name: "h100"}, &rf); err != nil {
		t.Fatal(err)
	}
	if rf.GetResourceVersion() != rfRV {
		t.Fatalf("expected no-op ResourceFlavor update to be skipped (RV %s -> %s)", rfRV, rf.GetResourceVersion())
	}
	var gotQ workspacev1alpha1.Queue
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(q), &gotQ); err != nil {
		t.Fatal(err)
	}
	if gotQ.Status.RunningJobs != 2 || gotQ.Status.PendingJobs != 1 || gotQ.Status.AdmittedGPU != 8 || gotQ.Status.State != "Closed" {
		t.Fatalf("Queue status = %+v, want RunningJobs=2 PendingJobs=1 AdmittedGPU=8 State=Closed", gotQ.Status)
	}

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

func TestAutoAllocateResourcePoolClaimsIdleNodesAndSlices(t *testing.T) {
	s := workspaceTestScheme(t)
	g8 := int32(8)
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-pro"},
		Spec:       workspacev1alpha1.WorkspaceSpec{DisplayName: "Pro"},
	}
	wholeIT := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-h800-8x"},
		Spec: workspacev1alpha1.InstanceTypeSpec{
			DisplayName:    "8x H800",
			CPU:            32,
			Memory:         "256Gi",
			GPU:            &g8,
			GPUType:        "NVIDIA-H800",
			IsResourceSpec: true,
		},
	}
	mkNode := func(name string) *corev1.Node {
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: name,
				Labels: map[string]string{
					"nvidia.com/gpu.product": "NVIDIA-H800",
					wellknown.LabelAutoPool:  "elastic-h800",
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
	busyNode := mkNode("node-busy")
	idleNode1 := mkNode("node-idle-1")
	idleNode2 := mkNode("node-idle-2")
	activePod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "running-devbox",
			Namespace: "ws-other",
			Labels:    map[string]string{wellknown.LabelWorkloadKind: wellknown.WorkloadDevBox},
		},
		Spec:   corev1.PodSpec{NodeName: "node-busy"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "ded-h800"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:           "Dedicated H800",
			ReservedForWorkspaces: []string{"ws-pro"},
			AutoAllocate: &workspacev1alpha1.ResourcePoolAutoAllocate{
				InstanceType: "gpu-h800-8x",
				NodeCount:    2,
			},
		},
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
		WithObjects(ws, wholeIT, busyNode, idleNode1, idleNode2, activePod, pool).
		Build()
	r := &ResourcePoolReconciler{Client: c}

	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: pool.Name}}); err != nil {
		t.Fatalf("reconcile AutoAllocate pool: %v", err)
	}

	// P0-1: Workspace.Spec.ResourcePools must NOT be touched.
	var gotWS workspacev1alpha1.Workspace
	if err := c.Get(t.Context(), types.NamespacedName{Name: "ws-pro"}, &gotWS); err != nil {
		t.Fatal(err)
	}
	if len(gotWS.Spec.ResourcePools) != 0 {
		t.Fatalf("AutoAllocate mutated Workspace.Spec.ResourcePools: %v", gotWS.Spec.ResourcePools)
	}

	var gotPool workspacev1alpha1.ResourcePool
	if err := c.Get(t.Context(), types.NamespacedName{Name: pool.Name}, &gotPool); err != nil {
		t.Fatal(err)
	}
	if gotPool.Status.Phase != wellknown.PhaseRunning || len(gotPool.Status.AllocatedNodes) != 2 {
		t.Fatalf("pool status = %+v, want Running with 2 AllocatedNodes", gotPool.Status)
	}
	for _, n := range gotPool.Status.AllocatedNodes {
		if n == "node-busy" {
			t.Fatalf("AutoAllocate selected busy node %q", n)
		}
	}

	// P0-3: Sliced InstanceTypes (1x..8x) must be synthesized and attached to pool.Spec.InstanceTypes.
	for _, wantIT := range []string{"gpu-h800-1x", "gpu-h800-2x", "gpu-h800-4x", "gpu-h800-8x"} {
		found := false
		for _, gotIT := range gotPool.Spec.InstanceTypes {
			if gotIT == wantIT {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected sliced flavor %q in pool.Spec.InstanceTypes, got %v", wantIT, gotPool.Spec.InstanceTypes)
		}
	}

	// Dedicated taint and LabelNodePool applied to idle-1; LabelAutoPool stripped.
	var n1 corev1.Node
	if err := c.Get(t.Context(), types.NamespacedName{Name: "node-idle-1"}, &n1); err != nil {
		t.Fatal(err)
	}
	if n1.Labels[wellknown.LabelNodePool] != pool.Name || n1.Labels[wellknown.LabelAutoPool] != "" {
		t.Fatalf("unexpected labels on claimed node: %v", n1.Labels)
	}
	if len(n1.Spec.Taints) != 1 || n1.Spec.Taints[0].Key != wellknown.TaintDedicatedPool {
		t.Fatalf("expected dedicated taint on claimed node, got %+v", n1.Spec.Taints)
	}

	// Shrink to 1 node and verify node-idle-2 has both taint and LabelNodePool stripped cleanly.
	gotPool.Spec.AutoAllocate.NodeCount = 1
	if err := c.Update(t.Context(), &gotPool); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: pool.Name}}); err != nil {
		t.Fatalf("reconcile shrink pool: %v", err)
	}
	var n2 corev1.Node
	if err := c.Get(t.Context(), types.NamespacedName{Name: "node-idle-2"}, &n2); err != nil {
		t.Fatal(err)
	}
	if n2.Labels[wellknown.LabelNodePool] != "" || len(n2.Spec.Taints) != 0 {
		t.Fatalf("released node still has pool label or taint: labels=%v taints=%+v", n2.Labels, n2.Spec.Taints)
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
