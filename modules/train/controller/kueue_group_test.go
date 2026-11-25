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
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/train/pkg/trainpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// kueueWorkloadGVK is the Kueue Workload kind as the apiserver serves it.
var kueueWorkloadGVK = schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta2", Kind: "Workload"}

// kueueMapper teaches the fake client that Kueue Workloads are namespaced
// resources; without it, a Workload lookup would fail with NoKindMatch.
func kueueMapper() meta.RESTMapper {
	m := meta.NewDefaultRESTMapper([]schema.GroupVersion{kueueWorkloadGVK.GroupVersion()})
	m.Add(kueueWorkloadGVK, meta.RESTScopeNamespace)
	return m
}

// kueueWorkload is the Workload Kueue creates for a pod group. Its name is the
// pod-group name, which is what kubeport must delete to release the group.
func kueueWorkload(name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(kueueWorkloadGVK)
	u.SetNamespace("acme")
	u.SetName(name)
	return u
}

// groupJob is a multi-node TrainJob on a Kueue queue, the only shape that
// creates a Kueue pod group.
func groupJob(name string, attempt, maxRetries int32) *trainv1alpha1.TrainJob {
	return &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  "acme",
			UID:        types.UID("uid-" + name),
			Finalizers: []string{wellknown.FinalizerTrainJob},
		},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace:    "acme",
			Framework:    trainv1alpha1.FrameworkTorch,
			Image:        "pytorch:latest",
			ResourcePool: "gpu",
			Queue:        "train",
			InstanceType: "1xh800",
			Workers:      2,
			MaxRetries:   maxRetries,
		},
		Status: trainv1alpha1.TrainJobStatus{Phase: wellknown.PhaseRunning, Attempt: attempt},
	}
}

// groupPod is one rank of a pod group, carrying the Kueue finalizer Kueue puts
// on every pod it admits.
func groupPod(job *trainv1alpha1.TrainJob, rank int, phase corev1.PodPhase) *corev1.Pod {
	labels := trainpack.Labels(job)
	labels["kubeport.scclabs.dev/rank"] = string(rune('0' + rank))
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            trainpack.WorkerName(job, int32(rank)),
			Namespace:       "acme",
			Labels:          labels,
			Finalizers:      []string{wellknown.FinalizerKueuePod},
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(job)},
		},
		Status: corev1.PodStatus{Phase: phase},
	}
}

// instanceFixture and poolFixture are the objects a running job reconciles
// against. Without them the reconciler returns before it reaches the retry and
// final-failure branches.
func instanceFixture() *workspacev1alpha1.InstanceType {
	return &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
}

func poolFixture() *workspacev1alpha1.ResourcePool {
	return &workspacev1alpha1.ResourcePool{ObjectMeta: metav1.ObjectMeta{Name: "gpu"}}
}

func workloadGone(t *testing.T, c client.Client, name string) bool {
	t.Helper()
	u := kueueWorkload(name)
	err := c.Get(context.Background(), client.ObjectKeyFromObject(u), u)
	if apierrors.IsNotFound(err) {
		return true
	}
	if err != nil {
		t.Fatalf("get workload %s: %v", name, err)
	}
	return false
}

func reconcileJob(t *testing.T, r *TrainJobReconciler, job *trainv1alpha1.TrainJob) ctrl.Result {
	t.Helper()
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	return res
}

// Deleting a multi-node TrainJob must delete the Kueue Workload of its pod
// group. Kueue only releases a group's pod finalizers when the Workload itself
// is deleted, so without this the worker pods stay Terminating forever.
func TestTrainJobFinalizeReleasesKueuePodGroup(t *testing.T) {
	scheme := testScheme(t)
	now := metav1.NewTime(time.Now())
	job := groupJob("gp", 0, 0)
	job.DeletionTimestamp = &now
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(kueueMapper()).
		WithObjects(job, ws, instanceFixture(), poolFixture(), groupPod(job, 0, corev1.PodRunning), groupPod(job, 1, corev1.PodRunning), kueueWorkload("gp")).
		WithStatusSubresource(job).Build()
	r := &TrainJobReconciler{Client: c}

	reconcileJob(t, r, job)
	if !workloadGone(t, c, "gp") {
		t.Fatal("pod-group Workload survived TrainJob deletion; Kueue would hold its pods forever")
	}
}

// A retry must delete the failed attempt's Workload before the new attempt
// starts. The failed attempt's pods hold Kueue finalizers, so the retry waits
// for them to disappear; if their Workload is left admitted the wait never
// ends and the Workload keeps its GPU quota.
func TestTrainJobRetryReleasesFailedAttemptWorkload(t *testing.T) {
	scheme := testScheme(t)
	job := groupJob("rt", 0, 1)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(kueueMapper()).
		WithObjects(job, ws, instanceFixture(), poolFixture(), groupPod(job, 0, corev1.PodFailed), groupPod(job, 1, corev1.PodRunning), kueueWorkload("rt")).
		WithStatusSubresource(job).Build()
	r := &TrainJobReconciler{Client: c}

	reconcileJob(t, r, job)
	if !workloadGone(t, c, "rt") {
		t.Fatal("failed attempt's Workload survived the retry; its quota would never be released")
	}
	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Attempt != 1 {
		t.Fatalf("Attempt = %d, want 1", got.Status.Attempt)
	}
}

// When the job fails for good, the surviving siblings are deleted but the
// failed pods are kept for their logs. The deleted siblings must not keep the
// pod group active in Kueue, or the group never finishes and its quota is never
// released. kubeport therefore drops the Kueue finalizer on the pods it deletes.
func TestTrainJobFinalFailureLetsKueueFinishGroup(t *testing.T) {
	scheme := testScheme(t)
	job := groupJob("ff", 0, 0)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(kueueMapper()).
		WithObjects(job, ws, instanceFixture(), poolFixture(), groupPod(job, 0, corev1.PodFailed), groupPod(job, 1, corev1.PodRunning), kueueWorkload("ff")).
		WithStatusSubresource(job).Build()
	r := &TrainJobReconciler{Client: c}

	reconcileJob(t, r, job)

	var failed corev1.Pod
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "acme", Name: "ff-0"}, &failed); err != nil {
		t.Fatalf("failed pod must be kept for logs: %v", err)
	}
	var sibling corev1.Pod
	err := c.Get(context.Background(), client.ObjectKey{Namespace: "acme", Name: "ff-1"}, &sibling)
	if err == nil && hasKueueFinalizer(&sibling) {
		t.Fatal("deleted sibling still holds the Kueue finalizer; Kueue keeps the group active and never releases quota")
	}
}

func hasKueueFinalizer(p *corev1.Pod) bool {
	return slices.Contains(p.Finalizers, wellknown.FinalizerKueuePod)
}
