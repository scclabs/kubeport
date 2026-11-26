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
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/train/pkg/trainpack"
)

// gatedGroupPod is a rank of a queued pod group that Kueue has not admitted.
func gatedGroupPod(job *trainv1alpha1.TrainJob, rank int) *corev1.Pod {
	p := groupPod(job, rank, corev1.PodPending)
	p.Status.Conditions = []corev1.PodCondition{{
		Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
		Reason: corev1.PodReasonSchedulingGated,
	}}
	return p
}

// quotaWorkload is the group's Workload with the QuotaReserved condition Kueue
// writes when the group does not fit.
func quotaWorkload(name, reason, msg string) *unstructured.Unstructured {
	wl := kueueWorkload(name)
	_ = unstructured.SetNestedSlice(wl.Object, []any{map[string]any{
		"type": "QuotaReserved", "status": "False", "reason": reason, "message": msg,
	}}, "status", "conditions")
	return wl
}

func gangCond(t *testing.T, c client.Client, job *trainv1alpha1.TrainJob) *metav1.Condition {
	t.Helper()
	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	for i := range got.Status.Conditions {
		if got.Status.Conditions[i].Type == condGang {
			return &got.Status.Conditions[i]
		}
	}
	return nil
}

// admissionFake is a fake client holding the workspace, instance type and pool
// a job needs to reconcile, plus the given objects.
func admissionFake(t *testing.T, objs ...client.Object) *fake.ClientBuilder {
	t.Helper()
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	base := append([]client.Object{ws, instanceFixture(), poolFixture()}, objs...)
	return fake.NewClientBuilder().WithScheme(testScheme(t)).WithRESTMapper(kueueMapper()).
		WithObjects(base...).WithStatusSubresource(&trainv1alpha1.TrainJob{})
}

// A multi-node queued job whose group Kueue cannot fit is Pending, and its
// GangAdmitted condition quotes Kueue's reason and message. The Workload read is
// the current attempt's: attempt 1 has its own pod group, so the attempt-0 group
// that Kueue may still hold must not decide the message.
func TestTrainJobGangWaitsForAdmissionWithKueueReason(t *testing.T) {
	job := groupJob("wait", 1, 1)
	job.Status.Phase = wellknown.PhaseStarting
	stale := quotaWorkload("wait", "Pending", "stale attempt-0 group")
	b := admissionFake(t, job, gatedGroupPod(job, 0), gatedGroupPod(job, 1), stale,
		quotaWorkload(trainpack.PodGroupName(job, 1), "ExceedsMaxQuota", "needs 24 nvidia.com/gpu, nominal quota is 16"))
	c := b.Build()
	r := &TrainJobReconciler{Client: c}

	reconcileJob(t, r, job)

	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhasePending {
		t.Fatalf("Phase = %q, want %q", got.Status.Phase, wellknown.PhasePending)
	}
	gc := gangCond(t, c, job)
	if gc == nil {
		t.Fatal("GangAdmitted missing on a queued pod group")
	}
	if gc.Status != metav1.ConditionFalse || gc.Reason != "WaitingForAdmission" {
		t.Fatalf("GangAdmitted = %s/%s, want False/WaitingForAdmission", gc.Status, gc.Reason)
	}
	for _, want := range []string{"ExceedsMaxQuota", "needs 24 nvidia.com/gpu, nominal quota is 16"} {
		if !strings.Contains(gc.Message, want) {
			t.Fatalf("GangAdmitted message %q does not contain %q", gc.Message, want)
		}
	}
}

// When Kueue has not written a reason yet, the condition still says what the
// job is waiting for rather than going silent.
func TestTrainJobGangWaitingFallsBackWhenWorkloadUnreadable(t *testing.T) {
	job := groupJob("nowl", 0, 0)
	job.Status.Phase = wellknown.PhaseStarting
	b := admissionFake(t, job, gatedGroupPod(job, 0), gatedGroupPod(job, 1))
	c := b.Build()
	r := &TrainJobReconciler{Client: c}

	reconcileJob(t, r, job)

	gc := gangCond(t, c, job)
	if gc == nil || gc.Reason != "WaitingForAdmission" || gc.Message != gangWaitingFallback {
		t.Fatalf("GangAdmitted = %+v, want WaitingForAdmission with the fallback message", gc)
	}
}

// Once every rank is released, the group is Admitted and the job moves on to
// Starting.
func TestTrainJobGangAdmittedWhenGateReleased(t *testing.T) {
	job := groupJob("adm", 0, 0)
	job.Status.Phase = wellknown.PhasePending
	released0 := groupPod(job, 0, corev1.PodPending)
	released1 := groupPod(job, 1, corev1.PodPending)
	b := admissionFake(t, job, released0, released1)
	c := b.Build()
	r := &TrainJobReconciler{Client: c}

	reconcileJob(t, r, job)

	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseStarting {
		t.Fatalf("Phase = %q, want %q", got.Status.Phase, wellknown.PhaseStarting)
	}
	gc := gangCond(t, c, job)
	if gc == nil || gc.Status != metav1.ConditionTrue || gc.Reason != "Admitted" {
		t.Fatalf("GangAdmitted = %+v, want True/Admitted", gc)
	}
}

// A single worker has no pod group, so no GangAdmitted condition is kept for
// it. Its gated pod still makes the job Pending.
func TestSingleWorkerQueuedJobHasNoGangCondition(t *testing.T) {
	job := groupJob("solo", 0, 0)
	job.Spec.Workers = 1
	job.Status.Phase = wellknown.PhaseStarting
	b := admissionFake(t, job, gatedGroupPod(job, 0))
	c := b.Build()
	r := &TrainJobReconciler{Client: c}

	reconcileJob(t, r, job)

	if gc := gangCond(t, c, job); gc != nil {
		t.Fatalf("single-worker job must not carry GangAdmitted, got %+v", gc)
	}
	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhasePending {
		t.Fatalf("Phase = %q, want %q", got.Status.Phase, wellknown.PhasePending)
	}
}

// A job without a queue has no gate and no GangAdmitted condition; its phase
// follows its pods exactly as before.
func TestUnqueuedGroupHasNoGangCondition(t *testing.T) {
	job := groupJob("noq", 0, 0)
	job.Spec.Queue = ""
	job.Status.Phase = wellknown.PhaseStarting
	b := admissionFake(t, job, groupPod(job, 0, corev1.PodRunning), groupPod(job, 1, corev1.PodRunning))
	c := b.Build()
	r := &TrainJobReconciler{Client: c}

	reconcileJob(t, r, job)

	if gc := gangCond(t, c, job); gc != nil {
		t.Fatalf("unqueued job must not carry GangAdmitted, got %+v", gc)
	}
}

// Suspending a job must say its workers are not running. Before this, a paused
// job still reported WorkersReady=True/Observed.
func TestSuspendMarksWorkersNotReady(t *testing.T) {
	job := groupJob("sus", 0, 0)
	job.Spec.Suspend = true
	job.Status.Phase = wellknown.PhaseRunning
	b := admissionFake(t, job, groupPod(job, 0, corev1.PodRunning), groupPod(job, 1, corev1.PodRunning))
	c := b.Build()
	r := &TrainJobReconciler{Client: c}

	reconcileJob(t, r, job)

	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhasePaused {
		t.Fatalf("Phase = %q, want %q", got.Status.Phase, wellknown.PhasePaused)
	}
	var workers *metav1.Condition
	for i := range got.Status.Conditions {
		if got.Status.Conditions[i].Type == condWorkers {
			workers = &got.Status.Conditions[i]
		}
	}
	if workers == nil || workers.Status != metav1.ConditionFalse || workers.Reason != "Suspended" {
		t.Fatalf("WorkersReady = %+v, want False/Suspended", workers)
	}
	// Workers carry Kueue's finalizer, so the fake client keeps them in the
	// deleting state rather than removing them; a worker that is not marked for
	// deletion would keep its GPUs.
	for rank := range 2 {
		var p corev1.Pod
		if err := c.Get(context.Background(), client.ObjectKey{Namespace: "acme", Name: trainpack.WorkerName(job, int32(rank))}, &p); err != nil {
			t.Fatalf("get worker %d: %v", rank, err)
		}
		if p.DeletionTimestamp.IsZero() {
			t.Fatalf("suspended job's worker %d is not being deleted", rank)
		}
	}
}

// drainEvents returns the reasons of every Event recorded so far.
func drainEvents(rec *record.FakeRecorder) []string {
	var reasons []string
	for {
		select {
		case e := <-rec.Events:
			// Format: "<type> <reason> <message>".
			fields := strings.SplitN(e, " ", 3)
			reasons = append(reasons, fields[1])
		default:
			return reasons
		}
	}
}

// Events fire once per transition: admission waits, admission, and a second
// reconcile with no change emit nothing (A1, A2, A5).
func TestTrainJobAdmissionEventsFireOnTransitionsOnly(t *testing.T) {
	job := groupJob("ev", 0, 0)
	job.Status.Phase = wellknown.PhaseStarting
	rec := record.NewFakeRecorder(32)
	b := admissionFake(t, job, gatedGroupPod(job, 0), gatedGroupPod(job, 1))
	c := b.Build()
	r := &TrainJobReconciler{Client: c, Recorder: rec}

	reconcileJob(t, r, job)
	reconcileJob(t, r, job)
	reconcileJob(t, r, job)
	if got := drainEvents(rec); !slices.Equal(got, []string{EventWaitingForAdmission}) {
		t.Fatalf("while gated: events = %v, want exactly [WaitingForAdmission]", got)
	}

	var pods corev1.PodList
	if err := c.List(context.Background(), &pods, client.InNamespace("acme")); err != nil {
		t.Fatal(err)
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		p.Status.Conditions = nil
		p.Status.Phase = corev1.PodPending
		if err := c.Status().Update(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	reconcileJob(t, r, job)
	reconcileJob(t, r, job)
	if got := drainEvents(rec); !slices.Equal(got, []string{EventAdmitted}) {
		t.Fatalf("after release: events = %v, want exactly [Admitted]", got)
	}
}

// A retry emits one Retrying per attempt, and a quota preemption adds one
// QuotaPreempted; repeated reconciles of the same state add nothing (A5).
func TestTrainJobRetryAndPreemptionEmitOncePerTransition(t *testing.T) {
	job := groupJob("rev", 0, 1)
	rec := record.NewFakeRecorder(32)
	failed := groupPod(job, 0, corev1.PodFailed)
	failed.Status.Reason = "Preempting"
	c := admissionFake(t, job, failed, groupPod(job, 1, corev1.PodRunning)).Build()
	r := &TrainJobReconciler{Client: c, Recorder: rec}

	reconcileJob(t, r, job)
	reconcileJob(t, r, job)
	got := drainEvents(rec)
	if !slices.Contains(got, EventRetrying) {
		t.Fatalf("events = %v, want Retrying on the retry", got)
	}
	n := 0
	for _, reason := range got {
		if reason == EventRetrying {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("Retrying emitted %d times, want 1", n)
	}
	if !slices.Contains(got, EventQuotaPreempted) {
		t.Fatalf("events = %v, want QuotaPreempted for a preempted worker", got)
	}
	if slices.Contains(got, EventBadNodeExcluded) {
		t.Fatalf("events = %v: a preempted worker must not exclude its node", got)
	}
}

// Kueue lifts the gates one pod at a time, so a group can be part-gated for a
// moment. That must not flip GangAdmitted or emit an Event: the condition holds
// until every gate is decided.
func TestTrainJobPartlyReleasedGroupHoldsGangCondition(t *testing.T) {
	job := groupJob("mid", 0, 0)
	job.Status.Phase = wellknown.PhaseStarting
	job.Status.Conditions = []metav1.Condition{{
		Type: condGang, Status: metav1.ConditionFalse, Reason: "WaitingForAdmission",
		Message: "earlier", ObservedGeneration: job.Generation,
	}}
	rec := record.NewFakeRecorder(8)
	released := groupPod(job, 1, corev1.PodPending)
	b := admissionFake(t, job, gatedGroupPod(job, 0), released)
	c := b.Build()
	r := &TrainJobReconciler{Client: c, Recorder: rec}

	reconcileJob(t, r, job)

	gc := gangCond(t, c, job)
	if gc == nil || gc.Reason != "WaitingForAdmission" || gc.Message != "earlier" {
		t.Fatalf("GangAdmitted = %+v, want the earlier WaitingForAdmission kept unchanged", gc)
	}
	if got := drainEvents(rec); len(got) != 0 {
		t.Fatalf("mixed group emitted %v, want no Event", got)
	}
}
