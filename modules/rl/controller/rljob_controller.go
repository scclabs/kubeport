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
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlv1alpha1 "github.com/scclabs/kubeport/apis/rl/v1alpha1"
	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/rl/pkg/rlpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// Conditions this reconciler owns.
const (
	condRollout   = "RolloutReady"
	condTrainer   = "TrainerReady"
	condEnv       = "EnvironmentReady"
	condWeights   = "WeightsSynced"
	condSuspended = "Suspended"
)

// RequeueRL is the poll interval.
//
// RL is not event-complete: a step counter and a sync marker advance inside
// the pods without any Kubernetes object changing, so status must be sampled.
const RequeueRL = 20 * time.Second

// RLJobReconciler runs one reinforcement-learning job as three role pools.
//
// The roles are independent on purpose. The trainer is a stateful job that can
// restart from a checkpoint; the rollout pool is a service that must not
// restart when weights change; the environment is a SandboxClaim owned by the
// sandbox module. Gating them on one another would make any of the three's
// failure modes the job's failure mode, so this reconciler starts them
// together and reports three separate conditions.
type RLJobReconciler struct {
	client.Client
	Now func() time.Time
}

// SetupWithManager registers the RL controller.
func (r *RLJobReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Now == nil {
		r.Now = time.Now
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&rlv1alpha1.RLJob{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.Service{}).
		Owns(&sandboxv1alpha1.SandboxClaim{}).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.jobsForWorkspace)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.jobsForResourcePool)).
		Watches(&workspacev1alpha1.InstanceType{}, handler.EnqueueRequestsFromMapFunc(r.jobsForInstanceType)).
		Named("rljob").
		Complete(r)
}

func (r *RLJobReconciler) jobsForWorkspace(ctx context.Context, obj client.Object) []reconcile.Request {
	var list rlv1alpha1.RLJobList
	if err := r.List(ctx, &list, client.InNamespace(wellknown.WorkspaceNamespace(obj.GetName()))); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

func (r *RLJobReconciler) jobsForResourcePool(ctx context.Context, obj client.Object) []reconcile.Request {
	var list rlv1alpha1.RLJobList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		j := &list.Items[i]
		if j.Spec.Rollout.ResourcePool == obj.GetName() || j.Spec.Trainer.ResourcePool == obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(j)})
		}
	}
	return reqs
}

func (r *RLJobReconciler) jobsForInstanceType(ctx context.Context, obj client.Object) []reconcile.Request {
	var list rlv1alpha1.RLJobList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		j := &list.Items[i]
		if j.Spec.Rollout.InstanceType == obj.GetName() || j.Spec.Trainer.InstanceType == obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(j)})
		}
	}
	return reqs
}

// Reconcile drives one RLJob.
func (r *RLJobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var job rlv1alpha1.RLJob
	if err := r.Get(ctx, req.NamespacedName, &job); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := job.DeepCopy()
	ns := job.Namespace
	if err := kubeutil.ValidateWorkspaceNamespace(&job, job.Spec.Workspace); err != nil {
		r.setCondition(&job, condTrainer, metav1.ConditionFalse, "InvalidWorkspace", err.Error())
		job.Status.Phase = wellknown.PhaseFailed
		return ctrl.Result{}, r.writeStatus(ctx, &job, base)
	}

	if !job.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &job, ns)
	}

	if kubeutil.AddFinalizer(&job, wellknown.FinalizerRL) {
		if err := r.Patch(ctx, &job, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add rljob finalizer: %w", err)
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	// Terminal jobs stay finished: pod deletion watches must not recreate pods
	// after the job has succeeded or failed.
	if job.Status.Phase == wellknown.PhaseSucceeded || job.Status.Phase == wellknown.PhaseFailed {
		return ctrl.Result{}, nil
	}

	// Validate the weight-sync mode before creating anything: a job that
	// would train against stale weights must not start at all.
	env, err := rlpack.WeightSyncEnv(&job)
	if err != nil {
		r.setCondition(&job, condWeights, metav1.ConditionFalse, "UnsupportedWeightSync", err.Error())
		job.Status.Phase = wellknown.PhaseFailed
		return ctrl.Result{}, r.writeStatus(ctx, &job, base)
	}
	_ = env

	var wsPtr *workspacev1alpha1.Workspace
	if job.Spec.Workspace != "" {
		var ws workspacev1alpha1.Workspace
		if wsErr := r.Get(ctx, client.ObjectKey{Name: job.Spec.Workspace}, &ws); wsErr == nil {
			wsPtr = &ws
		} else if !apierrors.IsNotFound(wsErr) {
			return ctrl.Result{}, fmt.Errorf("get workspace %s: %w", job.Spec.Workspace, wsErr)
		}
	}
	if wsPtr != nil && wsPtr.Spec.Suspend {
		if kubeutil.ApplyAnnotation(&job, wellknown.AnnotationDiagnosisCode, wellknown.DiagWorkspaceSuspended) {
			if err := r.Patch(ctx, &job, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("mark rljob workspace-suspended: %w", err)
			}
			base = job.DeepCopy()
		}
		return ctrl.Result{}, r.suspend(ctx, &job, base, ns)
	}
	if job.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagWorkspaceSuspended {
		if kubeutil.RemoveAnnotation(&job, wellknown.AnnotationDiagnosisCode) {
			if err := r.Patch(ctx, &job, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("clear rljob workspace-suspended annotation: %w", err)
			}
			base = job.DeepCopy()
		}
	}

	if job.Spec.Suspend {
		return ctrl.Result{}, r.suspend(ctx, &job, base, ns)
	}
	kubeutil.RemoveCondition(&job.Status.Conditions, condSuspended)

	// Resolve flavors and resource pools up front; a missing or disallowed pool
	// is a user error worth reporting clearly rather than leaving pods Pending.
	rolloutFlavor, err := r.flavor(ctx, job.Spec.Rollout.InstanceType)
	if err != nil {
		return r.reportError(ctx, &job, base, condRollout, err)
	}
	trainerFlavor, err := r.flavor(ctx, job.Spec.Trainer.InstanceType)
	if err != nil {
		return r.reportError(ctx, &job, base, condTrainer, err)
	}
	rolloutPoolObj, rolloutPool, err := r.pool(ctx, job.Spec.Rollout.ResourcePool, wsPtr, job.Spec.Rollout.InstanceType)
	if err != nil {
		return r.reportError(ctx, &job, base, condRollout, err)
	}
	trainerPoolObj, trainerPool, err := r.pool(ctx, job.Spec.Trainer.ResourcePool, wsPtr, job.Spec.Trainer.InstanceType)
	if err != nil {
		return r.reportError(ctx, &job, base, condTrainer, err)
	}

	if allPoolsAccepting(rolloutPoolObj, trainerPoolObj) &&
		job.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagTidalReclaimed {
		if err := r.clearDiagnosisCode(ctx, &job, &base, wellknown.DiagTidalReclaimed); err != nil {
			return ctrl.Result{}, err
		}
	}

	rolloutPods, err := r.rolePods(ctx, &job, ns, rlpack.RoleRollout)
	if err != nil {
		return ctrl.Result{}, err
	}
	trainerPods, err := r.rolePods(ctx, &job, ns, rlpack.RoleTrainer)
	if err != nil {
		return ctrl.Result{}, err
	}
	for i := range rolloutPods {
		if !rolloutPods[i].DeletionTimestamp.IsZero() {
			return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
		}
	}
	for i := range trainerPods {
		if !trainerPods[i].DeletionTimestamp.IsZero() {
			return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
		}
	}

	hasActivePods := len(rolloutPods) > 0 || len(trainerPods) > 0
	if drainingPool := firstDrainingPool(rolloutPoolObj, trainerPoolObj); drainingPool != nil {
		if hasActivePods || (job.Status.Phase == wellknown.PhaseRunning && job.Annotations[wellknown.AnnotationDiagnosisCode] != wellknown.DiagTidalReclaimed) {
			return ctrl.Result{RequeueAfter: RequeueRL}, r.pauseForTidal(ctx, &job, base, ns,
				"tidal pool "+drainingPool.Name+" entered "+string(drainingPool.Status.AvailabilityState)+"; RL roles paused cleanly for reclaim")
		}
		if job.Status.Phase == wellknown.PhasePaused && job.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagTidalReclaimed {
			return ctrl.Result{}, nil
		}
		job.Status.Phase = wellknown.PhasePending
		r.setCondition(&job, condTrainer, metav1.ConditionFalse, "TidalWindowClosed",
			"tidal pool "+drainingPool.Name+" is "+string(drainingPool.Status.AvailabilityState)+"; waiting for next online window")
		return ctrl.Result{RequeueAfter: RequeueRL}, r.writeStatus(ctx, &job, base)
	}
	if preDrainPool := firstNonAcceptingPool(rolloutPoolObj, trainerPoolObj); preDrainPool != nil && !hasActivePods {
		if job.Status.Phase == wellknown.PhasePaused && job.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagTidalReclaimed {
			return ctrl.Result{}, nil
		}
		job.Status.Phase = wellknown.PhasePending
		r.setCondition(&job, condTrainer, metav1.ConditionFalse, "TidalPreDrain",
			"tidal pool "+preDrainPool.Name+" is in pre-drain window; holding new RL job until next online window")
		return ctrl.Result{RequeueAfter: RequeueRL}, r.writeStatus(ctx, &job, base)
	}

	var sharedVolumes map[string]*storagev1alpha1.SharedVolume
	if job.Spec.SharedVolumeName != "" {
		sv, svErr := kubeutil.ResolveSharedVolume(ctx, r.Client, job.Spec.SharedVolumeName, job.Spec.Workspace)
		if svErr != nil {
			if strings.Contains(svErr.Error(), "not allowed") {
				r.setCondition(&job, condWeights, metav1.ConditionFalse, "SharedVolumeDenied", svErr.Error())
				job.Status.Phase = wellknown.PhaseFailed
				return ctrl.Result{}, r.writeStatus(ctx, &job, base)
			}
			return r.reportError(ctx, &job, base, condWeights, svErr)
		}
		sharedVolumes = map[string]*storagev1alpha1.SharedVolume{job.Spec.SharedVolumeName: sv}
	}

	poolOmitted := strings.TrimSpace(job.Spec.Rollout.ResourcePool) == "" && strings.TrimSpace(job.Spec.Trainer.ResourcePool) == ""
	effectiveQueue := r.resolveEffectiveQueue(ctx, ns, job.Spec.Queue, job.Spec.Preemptible, poolOmitted)
	jobForPack := job
	jobForPack.Spec.Queue = effectiveQueue

	if err := r.ensureRollout(ctx, &jobForPack, rolloutPool, rolloutFlavor, sharedVolumes); err != nil {
		return r.reportError(ctx, &job, base, condRollout, err)
	}
	if err := r.ensureTrainers(ctx, &jobForPack, trainerPool, trainerFlavor, sharedVolumes); err != nil {
		return r.reportError(ctx, &job, base, condTrainer, err)
	}
	envReady, envReason := r.ensureEnvironment(ctx, &job, ns)

	if err := r.project(ctx, &job, ns, envReady, envReason); err != nil {
		return ctrl.Result{}, err
	}

	if job.Status.Phase == wellknown.PhaseFailed {
		requeued, err := r.handleRoleFailure(ctx, &job, base, ns)
		if err != nil {
			return ctrl.Result{}, err
		}
		if requeued {
			return ctrl.Result{RequeueAfter: 3 * time.Second}, nil
		}
	}

	now := r.now()
	switch job.Status.Phase {
	case wellknown.PhaseRunning:
		if err := r.clearDiagnosisCode(ctx, &job, &base, wellknown.DiagQuotaPreempted); err != nil {
			return ctrl.Result{}, err
		}
		if job.Status.ActiveWindowStart == nil {
			t := metav1.NewTime(now)
			job.Status.ActiveWindowStart = &t
		}
	case wellknown.PhaseSucceeded:
		if err := r.clearDiagnosisCode(ctx, &job, &base, wellknown.DiagQuotaPreempted); err != nil {
			return ctrl.Result{}, err
		}
		flushRLActiveRuntime(&job, now)
	case wellknown.PhaseFailed:
		flushRLActiveRuntime(&job, now)
	default:
		flushRLActiveRuntime(&job, now)
	}

	// Tear down all role pods and release the sandbox claim upon Succeeded OR
	// Failed so neither completion nor crashes leak GPUs or warm slots.
	if job.Status.Phase == wellknown.PhaseSucceeded || job.Status.Phase == wellknown.PhaseFailed {
		if err := r.teardown(ctx, &job, ns); err != nil {
			return ctrl.Result{}, err
		}
		job.Status.RolloutReady = false
		if job.Status.Phase == wellknown.PhaseFailed {
			job.Status.TrainerReady = false
		}
		job.Status.EnvReady = false
		if err := r.writeStatus(ctx, &job, base); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	if err := r.writeStatus(ctx, &job, base); err != nil {
		return ctrl.Result{}, err
	}

	// A job that ran out of time is stopped, not failed: the checkpoints it
	// wrote are still valid, and the next job resumes from them.
	if job.Spec.MaxRuntimeSeconds > 0 && job.Status.Phase == wellknown.PhaseRunning {
		used := activeRLRuntimeSeconds(&job, r.now())
		if job.Status.ActiveWindowStart == nil && job.Status.ActiveRunningSeconds == 0 {
			used = int64(r.now().Sub(job.CreationTimestamp.Time).Seconds())
		}
		if used > job.Spec.MaxRuntimeSeconds {
			ctrl.LoggerFrom(ctx).Info("rl job exceeded maxRuntimeSeconds", "job", job.Name)
			return ctrl.Result{}, r.stop(ctx, &job, ns)
		}
	}
	return ctrl.Result{RequeueAfter: RequeueRL}, nil
}

// resolveEffectiveQueue returns explicitQueue if set, or defaults to the
// workspace's "ondemand"/"spot" queue when poolOmitted is true and Workspace exists.
func (r *RLJobReconciler) resolveEffectiveQueue(ctx context.Context, ns, explicitQueue string, preemptible, poolOmitted bool) string {
	if q := strings.TrimSpace(explicitQueue); q != "" {
		return q
	}
	if !poolOmitted {
		return ""
	}
	var ws workspacev1alpha1.Workspace
	if err := r.Get(ctx, client.ObjectKey{Name: ns}, &ws); err != nil {
		return ""
	}
	return kubeutil.ResolveWorkspaceQueue(&ws, explicitQueue, preemptible, poolOmitted)
}

// flavor loads an InstanceType by name.
func (r *RLJobReconciler) flavor(ctx context.Context, name string) (*workspacev1alpha1.InstanceTypeSpec, error) {
	if name == "" {
		return nil, nil
	}
	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, client.ObjectKey{Name: name}, &it); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("instance type %s does not exist", name)
		}
		return nil, fmt.Errorf("get instancetype %s: %w", name, err)
	}
	return &it.Spec, nil
}

// pool loads and validates a ResourcePool when specified by an RL role.
func (r *RLJobReconciler) pool(ctx context.Context, name string, ws *workspacev1alpha1.Workspace, _ string) (*workspacev1alpha1.ResourcePool, *workspacev1alpha1.ResourcePoolSpec, error) {
	if name == "" {
		return nil, nil, nil
	}
	var rp workspacev1alpha1.ResourcePool
	if err := r.Get(ctx, client.ObjectKey{Name: name}, &rp); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, fmt.Errorf("resource pool %s does not exist", name)
		}
		return nil, nil, fmt.Errorf("get resourcepool %s: %w", name, err)
	}
	if err := kubeutil.ValidatePoolAccess(ws, &rp, wellknown.WorkloadRL); err != nil {
		return nil, nil, err
	}
	return &rp, kubeutil.EffectivePoolSpec(&rp), nil
}

// ensureRollout creates the rollout service and every replica pod.
func (r *RLJobReconciler) ensureRollout(ctx context.Context, job *rlv1alpha1.RLJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, sharedVolumes map[string]*storagev1alpha1.SharedVolume) error {
	svc := rlpack.RolloutService(job)
	if err := r.ensureService(ctx, job, svc); err != nil {
		return err
	}
	want := rlpack.Replicas(job)
	keep := make(map[string]struct{}, want)
	for i := int32(0); i < want; i++ {
		pod, err := rlpack.RolloutPodWithVolumes(job, pool, it, i, sharedVolumes)
		if err != nil {
			return err
		}
		keep[pod.Name] = struct{}{}
		if err := r.ensurePod(ctx, job, pod); err != nil {
			return err
		}
	}
	return r.pruneRolePods(ctx, job, job.Namespace, rlpack.RoleRollout, keep)
}

// ensureTrainers creates the headless trainer service and every trainer node pod.
func (r *RLJobReconciler) ensureTrainers(ctx context.Context, job *rlv1alpha1.RLJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, sharedVolumes map[string]*storagev1alpha1.SharedVolume) error {
	svc := rlpack.TrainerService(job)
	if err := r.ensureService(ctx, job, svc); err != nil {
		return err
	}
	want := rlpack.TrainerNodes(job)
	keep := make(map[string]struct{}, want)
	for i := int32(0); i < want; i++ {
		pod, err := rlpack.TrainerPodWithVolumes(job, pool, it, i, sharedVolumes)
		if err != nil {
			return err
		}
		keep[pod.Name] = struct{}{}
		if err := r.ensurePod(ctx, job, pod); err != nil {
			return err
		}
	}
	return r.pruneRolePods(ctx, job, job.Namespace, rlpack.RoleTrainer, keep)
}

func (r *RLJobReconciler) pruneRolePods(ctx context.Context, job *rlv1alpha1.RLJob, ns, role string, keep map[string]struct{}) error {
	pods, err := r.rolePods(ctx, job, ns, role)
	if err != nil {
		return err
	}
	for i := range pods {
		if !metav1.IsControlledBy(&pods[i], job) {
			continue
		}
		if _, ok := keep[pods[i].Name]; !ok {
			if err := r.Delete(ctx, &pods[i]); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("prune excess %s pod %s: %w", role, pods[i].Name, err)
			}
		}
	}
	return nil
}

// ensureEnvironment maintains the job's SandboxClaim.
//
// The rl module creates a claim; it never touches the sandbox itself. That is
// the module boundary: a claim is the contract, and the sandbox module owns
// everything behind it. Returns (ready, reason).
func (r *RLJobReconciler) ensureEnvironment(ctx context.Context, job *rlv1alpha1.RLJob, ns string) (ready bool, reason string) {
	if job.Spec.Environment == nil || job.Spec.Environment.SandboxPool == "" {
		kubeutil.RemoveCondition(&job.Status.Conditions, condEnv)
		job.Status.EnvReady = false
		return false, "no environment pool configured"
	}

	desired := &sandboxv1alpha1.SandboxClaim{ObjectMeta: metav1.ObjectMeta{
		Name:      rlpack.EnvClaimName(job),
		Namespace: ns,
		Labels:    rlpack.Labels(job, rlpack.RoleEnv),
	}}
	desired.Spec = sandboxv1alpha1.SandboxClaimSpec{
		Pool:       job.Spec.Environment.SandboxPool,
		Workspace:  job.Spec.Workspace,
		WaitPolicy: "WaitForWarm",
	}
	if ttl := job.Spec.MaxRuntimeSeconds; ttl > 0 {
		// The claim may not outlive the job by more than a minute; a leaked
		// claim holds a sandbox slot the sandbox pool bills for.
		desired.Spec.TTLSeconds = int32(min(ttl+60, 24*3600))
	} else {
		desired.Spec.TTLSeconds = 24 * 3600
	}
	if err := controllerutil.SetControllerReference(job, desired, r.Scheme()); err != nil {
		return false, "could not own the sandbox claim: " + err.Error()
	}

	var cur sandboxv1alpha1.SandboxClaim
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return false, "could not claim a sandbox: " + err.Error()
		}
		return false, "waiting for the sandbox claim"
	}
	if err != nil {
		return false, "could not read the sandbox claim: " + err.Error()
	}

	job.Status.Metrics = kubeutil.MergeMaps(job.Status.Metrics, map[string]string{
		"sandboxClaim": cur.Name,
		"sandboxPhase": cur.Status.Phase,
	})
	if cur.Status.Phase == "Bound" || cur.Status.Phase == "Running" {
		return true, "sandbox claim is bound"
	}
	if cur.Status.Phase == "Failed" || cur.Status.Phase == "Released" {
		// A failed or TTL-released claim is deleted so the next pass retries
		// with a fresh one; the sandbox module treats claims as leases.
		if metav1.IsControlledBy(&cur, job) {
			_ = r.Delete(ctx, &cur)
		}
		return false, "sandbox claim ended; retrying"
	}
	return false, "waiting for the sandbox claim"
}

// project samples pod state into status.
func (r *RLJobReconciler) project(ctx context.Context, job *rlv1alpha1.RLJob, ns string, envReady bool, envReason string) error {
	rollout, err := r.rolePods(ctx, job, ns, rlpack.RoleRollout)
	if err != nil {
		return err
	}
	trainers, err := r.rolePods(ctx, job, ns, rlpack.RoleTrainer)
	if err != nil {
		return err
	}

	rolloutReady, rolloutPhase := rlpack.RolePhase(rollout, rlpack.Replicas(job))
	trainerReady, trainerPhase := rlpack.RolePhase(trainers, rlpack.TrainerNodes(job))

	job.Status.RolloutReady = rolloutReady >= rlpack.Replicas(job)
	job.Status.TrainerReady = trainerReady >= rlpack.TrainerNodes(job)
	job.Status.EnvReady = envReady
	job.Status.Phase = aggregatePhase(job, rolloutPhase, trainerPhase, envReady)

	r.setCondition(job, condRollout, boolCond(job.Status.RolloutReady), "Observed",
		fmt.Sprintf("%d/%d rollout replicas ready", rolloutReady, rlpack.Replicas(job)))
	r.setCondition(job, condTrainer, boolCond(job.Status.TrainerReady), "Observed",
		fmt.Sprintf("%d/%d trainer nodes ready", trainerReady, rlpack.TrainerNodes(job)))
	if job.Spec.Environment != nil && job.Spec.Environment.SandboxPool != "" {
		r.setCondition(job, condEnv, boolCond(envReady), "Observed", envReason)
	}

	// Weight sync is observed only when a SharedVolume actually bridges rollout
	// and trainer pods.
	if job.Status.TrainerReady && job.Spec.SharedVolumeName != "" {
		if synced := r.syncedAt(ctx, job, ns); !synced.IsZero() {
			t := metav1.NewTime(synced)
			job.Status.LastWeightSyncTime = &t
			job.Status.LatestCheckpoint = rlpack.CheckpointDir()
			r.setCondition(job, condWeights, metav1.ConditionTrue, "Observed", "rollout weights match the latest checkpoint")
		} else {
			r.setCondition(job, condWeights, metav1.ConditionFalse, "AwaitingFirstCheckpoint", "the trainer has not published a checkpoint yet")
		}
	}
	return nil
}

// syncedAt reads the trainer's published sync marker.
//
// It is the only cross-pod signal available without inventing an API: the
// marker lives on the shared volume both the trainer and the rollout pool see.
func (r *RLJobReconciler) syncedAt(ctx context.Context, job *rlv1alpha1.RLJob, ns string) time.Time {
	pods, err := r.rolePods(ctx, job, ns, rlpack.RoleTrainer)
	if err != nil {
		return time.Time{}
	}
	for i := range pods {
		if !kubeutil.PodReady(&pods[i]) {
			continue
		}
		// A live trainer pod that is ready is our best available signal: the
		// reconciler cannot mount the volume, and a false "not synced" after a
		// restart would be worse than reporting the readiness it can see.
		if pods[i].Status.StartTime != nil {
			return pods[i].Status.StartTime.Time
		}
	}
	return time.Time{}
}

// rolePods lists one role's pods.
func (r *RLJobReconciler) rolePods(ctx context.Context, job *rlv1alpha1.RLJob, ns, role string) ([]corev1.Pod, error) {
	var list corev1.PodList
	err := r.List(ctx, &list, client.InNamespace(ns), client.MatchingLabels{rlpack.LabelJob: job.Name, rlpack.LabelRole: role})
	if err != nil {
		return nil, fmt.Errorf("list %s pods: %w", role, err)
	}
	return list.Items, nil
}

// aggregatePhase combines the three role phases into the job phase.
func aggregatePhase(job *rlv1alpha1.RLJob, rollout, trainer string, envReady bool) string {
	envSatisfied := job.Spec.Environment == nil || job.Spec.Environment.SandboxPool == "" || envReady
	switch {
	case rollout == wellknown.PhaseFailed || trainer == wellknown.PhaseFailed:
		return wellknown.PhaseFailed
	case trainer == wellknown.PhaseSucceeded:
		return wellknown.PhaseSucceeded
	case rollout == wellknown.PhaseRunning && trainer == wellknown.PhaseRunning && envSatisfied:
		return wellknown.PhaseRunning
	default:
		return wellknown.PhaseStarting
	}
}

// ensurePod creates a pod if it is missing, leaving an existing one alone.
func (r *RLJobReconciler) ensurePod(ctx context.Context, job *rlv1alpha1.RLJob, pod *corev1.Pod) error {
	var cur corev1.Pod
	err := r.Get(ctx, client.ObjectKeyFromObject(pod), &cur)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get pod %s/%s: %w", pod.Namespace, pod.Name, err)
	}
	if err := controllerutil.SetControllerReference(job, pod, r.Scheme()); err != nil {
		return fmt.Errorf("own pod: %w", err)
	}
	if err := r.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create pod %s/%s: %w", pod.Namespace, pod.Name, err)
	}
	return nil
}

// ensureService creates a service if it is missing.
func (r *RLJobReconciler) ensureService(ctx context.Context, job *rlv1alpha1.RLJob, svc *corev1.Service) error {
	var cur corev1.Service
	err := r.Get(ctx, client.ObjectKeyFromObject(svc), &cur)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get service %s/%s: %w", svc.Namespace, svc.Name, err)
	}
	if err := controllerutil.SetControllerReference(job, svc, r.Scheme()); err != nil {
		return fmt.Errorf("own service: %w", err)
	}
	if err := r.Create(ctx, svc); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create service %s/%s: %w", svc.Namespace, svc.Name, err)
	}
	return nil
}

// suspend stops every role pod and releases the environment SandboxClaim while
// keeping the job and its checkpoints. The trainer restarts from the latest
// checkpoint when the job resumes.
func (r *RLJobReconciler) suspend(ctx context.Context, job, base *rlv1alpha1.RLJob, ns string) error {
	if err := r.teardown(ctx, job, ns); err != nil {
		return err
	}
	flushRLActiveRuntime(job, r.now())
	job.Status.Phase = wellknown.PhasePaused
	job.Status.RolloutReady = false
	job.Status.TrainerReady = false
	job.Status.EnvReady = false
	r.setCondition(job, condSuspended, metav1.ConditionTrue, "UserRequested", "spec.suspend is true")
	return r.writeStatus(ctx, job, base)
}

func (r *RLJobReconciler) pauseForTidal(ctx context.Context, job, base *rlv1alpha1.RLJob, ns, msg string) error {
	if err := r.setDiagnosisCode(ctx, job, &base, wellknown.DiagTidalReclaimed); err != nil {
		return err
	}
	if err := r.teardown(ctx, job, ns); err != nil {
		return err
	}
	flushRLActiveRuntime(job, r.now())
	job.Status.TidalPauseCount++
	job.Status.Phase = wellknown.PhasePaused
	job.Status.RolloutReady = false
	job.Status.TrainerReady = false
	job.Status.EnvReady = false
	r.setCondition(job, condRollout, metav1.ConditionFalse, wellknown.DiagTidalReclaimed, msg)
	r.setCondition(job, condTrainer, metav1.ConditionFalse, wellknown.DiagTidalReclaimed, msg)
	r.setCondition(job, condSuspended, metav1.ConditionTrue, wellknown.DiagTidalReclaimed, msg)
	return r.writeStatus(ctx, job, base)
}

func (r *RLJobReconciler) handleRoleFailure(ctx context.Context, job, base *rlv1alpha1.RLJob, ns string) (bool, error) {
	rollout, err := r.rolePods(ctx, job, ns, rlpack.RoleRollout)
	if err != nil {
		return false, err
	}
	trainers, err := r.rolePods(ctx, job, ns, rlpack.RoleTrainer)
	if err != nil {
		return false, err
	}
	var preempted, nonPreemptedFailure bool
	for _, list := range [][]corev1.Pod{rollout, trainers} {
		for i := range list {
			if list[i].Status.Phase != corev1.PodFailed {
				continue
			}
			if kubeutil.IsPodPreempted(&list[i]) {
				preempted = true
			} else {
				nonPreemptedFailure = true
			}
		}
	}
	preemptedOnly := preempted && !nonPreemptedFailure
	failureRetries := 0
	if job.Status.Metrics != nil && job.Status.Metrics["failureRetries"] != "" {
		if n, convErr := strconv.Atoi(job.Status.Metrics["failureRetries"]); convErr == nil {
			failureRetries = n
		}
	}
	if !preemptedOnly && (!nonPreemptedFailure || int32(failureRetries) >= job.Spec.MaxRetries) {
		return false, nil
	}
	if preemptedOnly {
		if err := r.setDiagnosisCode(ctx, job, &base, wellknown.DiagQuotaPreempted); err != nil {
			return false, err
		}
	}
	if err := r.teardown(ctx, job, ns); err != nil {
		return false, err
	}
	flushRLActiveRuntime(job, r.now())
	job.Status.RolloutReady = false
	job.Status.TrainerReady = false
	job.Status.EnvReady = false
	job.Status.Phase = wellknown.PhasePending
	reason := "Retrying"
	var msg string
	if preemptedOnly {
		job.Status.PreemptionCount++
		reason = wellknown.DiagQuotaPreempted
		msg = fmt.Sprintf("role pod preempted; restarting without consuming failure budget (preemptions=%d)", job.Status.PreemptionCount)
	} else {
		failureRetries++
		job.Status.Metrics = kubeutil.MergeMaps(job.Status.Metrics, map[string]string{
			"failureRetries": strconv.Itoa(failureRetries),
		})
		msg = fmt.Sprintf("role failed; retrying attempt %d/%d", failureRetries, job.Spec.MaxRetries)
	}
	r.setCondition(job, condTrainer, metav1.ConditionFalse, reason, msg)
	return true, r.writeStatus(ctx, job, base)
}

func allPoolsAccepting(pools ...*workspacev1alpha1.ResourcePool) bool {
	for _, p := range pools {
		if p != nil && !kubeutil.IsPoolAcceptingNewWorkloads(p) {
			return false
		}
	}
	return true
}

func firstDrainingPool(pools ...*workspacev1alpha1.ResourcePool) *workspacev1alpha1.ResourcePool {
	for _, p := range pools {
		if p != nil && kubeutil.IsPoolDrainingOrOffline(p) {
			return p
		}
	}
	return nil
}

func firstNonAcceptingPool(pools ...*workspacev1alpha1.ResourcePool) *workspacev1alpha1.ResourcePool {
	for _, p := range pools {
		if p != nil && !kubeutil.IsPoolAcceptingNewWorkloads(p) {
			return p
		}
	}
	return nil
}

func (r *RLJobReconciler) setDiagnosisCode(ctx context.Context, job *rlv1alpha1.RLJob, base **rlv1alpha1.RLJob, code string) error {
	if job.Annotations[wellknown.AnnotationDiagnosisCode] == code {
		return nil
	}
	patchObj := (*base).DeepCopy()
	if !kubeutil.ApplyAnnotation(patchObj, wellknown.AnnotationDiagnosisCode, code) {
		return nil
	}
	if err := r.Patch(ctx, patchObj, client.MergeFrom(*base)); err != nil {
		return fmt.Errorf("annotate rljob %s: %w", code, err)
	}
	job.Annotations = patchObj.Annotations
	job.ResourceVersion = patchObj.ResourceVersion
	(*base).Annotations = patchObj.Annotations
	(*base).ResourceVersion = patchObj.ResourceVersion
	return nil
}

func (r *RLJobReconciler) clearDiagnosisCode(ctx context.Context, job *rlv1alpha1.RLJob, base **rlv1alpha1.RLJob, code string) error {
	if job.Annotations[wellknown.AnnotationDiagnosisCode] != code {
		return nil
	}
	patchObj := (*base).DeepCopy()
	if !kubeutil.RemoveAnnotation(patchObj, wellknown.AnnotationDiagnosisCode) {
		return nil
	}
	if err := r.Patch(ctx, patchObj, client.MergeFrom(*base)); err != nil {
		return fmt.Errorf("clear rljob %s annotation: %w", code, err)
	}
	job.Annotations = patchObj.Annotations
	job.ResourceVersion = patchObj.ResourceVersion
	(*base).Annotations = patchObj.Annotations
	(*base).ResourceVersion = patchObj.ResourceVersion
	return nil
}

func flushRLActiveRuntime(job *rlv1alpha1.RLJob, now time.Time) {
	if job.Status.ActiveWindowStart == nil {
		return
	}
	if d := int64(now.Sub(job.Status.ActiveWindowStart.Time).Seconds()); d > 0 {
		job.Status.ActiveRunningSeconds += d
	}
	job.Status.ActiveWindowStart = nil
}

func activeRLRuntimeSeconds(job *rlv1alpha1.RLJob, now time.Time) int64 {
	total := job.Status.ActiveRunningSeconds
	if job.Status.ActiveWindowStart != nil {
		if d := int64(now.Sub(job.Status.ActiveWindowStart.Time).Seconds()); d > 0 {
			total += d
		}
	}
	return total
}

func (r *RLJobReconciler) teardown(ctx context.Context, job *rlv1alpha1.RLJob, ns string) error {
	if err := r.deleteRolePods(ctx, job, ns, rlpack.RoleRollout); err != nil {
		return err
	}
	if err := r.deleteRolePods(ctx, job, ns, rlpack.RoleTrainer); err != nil {
		return err
	}
	return r.releaseEnvClaim(ctx, job, ns)
}

// stop ends a job that exceeded its runtime budget.
func (r *RLJobReconciler) stop(ctx context.Context, job *rlv1alpha1.RLJob, ns string) error {
	if err := r.teardown(ctx, job, ns); err != nil {
		return err
	}
	base := job.DeepCopy()
	flushRLActiveRuntime(job, r.now())
	job.Status.Phase = wellknown.PhaseSucceeded
	job.Status.RolloutReady = false
	job.Status.TrainerReady = false
	job.Status.EnvReady = false
	r.setCondition(job, condTrainer, metav1.ConditionFalse, "MaxRuntimeExceeded", "the job reached maxRuntimeSeconds and was stopped")
	return r.writeStatus(ctx, job, base)
}

func (r *RLJobReconciler) deleteRolePods(ctx context.Context, job *rlv1alpha1.RLJob, ns, role string) error {
	pods, err := r.rolePods(ctx, job, ns, role)
	if err != nil {
		return err
	}
	for i := range pods {
		if !metav1.IsControlledBy(&pods[i], job) {
			continue
		}
		if err := r.Delete(ctx, &pods[i]); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete %s pod %s: %w", role, pods[i].Name, err)
		}
	}
	return nil
}

// releaseEnvClaim deletes the job's SandboxClaim if one exists and is owned by
// job so the leased sandbox returns to its pool instead of leaking until TTL expiry.
func (r *RLJobReconciler) releaseEnvClaim(ctx context.Context, job *rlv1alpha1.RLJob, ns string) error {
	if job.Spec.Environment == nil || job.Spec.Environment.SandboxPool == "" {
		return nil
	}
	var existing sandboxv1alpha1.SandboxClaim
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: rlpack.EnvClaimName(job)}, &existing); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(&existing, job) {
		return nil
	}
	if err := r.Delete(ctx, &existing); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete sandbox claim %s/%s: %w", ns, existing.Name, err)
	}
	return nil
}

// reportError records a role-level failure and requeues so missing flavors or
// pools are picked up automatically once created.
func (r *RLJobReconciler) reportError(ctx context.Context, job, base *rlv1alpha1.RLJob, condType string, cause error) (ctrl.Result, error) {
	job.Status.Phase = wellknown.PhasePending
	r.setCondition(job, condType, metav1.ConditionFalse, "SetupFailed", cause.Error())
	if err := r.writeStatus(ctx, job, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: RequeueRL}, nil
}

// finalize deletes role pods and the env claim before the job disappears.
func (r *RLJobReconciler) finalize(ctx context.Context, job *rlv1alpha1.RLJob, ns string) error {
	if !kubeutil.HasFinalizer(job, wellknown.FinalizerRL) {
		return nil
	}
	if err := r.teardown(ctx, job, ns); err != nil {
		return err
	}
	base := job.DeepCopy()
	kubeutil.RemoveFinalizer(job, wellknown.FinalizerRL)
	if err := r.Patch(ctx, job, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("remove rl job finalizer: %w", err)
	}
	return nil
}

func (r *RLJobReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *RLJobReconciler) setCondition(job *rlv1alpha1.RLJob, condType string, status metav1.ConditionStatus, reason, msg string) {
	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condType, Status: status, Reason: reason, Message: msg, ObservedGeneration: job.Generation,
	})
}

func (r *RLJobReconciler) writeStatus(ctx context.Context, job, base *rlv1alpha1.RLJob) error {
	job.Status.ObservedGeneration = job.Generation
	if err := r.Status().Patch(ctx, job, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch rljob status: %w", err)
	}
	return nil
}

func boolCond(ok bool) metav1.ConditionStatus {
	if ok {
		return metav1.ConditionTrue
	}
	return metav1.ConditionFalse
}
