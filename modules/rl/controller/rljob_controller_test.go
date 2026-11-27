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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	rlv1alpha1 "github.com/scclabs/kubeport/apis/rl/v1alpha1"
	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	apischeme "github.com/scclabs/kubeport/apis/scheme"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/rl/pkg/rlpack"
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

func TestRLServicesMatchPodsAndTrainerIsHeadlessWithGPUTypeAndPullSecrets(t *testing.T) {
	gpu := int32(8)
	it := &workspacev1alpha1.InstanceTypeSpec{CPU: 64, Memory: "512Gi", GPU: &gpu, GPUType: "amd.com/gpu"}
	job := &rlv1alpha1.RLJob{
		ObjectMeta: metav1.ObjectMeta{Name: "grpo", Namespace: "acme"},
		Spec: rlv1alpha1.RLJobSpec{
			Workspace: "acme",
			Framework: rlv1alpha1.FrameworkVerl,
			Algorithm: rlv1alpha1.AlgorithmGRPO,
			Rollout: rlv1alpha1.RLRolloutRoleSpec{
				Image:          "vllm:latest",
				InstanceType:   "mi300",
				ResourcePool:   "amd-pool",
				Replicas:       1,
				GPUsPerReplica: 4,
			},
			Trainer: rlv1alpha1.RLTrainerRoleSpec{
				Image:        "verl:latest",
				InstanceType: "mi300",
				ResourcePool: "amd-pool",
				Nodes:        2,
			},
		},
	}

	rolloutSvc := rlpack.RolloutService(job)
	trainerSvc := rlpack.TrainerService(job)
	rolloutPod, err := rlpack.RolloutPodWithVolumes(job, nil, it, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	trainerPod, err := rlpack.TrainerPodWithVolumes(job, nil, it, 0, nil)
	if err != nil {
		t.Fatal(err)
	}

	if !labels.SelectorFromSet(rolloutSvc.Spec.Selector).Matches(labels.Set(rolloutPod.Labels)) {
		t.Fatalf("RolloutService selector %v does not match rollout pod labels %v", rolloutSvc.Spec.Selector, rolloutPod.Labels)
	}
	if !labels.SelectorFromSet(trainerSvc.Spec.Selector).Matches(labels.Set(trainerPod.Labels)) {
		t.Fatalf("TrainerService selector %v does not match trainer pod labels %v", trainerSvc.Spec.Selector, trainerPod.Labels)
	}
	if trainerSvc.Spec.ClusterIP != corev1.ClusterIPNone || !trainerSvc.Spec.PublishNotReadyAddresses {
		t.Fatalf("TrainerService must be headless with PublishNotReadyAddresses=true: clusterIP=%q publishNotReady=%v",
			trainerSvc.Spec.ClusterIP, trainerSvc.Spec.PublishNotReadyAddresses)
	}
	if len(rolloutPod.Spec.ImagePullSecrets) == 0 || len(trainerPod.Spec.ImagePullSecrets) == 0 {
		t.Fatal("RL pods must attach workspace ImagePullSecrets")
	}
	if q := rolloutPod.Spec.Containers[0].Resources.Requests[corev1.ResourceName("amd.com/gpu")]; q.Value() != 4 {
		t.Fatalf("rollout GPU resource amd.com/gpu = %s, want 4", q.String())
	}
}

func TestRLJobLifecycleCompletionSuspendResumeAndReportErrorRequeue(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "a100"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	job := &rlv1alpha1.RLJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "grpo1",
			Namespace:  "acme",
			UID:        types.UID("uid-grpo1"),
			Finalizers: []string{wellknown.FinalizerRL},
		},
		Spec: rlv1alpha1.RLJobSpec{
			Workspace: "acme",
			Framework: rlv1alpha1.FrameworkVerl,
			Algorithm: rlv1alpha1.AlgorithmGRPO,
			Rollout:   rlv1alpha1.RLRolloutRoleSpec{Image: "vllm:latest", InstanceType: "missing", Replicas: 1},
			Trainer:   rlv1alpha1.RLTrainerRoleSpec{Image: "verl:latest", InstanceType: "a100", Nodes: 1},
			Environment: &rlv1alpha1.RLEnvRoleSpec{
				SandboxPool: "eval",
			},
		},
	}

	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, ws, job).WithStatusSubresource(job).Build()
	r := &RLJobReconciler{Client: c, Now: func() time.Time { return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC) }}

	// 1. Missing InstanceType reports error AND requeues.
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)})
	if err != nil {
		t.Fatalf("Reconcile missing flavor: %v", err)
	}
	if res.RequeueAfter <= 0 {
		t.Fatal("reportError must requeue so missing flavors are picked up later")
	}

	// 2. Fix InstanceType -> pods & SandboxClaim created.
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatal(err)
	}
	job.Spec.Rollout.InstanceType = "a100"
	if err := c.Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile normal: %v", err)
	}
	var claim sandboxv1alpha1.SandboxClaim
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.EnvClaimName(job)}, &claim); err != nil {
		t.Fatalf("expected SandboxClaim to be created: %v", err)
	}

	// 3. Suspend deletes pods AND releases SandboxClaim; resume clears condSuspended.
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatal(err)
	}
	job.Spec.Suspend = true
	if err := c.Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile suspend: %v", err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.EnvClaimName(job)}, &claim); !apierrors.IsNotFound(err) {
		t.Fatalf("SandboxClaim should be deleted on suspend, got err=%v", err)
	}

	// Resume clears condSuspended.
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatal(err)
	}
	job.Spec.Suspend = false
	if err := c.Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile resume: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatal(err)
	}
	for _, cond := range job.Status.Conditions {
		if cond.Type == condSuspended {
			t.Fatalf("condSuspended should be cleared on resume, got %+v", cond)
		}
	}

	// 4. Trainer pod succeeds -> job transitions to PhaseSucceeded, tears down rollout & SandboxClaim,
	//    and subsequent reconcile short-circuits without recreating pods.
	var trainerPod corev1.Pod
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.TrainerPodName(job, 0)}, &trainerPod); err != nil {
		t.Fatal(err)
	}
	trainerPod.Status.Phase = corev1.PodSucceeded
	if err := c.Status().Update(context.Background(), &trainerPod); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile trainer succeeded: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatal(err)
	}
	if job.Status.Phase != wellknown.PhaseSucceeded {
		t.Fatalf("job phase = %q, want Succeeded", job.Status.Phase)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.RolloutPodName(job, 0)}, &corev1.Pod{}); !apierrors.IsNotFound(err) {
		t.Fatalf("rollout pod should be deleted upon job completion, err=%v", err)
	}

	// Re-reconciling a terminal job must NOT recreate rollout pods.
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile terminal: %v", err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.RolloutPodName(job, 0)}, &corev1.Pod{}); !apierrors.IsNotFound(err) {
		t.Fatalf("terminal RLJob recreated rollout pod on subsequent reconcile")
	}

	// 5. Failed RLJob must tear down rollout pods and release SandboxClaim so GPUs do not leak.
	failJob := &rlv1alpha1.RLJob{
		ObjectMeta: metav1.ObjectMeta{Name: "grpo-fail", Namespace: "acme", UID: types.UID("uid-grpo-fail"), Finalizers: []string{wellknown.FinalizerRL}},
		Spec: rlv1alpha1.RLJobSpec{
			Workspace: "acme", Framework: rlv1alpha1.FrameworkVerl, Algorithm: rlv1alpha1.AlgorithmGRPO,
			Rollout:     rlv1alpha1.RLRolloutRoleSpec{Image: "vllm:latest", InstanceType: "a100", Replicas: 1},
			Trainer:     rlv1alpha1.RLTrainerRoleSpec{Image: "verl:latest", InstanceType: "a100", Nodes: 1},
			Environment: &rlv1alpha1.RLEnvRoleSpec{SandboxPool: "eval"},
		},
	}
	if err := c.Create(context.Background(), failJob); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(failJob)}); err != nil {
		t.Fatal(err)
	}
	var failTrainer corev1.Pod
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.TrainerPodName(failJob, 0)}, &failTrainer); err != nil {
		t.Fatal(err)
	}
	failTrainer.Status.Phase = corev1.PodFailed
	if err := c.Status().Update(context.Background(), &failTrainer); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(failJob)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.RolloutPodName(failJob, 0)}, &corev1.Pod{}); !apierrors.IsNotFound(err) {
		t.Fatalf("failed RLJob must tear down rollout pod, got err=%v", err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.EnvClaimName(failJob)}, &sandboxv1alpha1.SandboxClaim{}); !apierrors.IsNotFound(err) {
		t.Fatalf("failed RLJob must release SandboxClaim, got err=%v", err)
	}
}

func TestRLJobTidalDrainClaimReleaseAndPreemptionRestart(t *testing.T) {
	scheme := testScheme(t)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "a100"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-rl"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			Provisioning: wellknown.ProvisioningTidal,
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
				Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
			},
		},
		Status: workspacev1alpha1.ResourcePoolStatus{
			AvailabilityState: workspacev1alpha1.ResourcePoolAvailabilityStateOnline,
		},
	}
	job := &rlv1alpha1.RLJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "grpo-tidal",
			Namespace:  "acme",
			UID:        types.UID("uid-grpo-tidal"),
			Finalizers: []string{wellknown.FinalizerRL},
		},
		Spec: rlv1alpha1.RLJobSpec{
			Workspace: "acme", Framework: rlv1alpha1.FrameworkVerl, Algorithm: rlv1alpha1.AlgorithmGRPO,
			Queue:             "q-rl",
			MaxRuntimeSeconds: 7200,
			Rollout:           rlv1alpha1.RLRolloutRoleSpec{Image: "vllm:latest", InstanceType: "a100", ResourcePool: "tidal-rl", Replicas: 1},
			Trainer:           rlv1alpha1.RLTrainerRoleSpec{Image: "verl:latest", InstanceType: "a100", ResourcePool: "tidal-rl", Nodes: 1},
			Environment:       &rlv1alpha1.RLEnvRoleSpec{SandboxPool: "eval"},
		},
	}

	now := time.Date(2026, 11, 26, 21, 0, 0, 0, time.UTC)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, it, pool, job).
		WithStatusSubresource(pool, job, &sandboxv1alpha1.SandboxClaim{}, &corev1.Pod{}).Build()
	r := &RLJobReconciler{Client: c, Now: func() time.Time { return now }}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}

	// 1. Online window creates rollout pod, trainer pod (with 900s grace & queue labels), and SandboxClaim.
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	var claim sandboxv1alpha1.SandboxClaim
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.EnvClaimName(job)}, &claim); err != nil {
		t.Fatalf("expected SandboxClaim created: %v", err)
	}
	claim.Status.Phase = "Bound"
	if err := c.Status().Update(context.Background(), &claim); err != nil {
		t.Fatalf("update claim status: %v", err)
	}

	var rolloutPod, trainerPod corev1.Pod
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.RolloutPodName(job, 0)}, &rolloutPod); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.TrainerPodName(job, 0)}, &trainerPod); err != nil {
		t.Fatal(err)
	}
	if trainerPod.Spec.TerminationGracePeriodSeconds == nil || *trainerPod.Spec.TerminationGracePeriodSeconds != 900 {
		t.Fatalf("tidal trainer grace = %v, want 900", trainerPod.Spec.TerminationGracePeriodSeconds)
	}
	for _, p := range []*corev1.Pod{&rolloutPod, &trainerPod} {
		p.Status.Phase = corev1.PodRunning
		p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		if err := c.Status().Update(context.Background(), p); err != nil {
			t.Fatalf("update pod %s status: %v", p.Name, err)
		}
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}

	// 2. Pool enters Draining 1h later -> tears down pods + releases SandboxClaim, pauses cleanly.
	now = now.Add(time.Hour)
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(pool), pool); err != nil {
		t.Fatal(err)
	}
	pool.Status.AvailabilityState = workspacev1alpha1.ResourcePoolAvailabilityStateDraining
	if err := c.Status().Update(context.Background(), pool); err != nil {
		t.Fatalf("update pool Draining: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	var got rlv1alpha1.RLJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhasePaused ||
		got.Status.TidalPauseCount != 1 ||
		got.Status.ActiveRunningSeconds != 3600 ||
		got.Annotations[wellknown.AnnotationDiagnosisCode] != wellknown.DiagTidalReclaimed {
		t.Fatalf("after tidal drain got status=%+v annotations=%+v", got.Status, got.Annotations)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.EnvClaimName(job)}, &claim); !apierrors.IsNotFound(err) {
		t.Fatalf("tidal drain must release SandboxClaim, err=%v", err)
	}

	// 3. Re-reconcile during Offline must not double-count pause, then Online 13h later auto-resumes.
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(pool), pool); err != nil {
		t.Fatal(err)
	}
	pool.Status.AvailabilityState = workspacev1alpha1.ResourcePoolAvailabilityStateOffline
	if err := c.Status().Update(context.Background(), pool); err != nil {
		t.Fatalf("update pool Offline: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.TidalPauseCount != 1 {
		t.Fatalf("offline double-counted TidalPauseCount=%d", got.Status.TidalPauseCount)
	}

	now = now.Add(13 * time.Hour)
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(pool), pool); err != nil {
		t.Fatal(err)
	}
	pool.Status.AvailabilityState = workspacev1alpha1.ResourcePoolAvailabilityStateOnline
	if err := c.Status().Update(context.Background(), pool); err != nil {
		t.Fatalf("update pool Online: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagTidalReclaimed {
		t.Fatal("DiagTidalReclaimed must clear when tidal window returns Online")
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: rlpack.TrainerPodName(job, 0)}, &trainerPod); err != nil {
		t.Fatalf("trainer pod not recreated on tidal resume: %v", err)
	}

	// 4. Quota preemption of trainer pod with MaxRetries=0 restarts cleanly via PreemptionCount.
	trainerPod.Status.Phase = corev1.PodFailed
	trainerPod.Status.Reason = "Preempting"
	if err := c.Status().Update(context.Background(), &trainerPod); err != nil {
		t.Fatalf("update trainerPod Preempting: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(job), &got)
	if got.Status.Phase != wellknown.PhasePending ||
		got.Status.PreemptionCount != 1 ||
		got.Annotations[wellknown.AnnotationDiagnosisCode] != wellknown.DiagQuotaPreempted {
		t.Fatalf("preemption restart failed: status=%+v annotations=%+v", got.Status, got.Annotations)
	}
}
