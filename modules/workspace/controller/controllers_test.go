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
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func workspaceTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("corev1 AddToScheme: %v", err)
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
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta1"}})
	mapper.Add(schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta1", Kind: "ClusterQueue"}, meta.RESTScopeRoot)
	mapper.Add(schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta1", Kind: "LocalQueue"}, meta.RESTScopeNamespace)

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
