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
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apischeme "github.com/scclabs/kubeport/apis/scheme"
	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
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

func TestTrainJobFinalizeSucceeds(t *testing.T) {
	scheme := testScheme(t)
	now := metav1.NewTime(time.Now())
	job := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "job1",
			Namespace:         "acme",
			Finalizers:        []string{wellknown.FinalizerTrainJob},
			DeletionTimestamp: &now,
		},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace:    "acme",
			Framework:    trainv1alpha1.FrameworkTorch,
			Image:        "pytorch:latest",
			ResourcePool: "gpu",
			InstanceType: "1xh800",
			Workers:      2,
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job).WithStatusSubresource(job).Build()
	r := &TrainJobReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("finalize should not error: %v", err)
	}
}

func TestTrainJobWaitsForTerminatingFailedPodWithoutDoubleCountingRetries(t *testing.T) {
	scheme := testScheme(t)
	now := metav1.NewTime(time.Now())
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	job := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "retry-job",
			Namespace:  "acme",
			UID:        types.UID("uid-retry-job"),
			Finalizers: []string{wellknown.FinalizerTrainJob},
		},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace:    "acme",
			Framework:    trainv1alpha1.FrameworkTorch,
			Image:        "pytorch:latest",
			ResourcePool: "gpu",
			InstanceType: "1xh800",
			Workers:      1,
			MaxRetries:   2,
		},
		Status: trainv1alpha1.TrainJobStatus{
			Phase:   wellknown.PhaseRunning,
			Attempt: 1,
		},
	}
	// Pod already marked for deletion from previous retry pass.
	terminatingPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "retry-job-0",
			Namespace:         "acme",
			Labels:            map[string]string{"kubeport.scclabs.dev/job": "retry-job"},
			DeletionTimestamp: &now,
			Finalizers:        []string{"test/hold"},
			OwnerReferences:   []metav1.OwnerReference{kubeutil.OwnerRef(job)},
		},
		Status: corev1.PodStatus{Phase: corev1.PodFailed},
	}

	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	pool := &workspacev1alpha1.ResourcePool{ObjectMeta: metav1.ObjectMeta{Name: "gpu"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, ws, pool, job, terminatingPod).WithStatusSubresource(job).Build()
	r := &TrainJobReconciler{Client: c}

	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.RequeueAfter <= 0 {
		t.Fatal("expected requeue while waiting for terminating failed pod")
	}
	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Attempt != 1 {
		t.Fatalf("Attempt incremented while pod was still terminating: got %d, want 1", got.Status.Attempt)
	}
}

func TestTrainJobGroupPreservesSequentialOrderAndStopsOnFailure(t *testing.T) {
	scheme := testScheme(t)
	// Declared out of alphabetical order ("zebra" before "alpha") to verify
	// declaration order is preserved rather than sorted alphabetically.
	g := &trainv1alpha1.TrainJobGroup{
		ObjectMeta: metav1.ObjectMeta{Name: "pipe", Namespace: "acme", UID: types.UID("uid-pipe")},
		Spec: trainv1alpha1.TrainJobGroupSpec{
			Workspace: "acme",
			Mode:      "Sequential",
			Jobs: []trainv1alpha1.TrainJobGroupMember{
				{Name: "zebra", TrainJob: trainv1alpha1.TrainJobSpec{Workspace: "acme", Framework: trainv1alpha1.FrameworkTorch, Image: "img:1", ResourcePool: "gpu", InstanceType: "1xh800", Workers: 1}},
				{Name: "alpha", TrainJob: trainv1alpha1.TrainJobSpec{Workspace: "acme", Framework: trainv1alpha1.FrameworkTorch, Image: "img:2", ResourcePool: "gpu", InstanceType: "1xh800", Workers: 1}},
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(g).WithStatusSubresource(g, &trainv1alpha1.TrainJob{}).Build()
	r := &TrainJobGroupReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(g)}); err != nil {
		t.Fatalf("Reconcile #1: %v", err)
	}
	var jobs trainv1alpha1.TrainJobList
	if err := c.List(context.Background(), &jobs, client.InNamespace("acme")); err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 1 || jobs.Items[0].Name != memberJobName("pipe-zebra") {
		t.Fatalf("expected only first declared stage zebra, got %v", jobs.Items)
	}

	// Mark first stage Failed and verify second stage ("alpha") is NOT launched.
	jobs.Items[0].Status.Phase = wellknown.PhaseFailed
	if err := c.Status().Update(context.Background(), &jobs.Items[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(g)}); err != nil {
		t.Fatalf("Reconcile #2: %v", err)
	}
	jobs.Items = nil
	if err := c.List(context.Background(), &jobs, client.InNamespace("acme")); err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 1 {
		t.Fatalf("sequential pipeline launched next stage after failure: got %d jobs", len(jobs.Items))
	}
	var gotGroup trainv1alpha1.TrainJobGroup
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(g), &gotGroup); err != nil {
		t.Fatal(err)
	}
	if gotGroup.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("group phase = %q, want Failed", gotGroup.Status.Phase)
	}
}

// TestTrainJobGroupMaxParallelismSlidesTheWindow is the reconciler end of
// trainpack.GroupSchedule: the field has to reach the decision, and the window
// has to advance on a member's own success rather than on a timer.
func TestTrainJobGroupMaxParallelismSlidesTheWindow(t *testing.T) {
	scheme := testScheme(t)
	member := func(name string) trainv1alpha1.TrainJobGroupMember {
		return trainv1alpha1.TrainJobGroupMember{Name: name, TrainJob: trainv1alpha1.TrainJobSpec{
			Workspace: "acme", Framework: trainv1alpha1.FrameworkTorch, Image: "img:1",
			ResourcePool: "gpu", InstanceType: "1xh800", Workers: 1,
		}}
	}
	g := &trainv1alpha1.TrainJobGroup{
		ObjectMeta: metav1.ObjectMeta{Name: "grid", Namespace: "acme", UID: types.UID("uid-grid")},
		Spec: trainv1alpha1.TrainJobGroupSpec{
			Workspace: "acme", Mode: trainv1alpha1.GroupModeParallel, MaxParallelism: 2,
			Jobs: []trainv1alpha1.TrainJobGroupMember{member("m0"), member("m1"), member("m2"), member("m3")},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(g).
		WithStatusSubresource(g, &trainv1alpha1.TrainJob{}).Build()
	r := &TrainJobGroupReconciler{Client: c}
	key := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(g)}
	ctx := context.Background()

	names := func() []string {
		t.Helper()
		var jobs trainv1alpha1.TrainJobList
		if err := c.List(ctx, &jobs, client.InNamespace("acme")); err != nil {
			t.Fatal(err)
		}
		var out []string
		for i := range jobs.Items {
			out = append(out, jobs.Items[i].Name)
		}
		return out
	}
	finish := func(name string) {
		t.Helper()
		var job trainv1alpha1.TrainJob
		if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: name}, &job); err != nil {
			t.Fatal(err)
		}
		job.Status.Phase = wellknown.PhaseSucceeded
		if err := c.Status().Update(ctx, &job); err != nil {
			t.Fatal(err)
		}
	}
	step := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, key); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
	}

	step()
	if got := names(); len(got) != 2 {
		t.Fatalf("window of 2 created %v, want two members", got)
	}
	// One slot frees, one member starts — the window slides, it does not wait
	// for the whole group to finish.
	finish(memberJobName("grid-m0"))
	step()
	if got := names(); len(got) != 3 {
		t.Fatalf("after one success the group holds %v, want three members", got)
	}
	finish(memberJobName("grid-m1"))
	step()
	if got := names(); len(got) != 4 {
		t.Fatalf("after a second success the group holds %v, want all four members", got)
	}

	// With every member succeeded the group is done and stops requeueing.
	finish(memberJobName("grid-m2"))
	finish(memberJobName("grid-m3"))
	res, err := r.Reconcile(ctx, key)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("RequeueAfter = %v for a Succeeded group, want 0", res.RequeueAfter)
	}
	var got trainv1alpha1.TrainJobGroup
	if err := c.Get(ctx, client.ObjectKeyFromObject(g), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseSucceeded {
		t.Fatalf("group phase = %q, want Succeeded", got.Status.Phase)
	}
}

func TestMemberJobNamePrefixesAndBoundsLength(t *testing.T) {
	short := memberJobName("grp-stage1")
	if short != "grp-stage1" {
		t.Fatalf("short name = %q, want grp-stage1", short)
	}
	longGroup := strings.Repeat("g", 40)
	longMember := strings.Repeat("m", 40)
	a := memberJobName(longGroup + "-" + longMember + "-1")
	b := memberJobName(longGroup + "-" + longMember + "-2")
	if len(a) > 63 || len(b) > 63 {
		t.Fatalf("memberJobName exceeded 63 chars: len(a)=%d len(b)=%d", len(a), len(b))
	}
	if a == b {
		t.Fatalf("distinct long member names collided: %q", a)
	}
}

func TestTrainJobPreemptedWorkerDoesNotBlacklistHealthyNode(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	job := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "spot-job",
			Namespace:  "acme",
			UID:        types.UID("uid-spot-job"),
			Finalizers: []string{wellknown.FinalizerTrainJob},
		},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace:    "acme",
			Framework:    trainv1alpha1.FrameworkTorch,
			Image:        "pytorch:latest",
			ResourcePool: "elastic-h800",
			InstanceType: "1xh800",
			Workers:      1,
			MaxRetries:   2,
			Preemptible:  true,
		},
		Status: trainv1alpha1.TrainJobStatus{
			Phase: wellknown.PhaseRunning,
		},
	}
	preemptedPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "spot-job-0",
			Namespace:       "acme",
			Labels:          map[string]string{"kubeport.scclabs.dev/job": "spot-job"},
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(job)},
		},
		Spec: corev1.PodSpec{NodeName: "healthy-gpu-node-1"},
		Status: corev1.PodStatus{
			Phase:  corev1.PodFailed,
			Reason: "Preempting",
		},
	}

	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	pool := &workspacev1alpha1.ResourcePool{ObjectMeta: metav1.ObjectMeta{Name: "elastic-h800"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, ws, pool, job, preemptedPod).WithStatusSubresource(job).Build()
	r := &TrainJobReconciler{Client: c}

	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.RequeueAfter <= 0 {
		t.Fatal("expected retry requeue after preemption")
	}

	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Status.SuspectedBadNodes) != 0 {
		t.Fatalf("preempted pod must not taint SuspectedBadNodes: %v", got.Status.SuspectedBadNodes)
	}
	if got.Annotations[wellknown.AnnotationDiagnosisCode] != wellknown.DiagQuotaPreempted {
		t.Fatalf("diagnosis code = %q, want %q", got.Annotations[wellknown.AnnotationDiagnosisCode], wellknown.DiagQuotaPreempted)
	}
	if got.Status.Attempt != 1 {
		t.Fatalf("Attempt = %d, want 1", got.Status.Attempt)
	}
}

func TestTrainJobTenantIsolationFailedLogRetentionAndRankOrder(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}

	// 1. Cross-namespace spoofing must fail InvalidWorkspace without adding finalizer.
	spoof := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Name: "spoof", Namespace: "acme"},
		Spec:       trainv1alpha1.TrainJobSpec{Workspace: "other", Framework: trainv1alpha1.FrameworkTorch, Image: "pytorch:latest", InstanceType: "1xh800", Workers: 1},
	}
	// 2. Missing ResourcePool must stay Pending (ResourcePoolNotFound).
	missingPool := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Name: "ghost-pool", Namespace: "acme", Finalizers: []string{wellknown.FinalizerTrainJob}},
		Spec:       trainv1alpha1.TrainJobSpec{Workspace: "acme", Framework: trainv1alpha1.FrameworkTorch, Image: "pytorch:latest", ResourcePool: "missing", InstanceType: "1xh800", Workers: 1},
	}
	// 3. Final failure (Attempt == MaxRetries) must keep Failed worker pod for log inspection while deleting Running sibling.
	finalFail := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Name: "fail-keep-logs", Namespace: "acme", UID: types.UID("uid-fail-logs"), Finalizers: []string{wellknown.FinalizerTrainJob}},
		Spec:       trainv1alpha1.TrainJobSpec{Workspace: "acme", Framework: trainv1alpha1.FrameworkTorch, Image: "pytorch:latest", InstanceType: "1xh800", Workers: 2, MaxRetries: 0},
	}
	pFailed := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "fail-keep-logs-0", Namespace: "acme",
			Labels:          map[string]string{"kubeport.scclabs.dev/job": "fail-keep-logs", "kubeport.scclabs.dev/rank": "0"},
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(finalFail)},
		},
		Status: corev1.PodStatus{Phase: corev1.PodFailed},
	}
	pRunning := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "fail-keep-logs-1", Namespace: "acme",
			Labels:          map[string]string{"kubeport.scclabs.dev/job": "fail-keep-logs", "kubeport.scclabs.dev/rank": "10"},
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(finalFail)},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	pRank2 := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "fail-keep-logs-2", Namespace: "acme",
			Labels:          map[string]string{"kubeport.scclabs.dev/job": "fail-keep-logs", "kubeport.scclabs.dev/rank": "2"},
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(finalFail)},
		},
		Status: corev1.PodStatus{Phase: corev1.PodFailed},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(it, ws, spoof, missingPool, finalFail, pFailed, pRunning, pRank2).
		WithStatusSubresource(spoof, missingPool, finalFail).
		Build()
	r := &TrainJobReconciler{Client: c}

	// Verify numeric rank sort order: rank 0, 2, 10 (not lexicographical 0, 10, 2).
	listed, err := r.listWorkers(context.Background(), finalFail, "acme")
	if err != nil || len(listed) != 3 || listed[1].Name != "fail-keep-logs-2" || listed[2].Name != "fail-keep-logs-1" {
		t.Fatalf("listWorkers rank order failed: err=%v listed=%v", err, listed)
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(spoof)}); err != nil {
		t.Fatal(err)
	}
	var gotSpoof trainv1alpha1.TrainJob
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(spoof), &gotSpoof)
	if gotSpoof.Status.Phase != wellknown.PhaseFailed || kubeutil.HasFinalizer(&gotSpoof, wellknown.FinalizerTrainJob) {
		t.Fatalf("spoof job not rejected cleanly: %+v", gotSpoof.Status)
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(missingPool)}); err != nil {
		t.Fatal(err)
	}
	var gotMissing trainv1alpha1.TrainJob
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(missingPool), &gotMissing)
	if gotMissing.Status.Phase != wellknown.PhasePending {
		t.Fatalf("missingPool phase = %q, want Pending", gotMissing.Status.Phase)
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(finalFail)}); err != nil {
		t.Fatal(err)
	}
	// Failed pod must be retained for logs while healthy sibling pod was deleted.
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(pFailed), &corev1.Pod{}); err != nil {
		t.Fatalf("failed pod should be retained for log inspection: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(pRunning), &corev1.Pod{}); err == nil {
		t.Fatal("surviving Running pod should be deleted on job failure")
	}
}
