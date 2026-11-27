//go:build integration

package controller_test

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/train/pkg/trainpack"
	"github.com/scclabs/kubeport/pkg/testenv"
)

// setGate writes the pod status a scheduling gate produces. envtest has no
// scheduler or Kueue, so the test plays the gate's part through the status
// subresource: the reconciler reads only these fields.
func setGate(t *testing.T, env *testenv.Env, ctx context.Context, ns, name string, gated bool) {
	t.Helper()
	var pod corev1.Pod
	if err := env.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &pod); err != nil {
		t.Fatalf("get pod %s: %v", name, err)
	}
	pod.Status.Phase = corev1.PodPending
	pod.Status.Conditions = nil
	if gated {
		pod.Status.Conditions = []corev1.PodCondition{{
			Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
			Reason: corev1.PodReasonSchedulingGated,
		}}
	}
	if err := env.Client.Status().Update(ctx, &pod); err != nil {
		t.Fatalf("set gate on pod %s: %v", name, err)
	}
}

// A queued pod group held by its gates is Pending with GangAdmitted=False, and
// the phase and condition move to Starting and True once the gates lift. This
// runs against the shipped CRDs and the real status subresource; the Kueue
// Workload is absent here, so the waiting message is the fallback.
func TestTrainJobQueuedGroupWaitsOnItsGatesThenStarts(t *testing.T) {
	env, ctx, ns := startTrain(t)

	job := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "queued"},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace: trainWorkspace, Framework: "Torchrun", Image: "busybox:1.36",
			ResourcePool: trainPool, InstanceType: trainInstanceType,
			Queue: "team-nlp-high", Workers: 2, Command: []string{"sleep", "3600"},
		},
	}
	if err := env.Client.Create(ctx, job); err != nil {
		t.Fatalf("create trainjob: %v", err)
	}
	key := client.ObjectKeyFromObject(job)
	for rank := int32(0); rank < 2; rank++ {
		waitForPod(t, env, ctx, ns, trainpack.WorkerName(job, rank))
		setGate(t, env, ctx, ns, trainpack.WorkerName(job, rank), true)
	}

	var live trainv1alpha1.TrainJob
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		gc := gangAdmissionCond(live.Status.Conditions)
		return live.Status.Phase == wellknown.PhasePending && gc != nil &&
			gc.Status == metav1.ConditionFalse && gc.Reason == "WaitingForAdmission", nil
	})
	if msg := gangAdmissionCond(live.Status.Conditions).Message; msg == "" {
		t.Fatal("GangAdmitted=False carries no message to tell the user what it waits for")
	}

	for rank := int32(0); rank < 2; rank++ {
		setGate(t, env, ctx, ns, trainpack.WorkerName(job, rank), false)
	}
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		gc := gangAdmissionCond(live.Status.Conditions)
		return live.Status.Phase == wellknown.PhaseStarting && gc != nil &&
			gc.Status == metav1.ConditionTrue && gc.Reason == "Admitted", nil
	})
}

// gangAdmissionCond returns the GangAdmitted condition, or nil if it is absent.
func gangAdmissionCond(conds []metav1.Condition) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == "GangAdmitted" {
			return &conds[i]
		}
	}
	return nil
}
