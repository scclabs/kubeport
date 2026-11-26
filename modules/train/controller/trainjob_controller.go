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
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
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
// debugging identical to the rest of the cluster. All workloads share the
// default kube-scheduler while Kueue coordinates quota, cohort borrowing,
// priority preemption, and multi-node PodGroup all-or-nothing admission.
type TrainJobReconciler struct {
	client.Client
	// Logs reads a worker pod's container log. It is injected so the controller
	// does not need the REST config and so tests can fake a workload's output.
	Logs PodLogReader
	// Recorder emits a TrainJob Event on each state transition. Nil-safe: a
	// reconciler built without one (tests, or a caller that does not care) simply
	// records nothing.
	Recorder record.EventRecorder
	// APIReader reads the job's current status straight from the API server.
	// Transition Events are decided from the previous status, and the informer
	// cache can still show the status from before the last write, which would
	// make one transition emit twice. Nil falls back to the reconcile's own copy.
	APIReader client.Reader
}

// Event reasons on a TrainJob. Each is emitted on a transition, never on a
// steady state, so a reconciler that runs again without change emits nothing.
const (
	EventWaitingForAdmission = "WaitingForAdmission"
	EventAdmitted            = "Admitted"
	EventRetrying            = "Retrying"
	EventQuotaPreempted      = "QuotaPreempted"
	EventBadNodeExcluded     = "BadNodeExcluded"
)

// PodLogReader reads a pod container's log tail.
type PodLogReader func(ctx context.Context, namespace, pod, container string) (string, error)

// measureAttempts bounds how many worker logs one success transition reads.
//
// Rank 0 is the pod that measures: nccl-tests prints its summary only on the
// main process (its PRINT is guarded by is_main_thread, set from `proc == 0`)
// and every launcher prints the same way, so the first read answers almost
// always. The bound is there so a payload that reported on another rank is
// still found without turning a 1024-worker success into 1024 log reads.
const measureAttempts = 3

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
		Owns(&corev1.Service{}).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.jobsForWorkspace)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.jobsForResourcePool)).
		Watches(&workspacev1alpha1.InstanceType{}, handler.EnqueueRequestsFromMapFunc(r.jobsForInstanceType)).
		Named("trainjob").
		Complete(r)
}

func (r *TrainJobReconciler) jobsForWorkspace(ctx context.Context, obj client.Object) []reconcile.Request {
	var list trainv1alpha1.TrainJobList
	if err := r.List(ctx, &list, client.InNamespace(wellknown.WorkspaceNamespace(obj.GetName()))); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

func (r *TrainJobReconciler) jobsForResourcePool(ctx context.Context, obj client.Object) []reconcile.Request {
	var list trainv1alpha1.TrainJobList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		if list.Items[i].Spec.ResourcePool == obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
		}
	}
	return reqs
}

func (r *TrainJobReconciler) jobsForInstanceType(ctx context.Context, obj client.Object) []reconcile.Request {
	var list trainv1alpha1.TrainJobList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		if list.Items[i].Spec.InstanceType == obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
		}
	}
	return reqs
}

// Reconcile drives one TrainJob.
func (r *TrainJobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var job trainv1alpha1.TrainJob
	if err := r.Get(ctx, req.NamespacedName, &job); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := job.DeepCopy()
	ns := job.Namespace
	if err := kubeutil.ValidateWorkspaceNamespace(&job, job.Spec.Workspace); err != nil {
		r.setState(&job, wellknown.PhaseFailed, "InvalidWorkspace", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &job, base)
	}

	if !job.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &job, ns)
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
				return ctrl.Result{}, fmt.Errorf("mark trainjob workspace-suspended: %w", err)
			}
			base = job.DeepCopy()
		}
		return ctrl.Result{}, r.suspend(ctx, &job, base, ns)
	}
	if job.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagWorkspaceSuspended {
		if kubeutil.RemoveAnnotation(&job, wellknown.AnnotationDiagnosisCode) {
			if err := r.Patch(ctx, &job, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("clear trainjob workspace-suspended annotation: %w", err)
			}
			base = job.DeepCopy()
		}
	}

	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, client.ObjectKey{Name: job.Spec.InstanceType}, &it); err != nil {
		if apierrors.IsNotFound(err) {
			r.setState(&job, wellknown.PhasePending, "InstanceTypeNotFound",
				"instance type "+job.Spec.InstanceType+" does not exist")
			return ctrl.Result{RequeueAfter: requeueShort}, r.writeStatus(ctx, &job, base)
		}
		return ctrl.Result{}, fmt.Errorf("get instancetype %s: %w", job.Spec.InstanceType, err)
	}

	var poolSpec *workspacev1alpha1.ResourcePoolSpec
	if job.Spec.ResourcePool != "" {
		var pool workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, client.ObjectKey{Name: job.Spec.ResourcePool}, &pool); err != nil {
			if apierrors.IsNotFound(err) {
				r.setState(&job, wellknown.PhasePending, "ResourcePoolNotFound",
					"resource pool "+job.Spec.ResourcePool+" does not exist")
				return ctrl.Result{RequeueAfter: requeueShort}, r.writeStatus(ctx, &job, base)
			}
			return ctrl.Result{}, fmt.Errorf("get resourcepool %s: %w", job.Spec.ResourcePool, err)
		}
		if vErr := kubeutil.ValidatePoolAccess(wsPtr, &pool, wellknown.WorkloadTrain); vErr != nil {
			r.setState(&job, wellknown.PhasePending, "ResourcePoolDenied", vErr.Error())
			return ctrl.Result{RequeueAfter: requeueShort}, r.writeStatus(ctx, &job, base)
		}
		poolSpec = kubeutil.EffectivePoolSpec(&pool)
	}

	if !trainpack.ShouldRun(&job) {
		return ctrl.Result{}, r.suspend(ctx, &job, base, ns)
	}
	kubeutil.RemoveCondition(&job.Status.Conditions, condSuspended)

	sharedVolumes, volErr := r.resolveSharedVolumes(ctx, &job)
	if volErr != nil {
		if strings.Contains(volErr.Error(), "not allowed") || strings.Contains(volErr.Error(), "ReadWriteOnce") {
			r.setState(&job, wellknown.PhaseFailed, "InvalidVolume", volErr.Error())
			return ctrl.Result{}, r.writeStatus(ctx, &job, base)
		}
		r.setState(&job, wellknown.PhasePending, "SharedVolumePending", volErr.Error())
		return ctrl.Result{RequeueAfter: requeueShort}, r.writeStatus(ctx, &job, base)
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

	if err := r.ensureTopology(ctx, &job, poolSpec, &it.Spec, sharedVolumes, ns); err != nil {
		return ctrl.Result{}, err
	}

	workers, err := r.listWorkers(ctx, &job, ns)
	if err != nil {
		return ctrl.Result{}, err
	}

	phase := trainpack.Phase(workers, job.Spec.Workers)
	job.Status.Workers = job.Spec.Workers
	job.Status.MasterAddr = trainpack.MasterAddr(&job)
	var active int32
	for i := range workers {
		if workers[i].Status.Phase == corev1.PodRunning {
			active++
		}
	}
	job.Status.ActiveWorkers = active

	var preempted bool
	if phase == wellknown.PhaseFailed {
		// Record failed worker nodes for bad-node exclusion and tear down all
		// surviving workers so partial gangs never leak GPUs. Preempted pods
		// indicate healthy nodes reclaimed by higher-priority work, so they
		// must never poison SuspectedBadNodes.
		for i := range workers {
			if workers[i].Status.Phase != corev1.PodFailed {
				continue
			}
			if trainpack.IsPodPreempted(&workers[i]) {
				preempted = true
				continue
			}
			if workers[i].Spec.NodeName != "" {
				before := len(job.Status.SuspectedBadNodes)
				job.Status.SuspectedBadNodes = appendUnique(job.Status.SuspectedBadNodes, workers[i].Spec.NodeName)
				if len(job.Status.SuspectedBadNodes) > before {
					r.emit(&job, corev1.EventTypeWarning, EventBadNodeExcluded,
						fmt.Sprintf("node %s failed a worker; excluded from the next attempt", workers[i].Spec.NodeName))
				}
			}
		}
		if preempted {
			if job.Annotations == nil {
				job.Annotations = map[string]string{}
			}
			if job.Annotations[wellknown.AnnotationDiagnosisCode] != wellknown.DiagQuotaPreempted {
				job.Annotations[wellknown.AnnotationDiagnosisCode] = wellknown.DiagQuotaPreempted
				r.emit(&job, corev1.EventTypeNormal, EventQuotaPreempted,
					"worker preempted by higher-priority work; its node is not excluded")
				if err := r.Patch(ctx, &job, client.MergeFrom(base)); err != nil {
					return ctrl.Result{}, fmt.Errorf("annotate preempted trainjob: %w", err)
				}
				base = job.DeepCopy()
			}
		}
		if job.Status.Attempt < job.Spec.MaxRetries {
			if err := r.deleteGroupWorkloads(ctx, &job, ns, job.Status.Attempt); err != nil {
				return ctrl.Result{}, err
			}
			if err := r.deleteWorkers(ctx, &job, ns); err != nil {
				return ctrl.Result{}, err
			}
			job.Status.Attempt++
			job.Status.Phase = wellknown.PhasePending
			job.Status.ActiveWorkers = 0
			reason := "Retrying"
			msg := fmt.Sprintf("worker failed; retrying attempt %d/%d", job.Status.Attempt, job.Spec.MaxRetries)
			if preempted {
				reason = wellknown.DiagQuotaPreempted
				msg = fmt.Sprintf("worker preempted; retrying attempt %d/%d", job.Status.Attempt, job.Spec.MaxRetries)
			}
			kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
				Type: condWorkers, Status: metav1.ConditionFalse,
				Reason:             reason,
				Message:            msg,
				ObservedGeneration: job.Generation,
			})
			r.emit(&job, corev1.EventTypeNormal, EventRetrying, msg)
			if err := r.writeStatus(ctx, &job, base); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: 3 * time.Second}, nil
		}
		// Final failure: delete only non-failed sibling pods to release remaining GPUs
		// while preserving failed worker pods so container logs remain inspectable.
		if err := r.deleteNonFailedWorkers(ctx, &job, ns); err != nil {
			return ctrl.Result{}, err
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
		// The numbers this run measured have to be read on the pass that first
		// computes Succeeded: a terminal job is never reconciled again (see the
		// guard above), so a number left behind in a worker's log is a number
		// nobody will ever read.
		if len(job.Status.Metrics) == 0 {
			job.Status.Metrics = r.measure(ctx, workers)
		}
	case wellknown.PhaseFailed:
		if job.Status.CompletionTime == nil {
			t := metav1.Now()
			job.Status.CompletionTime = &t
		}
	}
	if cp := job.Spec.Checkpoint; cp != nil && cp.Path != "" &&
		(job.Status.Phase == wellknown.PhaseRunning || job.Status.Phase == wellknown.PhaseSucceeded) {
		job.Status.LatestCheckpoint = cp.Path
	}

	if gang := r.gangCondition(ctx, &job, workers); gang != nil {
		r.noteGang(ctx, &job, base, gang)
		kubeutil.SetCondition(&job.Status.Conditions, gang)
	}
	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condWorkers, Status: boolCond(job.Status.Phase == wellknown.PhaseRunning),
		Reason: "Observed", Message: fmt.Sprintf("%d/%d workers running", active, job.Spec.Workers),
		ObservedGeneration: job.Generation,
	})
	completeReason := "Terminal"
	if preempted && job.Status.Phase == wellknown.PhaseFailed {
		completeReason = wellknown.DiagQuotaPreempted
	}
	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condComplete, Status: boolCond(job.Status.Phase == wellknown.PhaseSucceeded),
		Reason: completeReason, Message: "phase is " + job.Status.Phase,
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

func (r *TrainJobReconciler) resolveSharedVolumes(ctx context.Context, job *trainv1alpha1.TrainJob) (map[string]*storagev1alpha1.SharedVolume, error) {
	out := make(map[string]*storagev1alpha1.SharedVolume)
	for _, v := range job.Spec.Volumes {
		if v.Kind == "cloudDisk" && job.Spec.Workers > 1 {
			return nil, fmt.Errorf("cloudDisk %q is ReadWriteOnce and cannot be mounted across multi-worker TrainJobs", v.Name)
		}
		if v.Kind != "sharedVolume" {
			continue
		}
		if _, ok := out[v.Name]; ok {
			continue
		}
		sv, err := kubeutil.ResolveSharedVolume(ctx, r.Client, v.Name, job.Spec.Workspace)
		if err != nil {
			return nil, err
		}
		out[v.Name] = sv
	}
	if cp := job.Spec.Checkpoint; cp != nil && cp.Volume != "" {
		if _, ok := out[cp.Volume]; !ok {
			sv, err := kubeutil.ResolveSharedVolume(ctx, r.Client, cp.Volume, job.Spec.Workspace)
			if err != nil {
				return nil, err
			}
			out[cp.Volume] = sv
		}
	}
	return out, nil
}

// ensureTopology creates the master service and every worker pod.
func (r *TrainJobReconciler) ensureTopology(ctx context.Context, job *trainv1alpha1.TrainJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, sharedVolumes map[string]*storagev1alpha1.SharedVolume, ns string) error {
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
		desired := trainpack.WorkerWithVolumes(job, pool, it, rank, sharedVolumes)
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
	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condWorkers, Status: metav1.ConditionFalse, Reason: "Suspended",
		Message: "spec.suspend is set; no workers are running", ObservedGeneration: job.Generation,
	})
	// No pods means no pod group to have been admitted; a stale Admitted
	// condition would describe a group that no longer exists.
	kubeutil.RemoveCondition(&job.Status.Conditions, condGang)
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

func (r *TrainJobReconciler) deleteNonFailedWorkers(ctx context.Context, job *trainv1alpha1.TrainJob, ns string) error {
	workers, err := r.listWorkers(ctx, job, ns)
	if err != nil {
		return err
	}
	for i := range workers {
		if workers[i].Status.Phase == corev1.PodFailed {
			continue
		}
		// Kueue keeps a pod it admitted in its group until the group's Workload
		// is deleted. The pod is going away anyway, so drop the finalizer here;
		// otherwise the sibling counts as active and the group never finishes.
		base := workers[i].DeepCopy()
		if controllerutil.RemoveFinalizer(&workers[i], wellknown.FinalizerKueuePod) {
			if err := r.Patch(ctx, &workers[i], client.MergeFrom(base)); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
		}
		if err := kubeutil.DeleteIfExists(ctx, r.Client, &workers[i]); err != nil {
			return err
		}
	}
	return nil
}

// kueueGroup is the API group of Kueue's Workload.
const kueueGroup = "kueue.x-k8s.io"

// deleteGroupWorkloads deletes the Kueue Workloads of this job's pod group for
// attempts 0..upTo. Kueue releases a group's pods only when the group's
// Workload is deleted, so this must run before the pods are deleted: otherwise
// the pods stay Terminating and the Workload keeps its quota. A job without a
// pod group, or a cluster without Kueue, has no Workload to delete.
func (r *TrainJobReconciler) deleteGroupWorkloads(ctx context.Context, job *trainv1alpha1.TrainJob, ns string, upTo int32) error {
	if job.Spec.Workers <= 1 || job.Spec.Queue == "" {
		return nil
	}
	gvk, found, err := r.workloadGVK()
	if err != nil || !found {
		return err
	}
	for attempt := int32(0); attempt <= upTo; attempt++ {
		wl := &unstructured.Unstructured{}
		wl.SetGroupVersionKind(gvk)
		wl.SetNamespace(ns)
		wl.SetName(trainpack.PodGroupName(job, attempt))
		if err := kubeutil.DeleteIfExists(ctx, r.Client, wl); err != nil {
			return fmt.Errorf("delete Kueue Workload %s: %w", wl.GetName(), err)
		}
	}
	return nil
}

// workloadGVK resolves the Kueue Workload kind the apiserver serves. found is
// false on a cluster without Kueue, which has no Workload to read or delete.
func (r *TrainJobReconciler) workloadGVK() (gvk schema.GroupVersionKind, found bool, err error) {
	// The mapper resolves the version the apiserver serves, so this follows
	// the same served-version rule as the workspace module's projection.
	mapping, err := r.Client.RESTMapper().RESTMapping(schema.GroupKind{Group: kueueGroup, Kind: "Workload"})
	if meta.IsNoMatchError(err) {
		return schema.GroupVersionKind{}, false, nil
	}
	if err != nil {
		return schema.GroupVersionKind{}, false, fmt.Errorf("resolve Kueue Workload kind: %w", err)
	}
	return mapping.GroupVersionKind, true, nil
}

// gangWaitingFallback is the admission message when Kueue's Workload cannot be
// read; the condition still has to say what is happening.
const gangWaitingFallback = "waiting for Kueue to admit the pod group"

// gangCondition is the GangAdmitted condition for a multi-node queued job, or
// nil when the job is not a pod group. Kueue admits a group atomically, so the
// group is either fully gated (waiting) or released (admitted). A single-worker
// job has no pod group: its pod is gated under its own Workload, which the
// Phase already reports as Pending.
func (r *TrainJobReconciler) gangCondition(ctx context.Context, job *trainv1alpha1.TrainJob, workers []corev1.Pod) *metav1.Condition {
	if job.Spec.Queue == "" || job.Spec.Workers <= 1 || len(workers) == 0 {
		return nil
	}
	gated := 0
	for i := range workers {
		if trainpack.Gated(&workers[i]) {
			gated++
		}
	}
	if gated > 0 && gated < len(workers) {
		// Kueue lifts the gates one pod at a time. A mixed group is a transition
		// in progress, not a decision: keep the condition as it was, so the
		// admission does not flap between Waiting and Admitted and emit twice.
		return nil
	}
	if gated == len(workers) {
		return &metav1.Condition{
			Type: condGang, Status: metav1.ConditionFalse, Reason: "WaitingForAdmission",
			Message:            r.admissionMessage(ctx, job),
			ObservedGeneration: job.Generation,
		}
	}
	return &metav1.Condition{
		Type: condGang, Status: metav1.ConditionTrue, Reason: "Admitted",
		Message:            "pod group admitted by Kueue",
		ObservedGeneration: job.Generation,
	}
}

// admissionMessage quotes why Kueue has not reserved quota for the current
// attempt's pod group, taken from the Workload's QuotaReserved condition.
func (r *TrainJobReconciler) admissionMessage(ctx context.Context, job *trainv1alpha1.TrainJob) string {
	gvk, found, err := r.workloadGVK()
	if err != nil || !found {
		return gangWaitingFallback
	}
	wl := &unstructured.Unstructured{}
	wl.SetGroupVersionKind(gvk)
	if err := r.Get(ctx, client.ObjectKey{Namespace: job.Namespace, Name: trainpack.PodGroupName(job, job.Status.Attempt)}, wl); err != nil {
		return gangWaitingFallback
	}
	conds, _, _ := unstructured.NestedSlice(wl.Object, "status", "conditions")
	for _, raw := range conds {
		c, ok := raw.(map[string]any)
		if !ok || c["type"] != "QuotaReserved" || c["status"] != string(metav1.ConditionFalse) {
			continue
		}
		reason, _ := c["reason"].(string)
		msg, _ := c["message"].(string)
		switch {
		case reason != "" && msg != "":
			return reason + ": " + msg
		case msg != "":
			return msg
		case reason != "":
			return reason
		}
	}
	return gangWaitingFallback
}

// listWorkers returns the job's worker pods in numeric rank order.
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
	sort.Slice(out, func(i, j int) bool {
		ri, errI := strconv.Atoi(out[i].Labels["kubeport.scclabs.dev/rank"])
		rj, errJ := strconv.Atoi(out[j].Labels["kubeport.scclabs.dev/rank"])
		if errI == nil && errJ == nil && ri != rj {
			return ri < rj
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// measure reads the numbers a run reported about itself out of its workers'
// output.
//
// The payload is a third-party binary — nccl-tests, or whatever a user's image
// runs — so it cannot write a status field. Its output is the only channel it
// has, and reading it back is this reconciler's job. Workers are in rank order
// (listWorkers sorts them), so this reads rank 0 and then, at most,
// measureAttempts-1 more.
func (r *TrainJobReconciler) measure(ctx context.Context, workers []corev1.Pod) []trainv1alpha1.TrainMetric {
	if r.Logs == nil {
		return nil
	}
	for i := range workers {
		if i >= measureAttempts {
			break
		}
		if m, ok := trainpack.MeasureMetric(r.logTail(ctx, &workers[i])); ok {
			return []trainv1alpha1.TrainMetric{*m}
		}
	}
	return nil
}

// logTail reads a worker's Kubernetes termination-log message first (where a
// payload can put its number so it survives log truncation), falling back to
// the trailing 8KiB of container logs.
func (r *TrainJobReconciler) logTail(ctx context.Context, pod *corev1.Pod) string {
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		if cs.State.Terminated != nil && strings.TrimSpace(cs.State.Terminated.Message) != "" {
			return strings.TrimSpace(cs.State.Terminated.Message)
		}
	}
	if len(pod.Spec.Containers) == 0 {
		return ""
	}
	out, err := r.Logs(ctx, pod.Namespace, pod.Name, pod.Spec.Containers[0].Name)
	if err != nil {
		return ""
	}
	return out
}

// podLogTail reads the last 200 lines of a container log, capped at 1MiB read
// and 8KiB retained, which is enough to hold a workload's final summary.
func podLogTail(cs kubernetes.Interface) PodLogReader {
	return func(ctx context.Context, namespace, pod, container string) (string, error) {
		tail := int64(200)
		stream, err := cs.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
			Container: container,
			TailLines: &tail,
		}).Stream(ctx)
		if err != nil {
			return "", err
		}
		defer func() { _ = stream.Close() }()

		const (
			maxRead = 1 << 20 // cap stream read at 1MiB
			maxLog  = 8 << 10 // retain trailing 8KiB
		)
		data, err := io.ReadAll(io.LimitReader(stream, maxRead))
		if err != nil && len(data) == 0 {
			return "", err
		}
		if len(data) > maxLog {
			data = data[len(data)-maxLog:]
		}
		return strings.TrimSpace(string(data)), nil
	}
}

// finalize removes owned worker pods, master service, and finalizer once cleanup completes.
func (r *TrainJobReconciler) finalize(ctx context.Context, job *trainv1alpha1.TrainJob, ns string) error {
	if !kubeutil.HasFinalizer(job, wellknown.FinalizerTrainJob) {
		return nil
	}
	if err := r.deleteGroupWorkloads(ctx, job, ns, job.Status.Attempt); err != nil {
		return err
	}
	if err := r.deleteWorkers(ctx, job, ns); err != nil {
		return err
	}
	var svc corev1.Service
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: trainpack.MasterServiceName(job)}, &svc); err == nil {
		if metav1.IsControlledBy(&svc, job) {
			if err := kubeutil.DeleteIfExists(ctx, r.Client, &svc); err != nil {
				return err
			}
		}
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	base := job.DeepCopy()
	kubeutil.RemoveFinalizer(job, wellknown.FinalizerTrainJob)
	return r.Patch(ctx, job, client.MergeFrom(base))
}

func (r *TrainJobReconciler) setState(job *trainv1alpha1.TrainJob, phase, reason, msg string) {
	job.Status.Phase = phase
	kubeutil.SetCondition(&job.Status.Conditions, &metav1.Condition{
		Type: condWorkers, Status: metav1.ConditionFalse, Reason: reason, Message: msg, ObservedGeneration: job.Generation,
	})
}

// noteGang emits an Event when the admission state changes. A change in the
// message alone is not a transition and emits nothing.
func (r *TrainJobReconciler) noteGang(ctx context.Context, job, base *trainv1alpha1.TrainJob, gang *metav1.Condition) {
	prevConds := base.Status.Conditions
	if r.APIReader != nil {
		var fresh trainv1alpha1.TrainJob
		if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(job), &fresh); err == nil {
			prevConds = fresh.Status.Conditions
		}
	}
	prev := meta.FindStatusCondition(prevConds, condGang)
	if prev != nil && prev.Status == gang.Status && prev.Reason == gang.Reason {
		return
	}
	switch gang.Reason {
	case "WaitingForAdmission":
		r.emit(job, corev1.EventTypeNormal, EventWaitingForAdmission, gang.Message)
	case "Admitted":
		r.emit(job, corev1.EventTypeNormal, EventAdmitted, gang.Message)
	}
}

// emit records an Event on the job if a recorder was injected.
func (r *TrainJobReconciler) emit(job *trainv1alpha1.TrainJob, eventType, reason, msg string) {
	if r.Recorder == nil {
		return
	}
	r.Recorder.Event(job, eventType, reason, msg)
}

func (r *TrainJobReconciler) writeStatus(ctx context.Context, job, base *trainv1alpha1.TrainJob) error {
	job.Status.ObservedGeneration = job.Generation
	if err := r.Status().Patch(ctx, job, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch trainjob status: %w", err)
	}
	return nil
}
