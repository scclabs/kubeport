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
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	apischeme "github.com/scclabs/kubeport/apis/scheme"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/infer/pkg/inferpack"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := apischeme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestInferRevisionHashStableAcrossReplicaScaleAndUpdatesServicePort(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: "acme", UID: types.UID("uid-qwen"), Generation: 1},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:0.7",
			InstanceType: "1xh800",
			Replicas:     1,
			Port:         8000,
			Rollout:      &inferv1alpha1.InferRolloutSpec{Strategy: "Canary"},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, svc).WithStatusSubresource(svc).Build()
	r := &InferServiceReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile #1: %v", err)
	}
	var got inferv1alpha1.InferService
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(svc), &got); err != nil {
		t.Fatal(err)
	}
	rev1 := got.Status.CurrentRevision
	// Unready canary must NOT report "canary replicas are healthy".
	for _, cond := range got.Status.Conditions {
		if cond.Type == condCanary {
			if cond.Status != metav1.ConditionFalse || strings.Contains(cond.Message, "healthy") {
				t.Fatalf("unexpected canary condition when unready: %+v", cond)
			}
		}
	}

	// Scaling replicas + bumping Generation must keep PodRevisionHash identical.
	got.Spec.Replicas = 2
	got.Generation = 2
	if err := c.Update(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile #2: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(svc), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.CurrentRevision != rev1 {
		t.Fatalf("scaling replicas changed revision: %q -> %q", rev1, got.Status.CurrentRevision)
	}

	// Changing spec.port updates the ClusterIP Service port AND changes revision.
	got.Spec.Port = 9000
	got.Generation = 3
	if err := c.Update(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile #3: %v", err)
	}
	var ksvc corev1.Service
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "qwen"}, &ksvc); err != nil {
		t.Fatal(err)
	}
	if len(ksvc.Spec.Ports) != 1 || ksvc.Spec.Ports[0].Port != 9000 {
		t.Fatalf("Service port not updated: %+v", ksvc.Spec.Ports)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(svc), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.CurrentRevision == rev1 {
		t.Fatalf("changing spec.port should bump pod revision hash")
	}
}

func TestInferServiceLWSOwnershipSelectorAndReplicaCounting(t *testing.T) {
	scheme := testScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{inferpack.LeaderWorkerSetGVK.GroupVersion()})
	mapper.Add(inferpack.LeaderWorkerSetGVK, meta.RESTScopeNamespace)

	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "8xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 32, Memory: "256Gi"},
	}
	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen-dist", Namespace: "acme", UID: types.UID("uid-dist")},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:0.7",
			Model:        "qwen-72b",
			InstanceType: "8xh800",
			Replicas:     1,
			Distributed:  &inferv1alpha1.DistributedInferenceSpec{Workers: 3, Parallelism: "tensor", TensorParallelSize: 4},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).WithObjects(it, svc).WithStatusSubresource(svc).Build()
	r := &InferServiceReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile LWS #1: %v", err)
	}

	// Verify LWS carries ControllerReference and full pod template.
	var lws unstructured.Unstructured
	lws.SetGroupVersionKind(inferpack.LeaderWorkerSetGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "qwen-dist"}, &lws); err != nil {
		t.Fatalf("LWS not created: %v", err)
	}
	if !metav1.IsControlledBy(&lws, svc) {
		t.Fatalf("LWS missing ControllerReference: %+v", lws.GetOwnerReferences())
	}
	// DeepCopy must succeed (verifies no non-JSON map[string]string inside unstructured).
	_ = lws.DeepCopy()

	// Verify Service selector targets only leader pods (worker-index: "0").
	var ksvc corev1.Service
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "qwen-dist"}, &ksvc); err != nil {
		t.Fatal(err)
	}
	if ksvc.Spec.Selector[inferpack.LabelLWSWorkerIndex] != "0" {
		t.Fatalf("LWS Service selector missing worker-index=0: %v", ksvc.Spec.Selector)
	}

	// Create one ready LWS leader pod + one worker pod (not directly owned by InferService).
	rev := inferpack.PodRevisionHash(svc, nil, &it.Spec)
	leader := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "qwen-dist-0",
			Namespace: "acme",
			Labels: map[string]string{
				"kubeport.scclabs.dev/service":  "qwen-dist",
				"kubeport.scclabs.dev/revision": rev,
				inferpack.LabelLWSWorkerIndex:   "0",
			},
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	worker := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "qwen-dist-0-1",
			Namespace: "acme",
			Labels: map[string]string{
				"kubeport.scclabs.dev/service":  "qwen-dist",
				"kubeport.scclabs.dev/revision": rev,
				inferpack.LabelLWSWorkerIndex:   "1",
			},
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	if err := c.Create(context.Background(), leader); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(context.Background(), worker); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile LWS #2: %v", err)
	}
	var got inferv1alpha1.InferService
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(svc), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.TotalReplicas != 1 || got.Status.ReadyReplicas != 1 || got.Status.UpdatedReplicas != 1 {
		t.Fatalf("LWS replica counts = total:%d ready:%d updated:%d, want 1/1/1", got.Status.TotalReplicas, got.Status.ReadyReplicas, got.Status.UpdatedReplicas)
	}
}

func TestInferUnreadyRolloutRollbackNotDeadlockedAndTenantIsolation(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "llm", Namespace: "acme", UID: types.UID("uid-llm")},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:good",
			InstanceType: "1xh800",
			Replicas:     1,
		},
	}
	// Broken unready pod from previous bad revision must still be replaced even when unavailable == maxUnavailable (1).
	brokenPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "llm-0",
			Namespace: "acme",
			Labels: map[string]string{
				"kubeport.scclabs.dev/service":  "llm",
				"kubeport.scclabs.dev/revision": "bad-rev",
			},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "infer.scclabs.dev/v1alpha1", Kind: "InferService",
				Name: svc.Name, UID: svc.UID, Controller: &[]bool{true}[0],
			}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}
	spoof := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "spoof", Namespace: "acme"},
		Spec:       inferv1alpha1.InferServiceSpec{Workspace: "other", Image: "vllm:0.7", InstanceType: "1xh800", Replicas: 1},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, ws, svc, brokenPod, spoof).WithStatusSubresource(svc, spoof).Build()
	r := &InferServiceReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile rollback: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(brokenPod), &corev1.Pod{}); err == nil {
		t.Fatal("unready stale pod should have been deleted for rollback instead of deadlocking")
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(spoof)}); err != nil {
		t.Fatal(err)
	}
	var gotSpoof inferv1alpha1.InferService
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(spoof), &gotSpoof)
	if gotSpoof.Status.Phase != "Failed" {
		t.Fatalf("spoof status phase = %q, want Failed", gotSpoof.Status.Phase)
	}
}
