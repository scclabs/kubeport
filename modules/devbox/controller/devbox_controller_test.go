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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	apischeme "github.com/scclabs/kubeport/apis/scheme"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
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

func TestDevBoxFinalizesEvenWithoutNamespace(t *testing.T) {
	scheme := testScheme(t)
	now := metav1.NewTime(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "box1",
			Namespace:         "acme",
			Finalizers:        []string{wellknown.FinalizerDevbox},
			DeletionTimestamp: &now,
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:    "acme",
			Image:        "ubuntu:24.04",
			ResourcePool: "cpu",
			InstanceType: "2c4g",
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(db).WithStatusSubresource(db).Build()
	r := &DevBoxReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "acme", Name: "box1"}}); err != nil {
		t.Fatalf("Reconcile deleting DevBox without namespace: %v", err)
	}
	var got devboxv1alpha1.DevBox
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(db), &got); err == nil {
		if kubeutil.HasFinalizer(&got, wellknown.FinalizerDevbox) {
			t.Fatal("finalizer should have been removed even when namespace does not exist")
		}
	}
}

func TestDevBoxResumeFromPausedRefreshesLastActiveAtAndClearsPausedCondition(t *testing.T) {
	scheme := testScheme(t)
	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	stale := metav1.NewTime(baseTime.Add(-2 * time.Hour))

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}
	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "box1",
			Namespace:  "acme",
			Generation: 2,
			Finalizers: []string{wellknown.FinalizerDevbox},
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:           "acme",
			Image:               "ubuntu:24.04",
			ResourcePool:        "cpu",
			InstanceType:        "2c4g",
			IdleShutdownMinutes: 30,
		},
		Status: devboxv1alpha1.DevBoxStatus{
			ObservedGeneration: 1,
			Phase:              wellknown.PhasePaused,
			LastActiveAt:       &stale,
			Conditions: []metav1.Condition{{
				Type: condPaused, Status: metav1.ConditionTrue, Reason: "UserPaused",
			}},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, it, db).WithStatusSubresource(db).Build()
	r := &DevBoxReconciler{Client: c, Now: func() time.Time { return baseTime }}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}); err != nil {
		t.Fatalf("Reconcile resumed DevBox: %v", err)
	}
	var got devboxv1alpha1.DevBox
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(db), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase == wellknown.PhasePaused {
		t.Fatalf("resumed DevBox immediately re-paused because stale LastActiveAt was not refreshed")
	}
	if got.Status.LastActiveAt == nil || !got.Status.LastActiveAt.Time.Equal(baseTime) {
		t.Fatalf("LastActiveAt = %v, want %v", got.Status.LastActiveAt, baseTime)
	}
	for _, cond := range got.Status.Conditions {
		if cond.Type == condPaused && cond.Status != metav1.ConditionFalse {
			t.Fatalf("condPaused should be False when active, got %+v", cond)
		}
	}
}

func TestAICoderCreatesPVCServiceAndHonorsResourcePool(t *testing.T) {
	scheme := testScheme(t)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}
	rp := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "free"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			NodeSelector: map[string]string{"pool": "free"},
		},
	}
	ac := &devboxv1alpha1.AICoder{
		ObjectMeta: metav1.ObjectMeta{Name: "coder1", Namespace: "acme"},
		Spec: devboxv1alpha1.AICoderSpec{
			Workspace:    "acme",
			ResourcePool: "free",
			InstanceType: "2c4g",
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, it, rp, ac).WithStatusSubresource(ac).Build()
	r := &AICoderReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ac)}); err != nil {
		t.Fatalf("Reconcile AICoder: %v", err)
	}

	var pvc corev1.PersistentVolumeClaim
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: wellknown.DevBoxSystemDiskClaim("coder1")}, &pvc); err != nil {
		t.Fatalf("AICoder did not create system disk PVC: %v", err)
	}
	var svc corev1.Service
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "coder1"}, &svc); err != nil {
		t.Fatalf("AICoder did not create ClusterIP Service: %v", err)
	}
	var pod corev1.Pod
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "coder1"}, &pod); err != nil {
		t.Fatalf("AICoder did not create Pod: %v", err)
	}
	if pod.Spec.NodeSelector["pool"] != "free" {
		t.Fatalf("AICoder pod missing ResourcePool nodeSelector: %v", pod.Spec.NodeSelector)
	}
	if pod.Labels[wellknown.LabelWorkloadKind] != wellknown.WorkloadAICoder {
		t.Fatalf("AICoder pod workload-kind = %q, want %q", pod.Labels[wellknown.LabelWorkloadKind], wellknown.WorkloadAICoder)
	}

	var got devboxv1alpha1.AICoder
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(ac), &got); err != nil {
		t.Fatal(err)
	}
	for _, cond := range got.Status.Conditions {
		if cond.Type == condPod && cond.Status == metav1.ConditionTrue {
			t.Fatalf("condPod must not be True before pod is ready: %+v", cond)
		}
	}
}
