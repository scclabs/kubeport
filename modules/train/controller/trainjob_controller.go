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
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/train/pkg/trainpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// TrainJobReconciler runs one distributed training job as N worker pods.
//
// The module deliberately does not invent a new job abstraction: workers are
// plain pods owned by the TrainJob, which keeps logs, exec and kubectl
// debugging identical to the rest of the cluster. Gang admission, when Volcano
// is present, comes from a PodGroup rather than from the module's own
// bookkeeping.
type TrainJobReconciler struct {
	client.Client
}

// timeNow is time.Now behind a variable for tests.
func timeNow() time.Time { return time.Now() }

// runtimeDuration converts seconds to a Duration.
func runtimeDuration(seconds int64) time.Duration { return time.Duration(seconds) * time.Second }

// boolCond maps a boolean onto a condition status.
func boolCond(ok bool) metav1.ConditionStatus {
	if ok {
		return metav1.ConditionTrue
	}
	return metav1.ConditionFalse
}

// isTerminal reports whether a phase ends the job lifecycle.
func isTerminal(phase string) bool {
	return phase == wellknown.PhaseSucceeded || phase == wellknown.PhaseFailed
}

// requeueShort is how often a non-terminal job is re-examined.
const requeueShort = 15 * time.Second

// Conditions this reconciler owns.
const (
	condWorkers    = "WorkersReady"
	condGang       = "GangAdmitted"
	condComplete   = "Completed"
	condSuspended  = "Suspended"
	fieldNodeIndex = "metadata.name"
)

// SetupWithManager registers the training controller.
func (r *TrainJobReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&trainv1alpha1.TrainJob{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&corev1.Pod{}).
		Named("trainjob").
		Complete(r)
}

// Reconcile drives one TrainJob.
func (r *TrainJobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var job trainv1alpha1.TrainJob
	if err := r.Get(ctx, req.NamespacedName, &job); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := job.DeepCopy()
	ns := wellknown.WorkspaceNamespace(job.Spec.Workspace)

	if !job.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &job)
	}
	if !kubeutil.HasFinalizer(&job, wellknown.FinalizerTrainJob) {
		kubeutil.AddFinalizer(&job, wellknown.FinalizerTrainJob)
		if err := r.Patch(ctx, &job, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	// Never recreate workers for a job that has already reached terminal state.
	if isTerminal(job.Status.Phase) {
		return ctrl.Result{}, nil
	}

	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, client.ObjectKey{Name: job.Spec.InstanceType}, &it); err != nil {
		if apierrors.IsNotFound(err) {
			r.setState(&job, wellknown.PhasePending, condWorkers, metav1.ConditionFalse, "InstanceTypeNotFound",
				"instance type "+job.Spec.InstanceType+" does not exist")
			return ctrl.Result{RequeueAfter: requeueShort}, r.writeStatus(ctx, &job, base)
		}
		return ctrl.Result{}, fmt.Errorf("get instancetype %s: %w", job.Spec.InstanceType, err)
	}

	var poolSpec *workspacev1alpha1.ResourcePoolSpec
	if job.Spec.ResourcePool != "" {
		var pool workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, client.ObjectKey{Name: job.Spec.ResourcePool}, &pool); err == nil {
			var ws workspacev1alpha1.Workspace
			var wsPtr *workspacev1alpha1.Workspace
			if wsErr := r.Get(ctx, client.ObjectKey{Name: job.Spec.Workspace}, &ws); wsErr == nil {
				wsPtr = &ws
			}
			if vErr := kubeutil.ValidatePoolAccess(wsPtr, &pool, wellknown.WorkloadTrain); vErr != nil {
				r.setState(&job, wellknown.PhasePending, condWorkers, metav1.ConditionFalse, "ResourcePoolDenied", vErr.Error())
				return ctrl.Result{RequeueAfter: requeueShort}, r.writeStatus(ctx, &job, base)
			}
			poolSpec = &pool.Spec
		} else if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get resourcepool %s: %w", job.Spec.ResourcePool, err)
		}
	}

	if !trainpack.ShouldRun(&job) {
		return ctrl.Result{}, r.suspend(ctx, &job, base, ns)
	}

	// Wait for terminating workers from a prior retry or suspend before spawning
	// replacements or re-counting a failure attempt.
	existingWorkers, err := r.listWorkers(ctx, &job, ns)
	if err != nil {
		return ctrl.Result{}, err
	}
	for i := range existingWorkers {
		if !existingWorkers[i].DeletionTimestamp.IsZero() {
			return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
		}
	}

	gangEnabled := job.Spec.Workers > 1 && r.gangInstalled()
	if gangEnabled {
		if err := r.ensureGang(ctx, &job, &it.Spec); err != nil {
			return ctrl.Result{}, err
		}
	}
	if err := r.ensureTopology(ctx, &job, poolSpec, &it.Spec, ns, gangEnabled); err != nil {
		return ctrl.Result{}, err
	}

	workers, err := r.listWorkers(ctx, &job, ns)
	if err != nil {
		return ctrl.Result{}, err
	}

	phase := trainpack.Phase(workers)
	job.Status.Workers = job.Spec.Workers
	job.Status.MasterAddr = trainpack.MasterAddr(&job)
	var active int32
	for i := range workers {
		if workers[i].Status.Phase == corev1.PodRunning {
			active++
		}
	}
	job.Status.ActiveWorkers = active

	if phase == wellknown.PhaseFailed {
		// Record failed worker nodes for bad-node exclusion and tear down all
		// surviving workers so partial gangs never leak GPUs.
		for i := range workers {
			if workers[i].Status.Phase == corev1.PodFailed && workers[i].Spec.NodeName != "" {
				job.Status.SuspectedBadNodes = appendUnique(job.Status.SuspectedBadNodes, workers[i].Spec.NodeName)
			}
		}
		if err := r.deleteWorkers(ctx, &job, ns); err != nil {
			return ctrl.Result{}, err
		}
		if job.Status.Attempt < job.Spec.MaxRetries {
			job.Status.Attempt++
			job.Status.Phase = wellknown.PhasePending
			job.Status.ActiveWorkers = 0
			kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
				Type: condWorkers, Status: metav1.ConditionFalse,
				Reason:             "Retrying",
				Message:            fmt.Sprintf("worker failed; retrying attempt %d/%d", job.Status.Attempt, job.Spec.MaxRetries),
				ObservedGeneration: job.Generation,
			})
			if err := r.writeStatus(ctx, &job, base); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: 3 * time.Second}, nil
		}
	}

	job.Status.Phase = phase
	switch job.Status.Phase {
	case wellknown.PhaseRunning:
		if job.Status.StartTime == nil {
			t := metav1.Now()
			job.Status.StartTime = &t
		}
	case wellknown.PhaseSucceeded:
		if job.Status.CompletionTime == nil {
			t := metav1.Now()
			job.Status.CompletionTime = &t
		}
	case wellknown.PhaseFailed:
		if job.Status.CompletionTime == nil {
			t := metav1.Now()
			job.Status.CompletionTime = &t
		}
	}
	if cp := job.Spec.Checkpoint; cp != nil && cp.Path != "" {
		job.Status.LatestCheckpoint = cp.Path
	}

	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condWorkers, Status: boolCond(job.Status.Phase == wellknown.PhaseRunning),
		Reason: "Observed", Message: fmt.Sprintf("%d/%d workers running", active, job.Spec.Workers),
		ObservedGeneration: job.Generation,
	})
	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condComplete, Status: boolCond(job.Status.Phase == wellknown.PhaseSucceeded),
		Reason: "Terminal", Message: "phase is " + job.Status.Phase,
		ObservedGeneration: job.Generation,
	})

	if err := r.writeStatus(ctx, &job, base); err != nil {
		return ctrl.Result{}, err
	}

	if isTerminal(job.Status.Phase) {
		return ctrl.Result{}, nil
	}
	if job.Spec.MaxRuntimeSeconds > 0 && job.Status.StartTime != nil {
		deadline := job.Status.StartTime.Add(runtimeDuration(job.Spec.MaxRuntimeSeconds))
		if timeNow().After(deadline) {
			ctrl.LoggerFrom(ctx).Info("training job exceeded maxRuntimeSeconds", "job", job.Name)
			return ctrl.Result{}, r.stop(ctx, &job, ns, "MaxRuntimeExceeded")
		}
		return ctrl.Result{RequeueAfter: requeueShort}, nil
	}
	return ctrl.Result{RequeueAfter: requeueShort}, nil
}

// ensureTopology creates the master service and every worker pod.
func (r *TrainJobReconciler) ensureTopology(ctx context.Context, job *trainv1alpha1.TrainJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, ns string, gangEnabled bool) error {
	svc := trainpack.MasterService(job)
	var live corev1.Service
	if err := r.Get(ctx, client.ObjectKeyFromObject(svc), &live); apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(job, svc, r.Scheme()); err != nil {
			return fmt.Errorf("own master service: %w", err)
		}
		if err := r.Create(ctx, svc); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create master service: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("get master service: %w", err)
	}

	for rank := int32(0); rank < job.Spec.Workers; rank++ {
		desired := trainpack.WorkerWithPool(job, pool, it, rank)
		if gangEnabled {
			trainpack.AttachGang(desired, job)
		}
		var cur corev1.Pod
		err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: desired.Name}, &cur)
		if err == nil {
			continue
		}
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get worker %s: %w", desired.Name, err)
		}
		if err := controllerutil.SetControllerReference(job, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own worker: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create worker %s: %w", desired.Name, err)
		}
	}
	return nil
}

// gangInstalled reports whether the Volcano PodGroup CRD is served.
//
// A cluster without Volcano is a supported configuration, so absence must be a
// quiet "no gang" rather than an error that blocks every multi-node job.
func (r *TrainJobReconciler) gangInstalled() bool {
	if r.RESTMapper() == nil {
		return false
	}
	_, err := r.RESTMapper().RESTMapping(trainpack.GangGroupGVK.GroupKind(), trainpack.GangGroupGVK.Version)
	return err == nil
}

// ensureGang creates the Volcano PodGroup when Volcano is installed.
//
// Absence of Volcano is not an error: the job still runs, it simply loses
// all-or-nothing admission.
func (r *TrainJobReconciler) ensureGang(ctx context.Context, job *trainv1alpha1.TrainJob, it *workspacev1alpha1.InstanceTypeSpec) error {
	if job.Spec.Workers <= 1 || !r.gangInstalled() {
		return nil
	}
	pg := trainpack.PodGroupWithFlavor(job, it)
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(pg.GroupVersionKind())
	err := r.Get(ctx, client.ObjectKeyFromObject(pg), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, pg); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create podgroup: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get podgroup: %w", err)
	}
	return nil
}

func appendUnique(items []string, val string) []string {
	for _, s := range items {
		if s == val {
			return items
		}
	}
	return append(items, val)
}

// suspend deletes the workers but keeps the job object and queue position.
func (r *TrainJobReconciler) suspend(ctx context.Context, job, base *trainv1alpha1.TrainJob, ns string) error {
	if err := r.deleteWorkers(ctx, job, ns); err != nil {
		return err
	}
	job.Status.Phase = wellknown.PhasePaused
	job.Status.ActiveWorkers = 0
	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condSuspended, Status: metav1.ConditionTrue, Reason: "Suspended",
		Message: "spec.suspend is set; workers are removed", ObservedGeneration: job.Generation,
	})
	return r.writeStatus(ctx, job, base)
}

// stop is the max-runtime kill.
func (r *TrainJobReconciler) stop(ctx context.Context, job *trainv1alpha1.TrainJob, ns, reason string) error {
	base := job.DeepCopy()
	if err := r.deleteWorkers(ctx, job, ns); err != nil {
		return err
	}
	job.Status.Phase = wellknown.PhaseFailed
	now := metav1.Now()
	job.Status.CompletionTime = &now
	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condComplete, Status: metav1.ConditionFalse, Reason: reason,
		Message: "job exceeded its runtime budget and was stopped", ObservedGeneration: job.Generation,
	})
	return r.writeStatus(ctx, job, base)
}

// deleteWorkers removes every worker pod of the job.
func (r *TrainJobReconciler) deleteWorkers(ctx context.Context, job *trainv1alpha1.TrainJob, ns string) error {
	workers, err := r.listWorkers(ctx, job, ns)
	if err != nil {
		return err
	}
	for i := range workers {
		if err := kubeutil.DeleteIfExists(ctx, r.Client, &workers[i]); err != nil {
			return err
		}
	}
	return nil
}

// listWorkers returns the job's worker pods in rank order.
func (r *TrainJobReconciler) listWorkers(ctx context.Context, job *trainv1alpha1.TrainJob, ns string) ([]corev1.Pod, error) {
	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{
		"kubeport.scclabs.dev/job": job.Name,
	})
	if err != nil {
		return nil, err
	}
	out := make([]corev1.Pod, 0, len(pods))
	for i := range pods {
		if metav1.IsControlledBy(&pods[i], job) {
			out = append(out, pods[i])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// finalize removes the gang object after the owned pods are gone.
func (r *TrainJobReconciler) finalize(ctx context.Context, job *trainv1alpha1.TrainJob) error {
	if !kubeutil.HasFinalizer(job, wellknown.FinalizerTrainJob) {
		return nil
	}
	if r.gangInstalled() {
		pg := trainpack.PodGroup(job)
		if err := kubeutil.DeleteIfExists(ctx, r.Client, pg); err != nil && !meta.IsNoMatchError(err) {
			return err
		}
	}
	base := job.DeepCopy()
	kubeutil.RemoveFinalizer(job, wellknown.FinalizerTrainJob)
	return r.Patch(ctx, job, client.MergeFrom(base))
}

func (r *TrainJobReconciler) setState(job *trainv1alpha1.TrainJob, phase, condType string, status metav1.ConditionStatus, reason, msg string) {
	job.Status.Phase = phase
	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condType, Status: status, Reason: reason, Message: msg, ObservedGeneration: job.Generation,
	})
}

func (r *TrainJobReconciler) writeStatus(ctx context.Context, job, base *trainv1alpha1.TrainJob) error {
	job.Status.ObservedGeneration = job.Generation
	if err := r.Status().Patch(ctx, job, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch trainjob status: %w", err)
	}
	return nil
}
