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
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/infer/pkg/inferpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// InferServiceReconciler serves a model across standard Pod/LWS and optional
// llm-d (GAIE InferencePool + EPP + P/D disaggregation) data planes.
type InferServiceReconciler struct {
	client.Client
	RESTMapper meta.RESTMapper
}

// Conditions this reconciler owns.
const (
	condReplicas   = "ReplicasReady"
	condEndpoint   = "EndpointReady"
	condCanary     = "CanaryPassed"
	condAutoscaler = "AutoscalerReady"
	condLLMRouting = "LLMRoutingReady"
	condRollout    = "Rollout"
)

// requeueInfer is how often a serving service is re-examined for schedule windows.
const requeueInfer = 30 * time.Second

// SetupWithManager registers the inference controller.
func (r *InferServiceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RESTMapper == nil {
		r.RESTMapper = mgr.GetRESTMapper()
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&inferv1alpha1.InferService{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.Service{}).
		Owns(&appsv1.ControllerRevision{}).
		Owns(&appsv1.Deployment{}).
		Owns(&autoscalingv2.HorizontalPodAutoscaler{}).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.servicesForWorkspace)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.servicesForResourcePool)).
		Watches(&workspacev1alpha1.InstanceType{}, handler.EnqueueRequestsFromMapFunc(r.servicesForInstanceType)).
		Watches(&catalogv1alpha1.Model{}, handler.EnqueueRequestsFromMapFunc(r.servicesForModel)).
		Watches(&storagev1alpha1.ObjectMount{}, handler.EnqueueRequestsFromMapFunc(r.servicesForObjectMount)).
		Named("inferservice").
		Complete(r)
}

func (r *InferServiceReconciler) servicesForWorkspace(ctx context.Context, obj client.Object) []reconcile.Request {
	var list inferv1alpha1.InferServiceList
	if err := r.List(ctx, &list, client.InNamespace(wellknown.WorkspaceNamespace(obj.GetName()))); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

func (r *InferServiceReconciler) servicesForResourcePool(ctx context.Context, obj client.Object) []reconcile.Request {
	var list inferv1alpha1.InferServiceList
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

func (r *InferServiceReconciler) servicesForInstanceType(ctx context.Context, obj client.Object) []reconcile.Request {
	var list inferv1alpha1.InferServiceList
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

func (r *InferServiceReconciler) servicesForModel(ctx context.Context, obj client.Object) []reconcile.Request {
	var list inferv1alpha1.InferServiceList
	if err := r.List(ctx, &list, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		if list.Items[i].Spec.Model == obj.GetName() && list.Items[i].Spec.ModelVersion == "" {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
		}
	}
	return reqs
}

func (r *InferServiceReconciler) servicesForObjectMount(ctx context.Context, obj client.Object) []reconcile.Request {
	var list inferv1alpha1.InferServiceList
	if err := r.List(ctx, &list, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		for _, v := range list.Items[i].Spec.Volumes {
			if v.Kind == "objectMount" && v.Name == obj.GetName() {
				reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
				break
			}
		}
	}
	return reqs
}

// Reconcile drives one InferService.
func (r *InferServiceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var svc inferv1alpha1.InferService
	if err := r.Get(ctx, req.NamespacedName, &svc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := svc.DeepCopy()
	ns := svc.Namespace
	if err := kubeutil.ValidateWorkspaceNamespace(&svc, svc.Spec.Workspace); err != nil {
		svc.Status.Phase = wellknown.PhaseFailed
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condReplicas, Status: metav1.ConditionFalse, Reason: "InvalidWorkspace",
			Message: err.Error(), ObservedGeneration: svc.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &svc, base)
	}
	if !svc.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	if handled, res, err := r.handleRollback(ctx, &svc, base); handled || err != nil {
		return res, err
	}

	var wsPtr *workspacev1alpha1.Workspace
	if svc.Spec.Workspace != "" {
		var ws workspacev1alpha1.Workspace
		if wsErr := r.Get(ctx, client.ObjectKey{Name: svc.Spec.Workspace}, &ws); wsErr == nil {
			wsPtr = &ws
		} else if !apierrors.IsNotFound(wsErr) {
			return ctrl.Result{}, fmt.Errorf("get workspace %s: %w", svc.Spec.Workspace, wsErr)
		}
	}

	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, client.ObjectKey{Name: svc.Spec.InstanceType}, &it); err != nil {
		if apierrors.IsNotFound(err) {
			svc.Status.Phase = wellknown.PhasePending
			kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
				Type: condReplicas, Status: metav1.ConditionFalse, Reason: "InstanceTypeNotFound",
				Message: "instance type " + svc.Spec.InstanceType + " does not exist", ObservedGeneration: svc.Generation,
			})
			return ctrl.Result{RequeueAfter: requeueInfer}, r.writeStatus(ctx, &svc, base)
		}
		return ctrl.Result{}, fmt.Errorf("get instancetype: %w", err)
	}

	var (
		poolObj  *workspacev1alpha1.ResourcePool
		poolSpec *workspacev1alpha1.ResourcePoolSpec
	)
	if svc.Spec.ResourcePool != "" {
		var pool workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, client.ObjectKey{Name: svc.Spec.ResourcePool}, &pool); err != nil {
			if apierrors.IsNotFound(err) {
				svc.Status.Phase = wellknown.PhasePending
				kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
					Type: condReplicas, Status: metav1.ConditionFalse, Reason: "ResourcePoolNotFound",
					Message: "resource pool " + svc.Spec.ResourcePool + " does not exist", ObservedGeneration: svc.Generation,
				})
				return ctrl.Result{RequeueAfter: requeueInfer}, r.writeStatus(ctx, &svc, base)
			}
			return ctrl.Result{}, fmt.Errorf("get resourcepool: %w", err)
		}
		if vErr := kubeutil.ValidatePoolAccessWithOptions(wsPtr, &pool, wellknown.WorkloadInfer, svc.Spec.AllowPreemptible); vErr != nil {
			svc.Status.Phase = wellknown.PhasePending
			kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
				Type: condReplicas, Status: metav1.ConditionFalse, Reason: "ResourcePoolDenied",
				Message: vErr.Error(), ObservedGeneration: svc.Generation,
			})
			return ctrl.Result{RequeueAfter: requeueInfer}, r.writeStatus(ctx, &svc, base)
		}
		poolObj = &pool
		poolSpec = kubeutil.EffectivePoolSpec(&pool)
	}

	effectiveQueue := r.resolveEffectiveQueue(ctx, ns, svc.Spec.Queue, svc.Spec.AllowPreemptible, strings.TrimSpace(svc.Spec.ResourcePool) == "")
	if qErr := kubeutil.ValidateQueueAdmission(wellknown.WorkloadInfer, effectiveQueue, svc.Spec.AllowPreemptible); qErr != nil {
		svc.Status.Phase = wellknown.PhasePending
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condReplicas, Status: metav1.ConditionFalse, Reason: "QueueDenied",
			Message: qErr.Error(), ObservedGeneration: svc.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueInfer}, r.writeStatus(ctx, &svc, base)
	}

	resolvedModelVersion, err := r.resolveModelVersion(ctx, &svc, ns)
	if err != nil {
		return ctrl.Result{}, err
	}

	sharedVolumes, objectMounts, volErr := r.resolveVolumes(ctx, &svc)
	if volErr != nil {
		switch {
		case errors.Is(volErr, inferpack.ErrObjectMountNotFound):
			svc.Status.Phase = wellknown.PhasePending
			kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
				Type: condReplicas, Status: metav1.ConditionFalse, Reason: "ObjectMountPending",
				Message: volErr.Error(), ObservedGeneration: svc.Generation,
			})
			return ctrl.Result{RequeueAfter: requeueInfer}, r.writeStatus(ctx, &svc, base)
		case errors.Is(volErr, inferpack.ErrUnsupportedVolumeKind),
			strings.Contains(volErr.Error(), "unsupported"),
			strings.Contains(volErr.Error(), "not allowed"),
			strings.Contains(volErr.Error(), "mountPath"),
			strings.Contains(volErr.Error(), "extraArgs"),
			strings.Contains(volErr.Error(), "must specify"),
			strings.Contains(volErr.Error(), "subPath"):
			svc.Status.Phase = wellknown.PhaseFailed
			kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
				Type: condReplicas, Status: metav1.ConditionFalse, Reason: "InvalidVolume",
				Message: volErr.Error(), ObservedGeneration: svc.Generation,
			})
			return ctrl.Result{}, r.writeStatus(ctx, &svc, base)
		default:
			svc.Status.Phase = wellknown.PhasePending
			kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
				Type: condReplicas, Status: metav1.ConditionFalse, Reason: "SharedVolumePending",
				Message: volErr.Error(), ObservedGeneration: svc.Generation,
			})
			return ctrl.Result{RequeueAfter: requeueInfer}, r.writeStatus(ctx, &svc, base)
		}
	}

	wsSuspended := wsPtr != nil && wsPtr.Spec.Suspend
	tidalScaledDown := poolObj != nil && !kubeutil.IsPoolAcceptingNewWorkloads(poolObj)
	switch {
	case wsSuspended:
		if kubeutil.ApplyAnnotation(&svc, wellknown.AnnotationDiagnosisCode, wellknown.DiagWorkspaceSuspended) {
			if err := r.Patch(ctx, &svc, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("mark inferservice workspace-suspended: %w", err)
			}
			base = svc.DeepCopy()
		}
	case tidalScaledDown:
		if kubeutil.ApplyAnnotation(&svc, wellknown.AnnotationDiagnosisCode, wellknown.DiagTidalReclaimed) {
			if err := r.Patch(ctx, &svc, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("mark inferservice tidal-reclaimed: %w", err)
			}
			base = svc.DeepCopy()
		}
	case svc.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagWorkspaceSuspended ||
		svc.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagTidalReclaimed:
		if kubeutil.RemoveAnnotation(&svc, wellknown.AnnotationDiagnosisCode) {
			if err := r.Patch(ctx, &svc, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("clear inferservice suspension diagnosis annotation: %w", err)
			}
			base = svc.DeepCopy()
		}
	}

	autoscalerBackend, err := r.ensureAutoscaler(ctx, &svc)
	if err != nil {
		return ctrl.Result{}, err
	}
	svc.Status.AutoscalerBackend = autoscalerBackend

	scaledDown := wsSuspended || tidalScaledDown
	if !scaledDown && (autoscalerBackend != inferpack.AutoscalerBackendKEDA || svc.Spec.Schedule == nil) {
		scaledDown = inferpack.ShouldScaleDown(svc.Spec.Schedule, time.Now())
	}
	desired := inferpack.Replicas(&svc, scaledDown)
	targetRevision := inferpack.PodRevisionHashWithQueue(&svc, effectiveQueue, poolSpec, &it.Spec, sharedVolumes, objectMounts, resolvedModelVersion)

	if err := r.syncRevisions(ctx, &svc, targetRevision, resolvedModelVersion); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.ensureLLMRouting(ctx, &svc); err != nil {
		return ctrl.Result{}, err
	}

	var (
		rolling      bool
		lwsManaged   bool
		disaggStatus *disaggRolloutResult
	)
	baseOpts := &inferpack.PodBuildOptions{
		Pool:                 poolSpec,
		InstanceType:         &it.Spec,
		SharedVolumes:        sharedVolumes,
		ObjectMounts:         objectMounts,
		ResolvedModelVersion: resolvedModelVersion,
		EffectiveQueue:       effectiveQueue,
	}

	svc.Status.Selector = fmt.Sprintf("%s=%s,%s=%s", wellknown.LabelInferService, svc.Name, wellknown.LabelWorkloadKind, wellknown.WorkloadInfer)
	svc.Status.ResolvedModelVersion = resolvedModelVersion
	svc.Status.URL = inferpack.ServiceURL(&svc)
	svc.Status.ScaledDown = scaledDown

	switch {
	case inferpack.DisaggregatedMode(&svc):
		if err := r.cleanupNonDisaggWorkload(ctx, &svc, ns); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.deleteCanaryDualServices(ctx, &svc, ns); err != nil {
			return ctrl.Result{}, err
		}
		disaggStatus, err = r.reconcileDisaggregated(ctx, &svc, wsPtr, poolSpec, &it.Spec, sharedVolumes, objectMounts, resolvedModelVersion, ns, scaledDown, targetRevision, effectiveQueue)
		if err != nil {
			return ctrl.Result{}, err
		}
		rolling = disaggStatus.rolling
		decLWS := disaggStatus.decodeLWS
		if err := r.ensureEndpoint(ctx, &svc, ns, decLWS); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.ensurePrefillService(ctx, &svc, ns, disaggStatus.prefillLWS); err != nil {
			return ctrl.Result{}, err
		}
		lwsManaged = decLWS
		svc.Status.TotalReplicas = disaggStatus.decodeTotal
		svc.Status.ReadyReplicas = disaggStatus.decodeReady
		svc.Status.UpdatedReplicas = disaggStatus.decodeUpdated
		svc.Status.PrefillReadyReplicas = disaggStatus.prefillReady
		svc.Status.DecodeReadyReplicas = disaggStatus.decodeReady
		svc.Status.CurrentRevision = targetRevision
		svc.Status.TargetRevision = targetRevision
		svc.Status.RolloutState = inferpack.RolloutStateIdle
		svc.Status.StableService = ""
		svc.Status.CanaryService = ""
		svc.Status.CanaryReplicas = 0
		svc.Status.CanaryReadyReplicas = 0
		svc.Status.CanaryTrafficPercent = 0

	default:
		if err := r.cleanupDisaggWorkload(ctx, &svc, ns); err != nil {
			return ctrl.Result{}, err
		}
		lwsManaged, err = r.ensureLWS(ctx, &svc, baseOpts, scaledDown, targetRevision)
		if err != nil {
			return ctrl.Result{}, err
		}
		if err := r.ensureEndpoint(ctx, &svc, ns, lwsManaged); err != nil {
			return ctrl.Result{}, err
		}

		if lwsManaged {
			// Delete any orphaned standalone pods from an earlier non-distributed revision.
			if _, err := r.scale(ctx, &svc, baseOpts, ns, 0, targetRevision, "stable"); err != nil {
				return ctrl.Result{}, err
			}
			if err := r.deleteCanaryDualServices(ctx, &svc, ns); err != nil {
				return ctrl.Result{}, err
			}
			total, ready, updated, isoCount, cErr := r.countReplicas(ctx, &svc, ns, targetRevision, true)
			if cErr != nil {
				return ctrl.Result{}, cErr
			}
			svc.Status.TotalReplicas = total
			svc.Status.ReadyReplicas = ready
			svc.Status.UpdatedReplicas = updated
			svc.Status.IsolatedReplicas = isoCount
			svc.Status.CurrentRevision = targetRevision
			svc.Status.TargetRevision = targetRevision
			if svc.Spec.Paused {
				svc.Status.RolloutState = inferpack.RolloutStatePaused
			} else {
				svc.Status.RolloutState = inferpack.RolloutStateIdle
			}
			svc.Status.StableService = ""
			svc.Status.CanaryService = ""
			svc.Status.CanaryReplicas = 0
			svc.Status.CanaryReadyReplicas = 0
			svc.Status.CanaryTrafficPercent = 0
		} else {
			rolling, base, err = r.reconcileStandaloneRollout(ctx, &svc, base, baseOpts, ns, desired, targetRevision)
			if err != nil {
				return ctrl.Result{}, err
			}
		}
	}

	isolatedCount, updatedBase, err := r.reconcileIsolation(ctx, &svc, base, ns, lwsManaged)
	if err != nil {
		return ctrl.Result{}, err
	}
	base = updatedBase

	// Re-count in case isolation labels changed Ready counts on standalone/LWS pods.
	if inferpack.DisaggregatedMode(&svc) && disaggStatus != nil {
		dCounts, cErr := r.countDisaggregated(ctx, &svc, ns, targetRevision)
		if cErr != nil {
			return ctrl.Result{}, cErr
		}
		svc.Status.PrefillReadyReplicas = dCounts.prefillReady
		svc.Status.DecodeReadyReplicas = dCounts.decodeReady
		svc.Status.TotalReplicas = dCounts.decodeTotal
		svc.Status.ReadyReplicas = dCounts.decodeReady
		svc.Status.UpdatedReplicas = dCounts.decodeUpdated
		svc.Status.IsolatedReplicas = dCounts.isolated
		svc.Status.Phase = disaggPhase(disaggStatus.prefillDesired, dCounts.prefillReady, disaggStatus.decodeDesired, dCounts.decodeReady, dCounts.decodeTotal)
	} else {
		revForCount := svc.Status.CurrentRevision
		if revForCount == "" {
			revForCount = targetRevision
		}
		total, ready, updated, cIso, cErr := r.countReplicas(ctx, &svc, ns, revForCount, lwsManaged)
		if cErr != nil {
			return ctrl.Result{}, cErr
		}
		if isolatedCount > cIso {
			cIso = isolatedCount
		}
		svc.Status.TotalReplicas = total
		svc.Status.ReadyReplicas = ready
		svc.Status.UpdatedReplicas = updated
		svc.Status.IsolatedReplicas = cIso
		svc.Status.Phase = inferpack.Phase(desired, ready, total)
	}

	if wsSuspended {
		svc.Status.Phase = wellknown.PhasePaused
	}

	if inferpack.DisaggregatedMode(&svc) && disaggStatus != nil {
		ok := disaggStatus.decodeDesired > 0 && svc.Status.DecodeReadyReplicas == disaggStatus.decodeDesired &&
			(disaggStatus.prefillDesired == 0 || svc.Status.PrefillReadyReplicas > 0)
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condReplicas, Status: boolCond(ok),
			Reason: "Observed",
			Message: fmt.Sprintf("decode %d/%d, prefill %d/%d ready",
				svc.Status.DecodeReadyReplicas, disaggStatus.decodeDesired,
				svc.Status.PrefillReadyReplicas, disaggStatus.prefillDesired),
			ObservedGeneration: svc.Generation,
		})
	} else {
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condReplicas, Status: boolCond(desired > 0 && svc.Status.ReadyReplicas == desired),
			Reason: "Observed", Message: fmt.Sprintf("%d/%d replicas ready", svc.Status.ReadyReplicas, desired),
			ObservedGeneration: svc.Generation,
		})
	}

	kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
		Type: condEndpoint, Status: metav1.ConditionTrue, Reason: "Ready",
		Message: inferpack.ServiceURL(&svc), ObservedGeneration: svc.Generation,
	})

	if svc.Spec.Rollout != nil && svc.Spec.Rollout.Strategy == "Canary" {
		var canaryOK bool
		var canaryReason, canaryMsg string
		switch svc.Status.RolloutState {
		case inferpack.RolloutStateCanary:
			canaryOK = svc.Status.CanaryReplicas > 0 && svc.Status.CanaryReadyReplicas >= svc.Status.CanaryReplicas
			if canaryOK {
				canaryReason = "CanaryHealthy"
				canaryMsg = fmt.Sprintf("%d/%d canary replicas healthy", svc.Status.CanaryReadyReplicas, svc.Status.CanaryReplicas)
			} else {
				canaryReason = "CanaryPending"
				canaryMsg = fmt.Sprintf("%d/%d canary replicas ready", svc.Status.CanaryReadyReplicas, svc.Status.CanaryReplicas)
			}
		default:
			canaryOK = desired > 0 && svc.Status.ReadyReplicas == desired && svc.Status.UpdatedReplicas == desired
			canaryReason = "CanaryPending"
			canaryMsg = fmt.Sprintf("%d/%d replicas ready (%d updated)", svc.Status.ReadyReplicas, desired, svc.Status.UpdatedReplicas)
			if canaryOK {
				canaryReason = "CanaryHealthy"
				canaryMsg = fmt.Sprintf("%d/%d canary replicas healthy", svc.Status.ReadyReplicas, desired)
			}
		}
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condCanary, Status: boolCond(canaryOK),
			Reason: canaryReason, Message: canaryMsg, ObservedGeneration: svc.Generation,
		})
	}

	if err := r.writeStatus(ctx, &svc, base); err != nil {
		return ctrl.Result{}, err
	}
	if rolling {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}
	return ctrl.Result{RequeueAfter: requeueInfer}, nil
}

func (r *InferServiceReconciler) handleRollback(ctx context.Context, svc, base *inferv1alpha1.InferService) (handled bool, res ctrl.Result, err error) {
	if svc.Annotations == nil {
		return false, ctrl.Result{}, nil
	}
	target := strings.TrimSpace(svc.Annotations[wellknown.AnnotationInferRollbackTo])
	if target == "" {
		return false, ctrl.Result{}, nil
	}

	revs, err := r.listOwnedRevisions(ctx, svc)
	if err != nil {
		return true, ctrl.Result{}, err
	}
	sortRevisionsDescending(revs)

	var chosen *appsv1.ControllerRevision
	if target == "previous" {
		currentSnap := inferpack.SnapshotFromSpec(svc)
		for i := range revs {
			revHash := revs[i].Labels[wellknown.LabelInferRevision]
			if svc.Status.TargetRevision != "" && revHash == svc.Status.TargetRevision {
				continue
			}
			if snap, snapErr := inferpack.ParseRevisionSnapshot(&revs[i]); snapErr == nil && apiequality.Semantic.DeepEqual(currentSnap, *snap) {
				continue
			}
			chosen = &revs[i]
			break
		}
		if chosen == nil {
			for i := range revs {
				revHash := revs[i].Labels[wellknown.LabelInferRevision]
				if svc.Status.CurrentRevision != "" && revHash == svc.Status.CurrentRevision {
					continue
				}
				chosen = &revs[i]
				break
			}
		}
		if chosen == nil && len(revs) > 1 {
			chosen = &revs[1]
		}
	} else {
		for i := range revs {
			revHash := revs[i].Labels[wellknown.LabelInferRevision]
			if revHash == target || revs[i].Name == target || strconv.FormatInt(revs[i].Revision, 10) == target {
				chosen = &revs[i]
				break
			}
		}
	}

	delete(svc.Annotations, wellknown.AnnotationInferRollbackTo)
	delete(svc.Annotations, wellknown.AnnotationInferPromoteRevision)
	if chosen == nil {
		if err := r.Patch(ctx, svc, client.MergeFrom(base)); err != nil {
			return true, ctrl.Result{}, fmt.Errorf("clear invalid rollback annotation: %w", err)
		}
		base = svc.DeepCopy()
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condRollout, Status: metav1.ConditionFalse, Reason: "RevisionNotFound",
			Message: fmt.Sprintf("rollback target %q not found in ControllerRevisions", target), ObservedGeneration: svc.Generation,
		})
		return true, ctrl.Result{}, r.writeStatus(ctx, svc, base)
	}

	snap, err := inferpack.ParseRevisionSnapshot(chosen)
	if err != nil {
		return true, ctrl.Result{}, err
	}
	inferpack.ApplyRevisionSnapshot(svc, snap)
	svc.Spec.Paused = false
	if err := r.Patch(ctx, svc, client.MergeFrom(base)); err != nil {
		return true, ctrl.Result{}, fmt.Errorf("apply rollback snapshot: %w", err)
	}
	return true, ctrl.Result{RequeueAfter: time.Millisecond}, nil
}

func (r *InferServiceReconciler) syncRevisions(ctx context.Context, svc *inferv1alpha1.InferService, targetRevision, resolvedModelVersion string) error {
	revs, err := r.listOwnedRevisions(ctx, svc)
	if err != nil {
		return err
	}
	var maxNum int64
	var foundCurrent bool
	for i := range revs {
		if revs[i].Revision > maxNum {
			maxNum = revs[i].Revision
		}
		if revs[i].Labels[wellknown.LabelInferRevision] == targetRevision {
			foundCurrent = true
		}
	}
	if !foundCurrent {
		snapSvc := svc.DeepCopy()
		if snapSvc.Spec.ModelVersion == "" && resolvedModelVersion != "" {
			snapSvc.Spec.ModelVersion = resolvedModelVersion
		}
		rev, err := inferpack.BuildControllerRevision(snapSvc, targetRevision, maxNum+1)
		if err != nil {
			return err
		}
		if err := controllerutil.SetControllerReference(svc, rev, r.Scheme()); err != nil {
			return fmt.Errorf("own controllerrevision: %w", err)
		}
		if err := r.Create(ctx, rev); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create controllerrevision: %w", err)
		}
		revs = append(revs, *rev)
	}

	limit := int(inferpack.RevisionHistoryLimit(svc))
	if len(revs) > limit {
		// Sort oldest first so we prune the oldest entries not in active use.
		slices.SortFunc(revs, func(a, b appsv1.ControllerRevision) int {
			if a.Revision != b.Revision {
				if a.Revision < b.Revision {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Name, b.Name)
		})
		excess := len(revs) - limit
		var kept []appsv1.ControllerRevision
		for i := range revs {
			h := revs[i].Labels[wellknown.LabelInferRevision]
			if excess > 0 && h != targetRevision && h != svc.Status.CurrentRevision {
				if err := kubeutil.DeleteIfExists(ctx, r.Client, &revs[i]); err != nil {
					return fmt.Errorf("prune controllerrevision %s: %w", revs[i].Name, err)
				}
				excess--
				continue
			}
			kept = append(kept, revs[i])
		}
		revs = kept
	}

	svc.Status.Revisions = inferpack.RevisionSummaries(revs, limit)
	return nil
}

func (r *InferServiceReconciler) listOwnedRevisions(ctx context.Context, svc *inferv1alpha1.InferService) ([]appsv1.ControllerRevision, error) {
	var list appsv1.ControllerRevisionList
	if err := r.List(ctx, &list, client.InNamespace(svc.Namespace), client.MatchingLabels{
		wellknown.LabelInferService: svc.Name,
	}); err != nil {
		return nil, fmt.Errorf("list controllerrevisions: %w", err)
	}
	out := make([]appsv1.ControllerRevision, 0, len(list.Items))
	for i := range list.Items {
		if metav1.IsControlledBy(&list.Items[i], svc) {
			out = append(out, list.Items[i])
		}
	}
	return out, nil
}

func (r *InferServiceReconciler) resolveModelVersion(ctx context.Context, svc *inferv1alpha1.InferService, ns string) (string, error) {
	if mv := strings.TrimSpace(svc.Spec.ModelVersion); mv != "" {
		return mv, nil
	}
	modelName := strings.TrimSpace(svc.Spec.Model)
	if modelName == "" {
		return "", nil
	}
	var m catalogv1alpha1.Model
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: modelName}, &m)
	if err == nil {
		return strings.TrimSpace(m.Status.LatestVersion), nil
	}
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		return "", nil
	}
	return "", fmt.Errorf("get model %s: %w", modelName, err)
}

func (r *InferServiceReconciler) resolveVolumes(ctx context.Context, svc *inferv1alpha1.InferService) (
	map[string]*storagev1alpha1.SharedVolume,
	[]inferpack.ResolvedObjectMount,
	error,
) {
	sharedOut := make(map[string]*storagev1alpha1.SharedVolume)
	objOut := make(map[string]*storagev1alpha1.ObjectMount)

	for _, v := range svc.Spec.Volumes {
		switch v.Kind {
		case "sharedVolume":
			if _, ok := sharedOut[v.Name]; ok {
				continue
			}
			sv, err := kubeutil.ResolveSharedVolume(ctx, r.Client, v.Name, svc.Spec.Workspace)
			if err != nil {
				return nil, nil, err
			}
			sharedOut[v.Name] = sv
		case "objectMount":
			if _, ok := objOut[v.Name]; ok {
				continue
			}
			var om storagev1alpha1.ObjectMount
			if err := r.Get(ctx, client.ObjectKey{Namespace: svc.Namespace, Name: v.Name}, &om); err != nil {
				if !apierrors.IsNotFound(err) {
					return nil, nil, fmt.Errorf("get objectMount %s: %w", v.Name, err)
				}
				continue
			}
			objOut[v.Name] = &om
		}
	}

	resolvedMounts, err := inferpack.ValidateObjectMounts(svc, objOut)
	if err != nil {
		return nil, nil, err
	}
	return sharedOut, resolvedMounts, nil
}

func (r *InferServiceReconciler) ensureAutoscaler(ctx context.Context, svc *inferv1alpha1.InferService) (string, error) {
	if svc.Spec.Autoscaling == nil {
		if err := r.deleteHPAIfExists(ctx, svc); err != nil {
			return "", err
		}
		if err := r.deleteKEDAIfExists(ctx, svc); err != nil {
			return "", err
		}
		kubeutil.RemoveCondition(&svc.Status.Conditions, condAutoscaler)
		return "", nil
	}

	kedaInstalled := r.crdInstalled(inferpack.KEDAScaledObjectGVK)
	backend, reason := inferpack.ResolveAutoscalerBackend(svc, kedaInstalled)
	switch backend {
	case inferpack.AutoscalerBackendKEDA:
		if err := r.deleteHPAIfExists(ctx, svc); err != nil {
			return "", err
		}
		so := inferpack.BuildKEDAScaledObject(svc)
		if err := controllerutil.SetControllerReference(svc, so, r.Scheme()); err != nil {
			return "", fmt.Errorf("own scaledobject: %w", err)
		}
		if err := applyUnstructuredSpec(ctx, r.Client, so); err != nil {
			return "", err
		}
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condAutoscaler, Status: metav1.ConditionTrue, Reason: "KEDAScaledObjectReady",
			Message:            fmt.Sprintf("KEDA ScaledObject/%s targeting %s", so.GetName(), svc.Spec.Autoscaling.Metric),
			ObservedGeneration: svc.Generation,
		})
	case inferpack.AutoscalerBackendHPA:
		if err := r.deleteKEDAIfExists(ctx, svc); err != nil {
			return "", err
		}
		hpa := inferpack.BuildHPA(svc)
		if hpa != nil {
			if err := controllerutil.SetControllerReference(svc, hpa, r.Scheme()); err != nil {
				return "", fmt.Errorf("own hpa: %w", err)
			}
			if err := r.applyHPA(ctx, hpa); err != nil {
				return "", err
			}
			kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
				Type: condAutoscaler, Status: metav1.ConditionTrue, Reason: "HPAReady",
				Message:            fmt.Sprintf("HPA/%s targeting %s", hpa.Name, svc.Spec.Autoscaling.Metric),
				ObservedGeneration: svc.Generation,
			})
		}
	default:
		if err := r.deleteHPAIfExists(ctx, svc); err != nil {
			return "", err
		}
		if err := r.deleteKEDAIfExists(ctx, svc); err != nil {
			return "", err
		}
		msg := "KEDA ScaledObject CRD is not installed for metric " + svc.Spec.Autoscaling.Metric
		if reason == "HPAMetricRequiresKEDA" {
			msg = fmt.Sprintf("HPA backend only supports cpu/memory metrics; %q requires KEDA", svc.Spec.Autoscaling.Metric)
		}
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condAutoscaler, Status: metav1.ConditionFalse, Reason: reason,
			Message: msg, ObservedGeneration: svc.Generation,
		})
	}
	return backend, nil
}

func (r *InferServiceReconciler) applyHPA(ctx context.Context, want *autoscalingv2.HorizontalPodAutoscaler) error {
	var cur autoscalingv2.HorizontalPodAutoscaler
	err := r.Get(ctx, client.ObjectKeyFromObject(want), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create hpa: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get hpa: %w", err)
	}
	if apiequality.Semantic.DeepEqual(cur.Spec, want.Spec) && maps.Equal(cur.Labels, want.Labels) {
		return nil
	}
	cur.Spec = want.Spec
	cur.Labels = want.Labels
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update hpa: %w", err)
	}
	return nil
}

func (r *InferServiceReconciler) deleteHPAIfExists(ctx context.Context, svc *inferv1alpha1.InferService) error {
	var cur autoscalingv2.HorizontalPodAutoscaler
	err := r.Get(ctx, client.ObjectKey{Namespace: svc.Namespace, Name: svc.Name}, &cur)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !metav1.IsControlledBy(&cur, svc) {
		return nil
	}
	return kubeutil.DeleteIfExists(ctx, r.Client, &cur)
}

func (r *InferServiceReconciler) deleteKEDAIfExists(ctx context.Context, svc *inferv1alpha1.InferService) error {
	if !r.crdInstalled(inferpack.KEDAScaledObjectGVK) {
		return nil
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(inferpack.KEDAScaledObjectGVK)
	obj.SetNamespace(svc.Namespace)
	obj.SetName(svc.Name)
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(inferpack.KEDAScaledObjectGVK)
	if err := r.Get(ctx, client.ObjectKeyFromObject(obj), &cur); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil
		}
		return err
	}
	if !metav1.IsControlledBy(&cur, svc) {
		return nil
	}
	return kubeutil.DeleteIfExists(ctx, r.Client, &cur)
}

func (r *InferServiceReconciler) detectInferencePoolGVK() (schema.GroupVersionKind, bool) {
	if r.crdInstalled(inferpack.InferencePoolV1GVK) {
		return inferpack.InferencePoolV1GVK, true
	}
	if r.crdInstalled(inferpack.InferencePoolV1Alpha2GVK) {
		return inferpack.InferencePoolV1Alpha2GVK, true
	}
	return schema.GroupVersionKind{}, false
}

func (r *InferServiceReconciler) ensureLLMRouting(ctx context.Context, svc *inferv1alpha1.InferService) error {
	if !inferpack.LLMRoutingEnabled(svc) {
		svc.Status.InferencePoolName = ""
		svc.Status.EPPServiceName = ""
		kubeutil.RemoveCondition(&svc.Status.Conditions, condLLMRouting)
		return r.cleanupLLMRouting(ctx, svc)
	}

	poolGVK, installed := r.detectInferencePoolGVK()
	if !installed {
		svc.Status.InferencePoolName = ""
		svc.Status.EPPServiceName = ""
		if err := r.cleanupLLMRouting(ctx, svc); err != nil {
			return err
		}
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condLLMRouting, Status: metav1.ConditionFalse, Reason: "InferenceExtensionNotInstalled",
			Message:            "Gateway API Inference Extension InferencePool CRD is absent; serving continues on standard Service",
			ObservedGeneration: svc.Generation,
		})
		return nil
	}

	eppDep := inferpack.BuildEPPDeployment(svc)
	if err := controllerutil.SetControllerReference(svc, eppDep, r.Scheme()); err != nil {
		return fmt.Errorf("own epp deployment: %w", err)
	}
	if err := r.applyDeployment(ctx, eppDep); err != nil {
		return err
	}

	eppSvc := inferpack.BuildEPPService(svc)
	if err := controllerutil.SetControllerReference(svc, eppSvc, r.Scheme()); err != nil {
		return fmt.Errorf("own epp service: %w", err)
	}
	if err := r.applyCoreService(ctx, eppSvc); err != nil {
		return err
	}

	pool := inferpack.BuildInferencePool(svc, poolGVK)
	if err := controllerutil.SetControllerReference(svc, pool, r.Scheme()); err != nil {
		return fmt.Errorf("own inferencepool: %w", err)
	}
	if err := applyUnstructuredSpec(ctx, r.Client, pool); err != nil {
		return err
	}

	svc.Status.InferencePoolName = pool.GetName()
	svc.Status.EPPServiceName = eppSvc.Name
	kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
		Type: condLLMRouting, Status: metav1.ConditionTrue, Reason: "InferencePoolReady",
		Message:            fmt.Sprintf("InferencePool/%s backed by EPP Service/%s", pool.GetName(), eppSvc.Name),
		ObservedGeneration: svc.Generation,
	})
	return nil
}

func (r *InferServiceReconciler) cleanupLLMRouting(ctx context.Context, svc *inferv1alpha1.InferService) error {
	eppName := inferpack.EPPName(svc)
	var dep appsv1.Deployment
	if err := r.Get(ctx, client.ObjectKey{Namespace: svc.Namespace, Name: eppName}, &dep); err == nil && metav1.IsControlledBy(&dep, svc) {
		if err := kubeutil.DeleteIfExists(ctx, r.Client, &dep); err != nil {
			return err
		}
	}
	var eppSvc corev1.Service
	if err := r.Get(ctx, client.ObjectKey{Namespace: svc.Namespace, Name: eppName}, &eppSvc); err == nil && metav1.IsControlledBy(&eppSvc, svc) {
		if err := kubeutil.DeleteIfExists(ctx, r.Client, &eppSvc); err != nil {
			return err
		}
	}
	for _, gvk := range []schema.GroupVersionKind{inferpack.InferencePoolV1GVK, inferpack.InferencePoolV1Alpha2GVK} {
		if !r.crdInstalled(gvk) {
			continue
		}
		var pool unstructured.Unstructured
		pool.SetGroupVersionKind(gvk)
		if err := r.Get(ctx, client.ObjectKey{Namespace: svc.Namespace, Name: inferpack.InferencePoolName(svc)}, &pool); err == nil && metav1.IsControlledBy(&pool, svc) {
			if err := kubeutil.DeleteIfExists(ctx, r.Client, &pool); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *InferServiceReconciler) applyDeployment(ctx context.Context, want *appsv1.Deployment) error {
	var cur appsv1.Deployment
	err := r.Get(ctx, client.ObjectKeyFromObject(want), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create deployment: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get deployment: %w", err)
	}
	if apiequality.Semantic.DeepEqual(cur.Spec, want.Spec) && maps.Equal(cur.Labels, want.Labels) {
		return nil
	}
	cur.Spec = want.Spec
	cur.Labels = want.Labels
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update deployment: %w", err)
	}
	return nil
}

func (r *InferServiceReconciler) applyCoreService(ctx context.Context, desired *corev1.Service) error {
	var cur corev1.Service
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create service %s: %w", desired.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get service %s: %w", desired.Name, err)
	}
	if !maps.Equal(cur.Spec.Selector, desired.Spec.Selector) || !servicePortsEqual(cur.Spec.Ports, desired.Spec.Ports) {
		cur.Spec.Selector = desired.Spec.Selector
		cur.Spec.Ports = desired.Spec.Ports
		if err := r.Update(ctx, &cur); err != nil {
			return fmt.Errorf("update service %s: %w", desired.Name, err)
		}
	}
	return nil
}

// ensureEndpoint creates or updates the serving service selector and ports.
func (r *InferServiceReconciler) ensureEndpoint(ctx context.Context, svc *inferv1alpha1.InferService, ns string, lwsManaged bool) error {
	desired := inferpack.ServiceFor(svc, lwsManaged)
	desired.Namespace = ns
	if err := controllerutil.SetControllerReference(svc, desired, r.Scheme()); err != nil {
		return fmt.Errorf("own service: %w", err)
	}
	return r.applyCoreService(ctx, desired)
}

// ensurePrefillService creates or updates the headless prefill discovery service
// in disaggregated P/D serving mode.
func (r *InferServiceReconciler) ensurePrefillService(ctx context.Context, svc *inferv1alpha1.InferService, ns string, lwsManaged bool) error {
	desired := inferpack.PrefillServiceFor(svc, lwsManaged)
	desired.Namespace = ns
	if err := controllerutil.SetControllerReference(svc, desired, r.Scheme()); err != nil {
		return fmt.Errorf("own prefill service: %w", err)
	}
	return r.applyCoreService(ctx, desired)
}

func (r *InferServiceReconciler) ensureCanaryDualServices(ctx context.Context, svc *inferv1alpha1.InferService, ns string) error {
	stableSvc := inferpack.StableServiceFor(svc, false)
	stableSvc.Namespace = ns
	if err := controllerutil.SetControllerReference(svc, stableSvc, r.Scheme()); err != nil {
		return fmt.Errorf("own stable service: %w", err)
	}
	if err := r.applyCoreService(ctx, stableSvc); err != nil {
		return err
	}
	canarySvc := inferpack.CanaryServiceFor(svc, false)
	canarySvc.Namespace = ns
	if err := controllerutil.SetControllerReference(svc, canarySvc, r.Scheme()); err != nil {
		return fmt.Errorf("own canary service: %w", err)
	}
	return r.applyCoreService(ctx, canarySvc)
}

func (r *InferServiceReconciler) deleteOwnedServiceIfExists(ctx context.Context, svc *inferv1alpha1.InferService, ns, name string) error {
	var cur corev1.Service
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &cur)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if metav1.IsControlledBy(&cur, svc) {
		return kubeutil.DeleteIfExists(ctx, r.Client, &cur)
	}
	return nil
}

func (r *InferServiceReconciler) deleteCanaryDualServices(ctx context.Context, svc *inferv1alpha1.InferService, ns string) error {
	for _, name := range []string{inferpack.StableServiceName(svc), inferpack.CanaryServiceName(svc)} {
		if err := r.deleteOwnedServiceIfExists(ctx, svc, ns, name); err != nil {
			return err
		}
	}
	return nil
}

// ensureLWS creates the LeaderWorkerSet for distributed serving when LWS is
// installed, and keeps its replica count and pod template in step unless paused.
func (r *InferServiceReconciler) ensureLWS(ctx context.Context, svc *inferv1alpha1.InferService, opts *inferpack.PodBuildOptions, scaledDown bool, revision string) (bool, error) {
	runOpts := *opts
	runOpts.Revision = revision
	desired := inferpack.LeaderWorkerSetWithOptions(svc, &runOpts, scaledDown)
	if desired == nil {
		if r.lwsInstalled() {
			stale := &unstructured.Unstructured{}
			stale.SetGroupVersionKind(inferpack.LeaderWorkerSetGVK)
			stale.SetName(svc.Name)
			stale.SetNamespace(svc.Namespace)
			if err := r.Get(ctx, client.ObjectKeyFromObject(stale), stale); err == nil && metav1.IsControlledBy(stale, svc) {
				if err := kubeutil.DeleteIfExists(ctx, r.Client, stale); err != nil {
					return false, fmt.Errorf("delete stale leaderworkerset: %w", err)
				}
			}
		}
		return false, nil
	}
	if !r.lwsInstalled() {
		return false, nil
	}
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(desired.GroupVersionKind())
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(svc, desired, r.Scheme()); err != nil {
			return false, fmt.Errorf("own leaderworkerset: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return false, fmt.Errorf("create leaderworkerset: %w", err)
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("get leaderworkerset: %w", err)
	}
	wantReplicas, _, _ := unstructured.NestedInt64(desired.Object, "spec", "replicas")
	curReplicas, _, _ := unstructured.NestedInt64(cur.Object, "spec", "replicas")
	curHash := ""
	if anns := cur.GetAnnotations(); anns != nil {
		curHash = anns[wellknown.AnnotationPodSpecHash]
	}
	if curReplicas == wantReplicas && (curHash == revision || svc.Spec.Paused) {
		return true, nil
	}
	if err := unstructured.SetNestedField(cur.Object, wantReplicas, "spec", "replicas"); err != nil {
		return false, fmt.Errorf("set lws replicas: %w", err)
	}
	if wantRollout, found, _ := unstructured.NestedMap(desired.Object, "spec", "rolloutStrategy"); found {
		if err := unstructured.SetNestedMap(cur.Object, wantRollout, "spec", "rolloutStrategy"); err != nil {
			return false, fmt.Errorf("set lws rolloutStrategy: %w", err)
		}
	}
	if curHash != revision && !svc.Spec.Paused {
		if lwt, found, _ := unstructured.NestedMap(desired.Object, "spec", "leaderWorkerTemplate"); found {
			if err := unstructured.SetNestedMap(cur.Object, lwt, "spec", "leaderWorkerTemplate"); err != nil {
				return false, fmt.Errorf("set lws template: %w", err)
			}
		}
		anns := cur.GetAnnotations()
		if anns == nil {
			anns = map[string]string{}
		}
		anns[wellknown.AnnotationPodSpecHash] = revision
		cur.SetAnnotations(anns)
	}
	if err := r.Update(ctx, &cur); err != nil {
		return false, fmt.Errorf("update leaderworkerset: %w", err)
	}
	return true, nil
}

func (r *InferServiceReconciler) reconcileStandaloneRollout(
	ctx context.Context,
	svc, base *inferv1alpha1.InferService,
	opts *inferpack.PodBuildOptions,
	ns string,
	desired int32,
	targetRevision string,
) (rolling bool, nextBase *inferv1alpha1.InferService, err error) {
	currentRev := svc.Status.CurrentRevision
	strategy := "RollingUpdate"
	if svc.Spec.Rollout != nil && svc.Spec.Rollout.Strategy != "" {
		strategy = svc.Spec.Rollout.Strategy
	}
	promoteVal := strings.TrimSpace(svc.Annotations[wellknown.AnnotationInferPromoteRevision])
	promoted := promoteVal != "" && (promoteVal == "*" || promoteVal == targetRevision)

	// Determine whether active Canary staging should run.
	// When no healthy pod at currentRev exists yet (e.g., initial creation or broken old pods),
	// converge directly onto targetRevision rather than stalling in Canary.
	stableReady := int32(0)
	if currentRev != "" && currentRev != targetRevision && desired > 0 {
		stableReady, err = r.countReadyForRevision(ctx, svc, ns, currentRev, "stable")
		if err != nil {
			return false, base, err
		}
	}

	inCanary := svc.Status.RolloutState == inferpack.RolloutStateCanary
	if strategy == "Canary" && currentRev != "" && currentRev != targetRevision && desired > 0 && (stableReady > 0 || inCanary) && !promoted {
		// Hold stable pods at currentRev and bring up Canary pods at targetRevision.
		if _, err := r.scale(ctx, svc, opts, ns, desired, currentRev, "stable"); err != nil {
			return false, base, err
		}
		canaryDesired := inferpack.CanaryReplicas(svc)
		if _, err := r.scale(ctx, svc, opts, ns, canaryDesired, targetRevision, "canary"); err != nil {
			return false, base, err
		}
		if err := r.ensureCanaryDualServices(ctx, svc, ns); err != nil {
			return false, base, err
		}
		canaryReady, err := r.countReadyForRevision(ctx, svc, ns, targetRevision, "canary")
		if err != nil {
			return false, base, err
		}
		svc.Status.TargetRevision = targetRevision
		svc.Status.RolloutState = inferpack.RolloutStateCanary
		svc.Status.StableService = inferpack.StableServiceName(svc)
		svc.Status.CanaryService = inferpack.CanaryServiceName(svc)
		svc.Status.CanaryReplicas = canaryDesired
		svc.Status.CanaryReadyReplicas = canaryReady
		svc.Status.CanaryTrafficPercent = inferpack.CanaryTrafficPercent(svc)
		return canaryReady < canaryDesired, base, nil
	}

	// Clean up any canary pods and dual Services once Canary is not actively splitting.
	if _, err := r.scale(ctx, svc, opts, ns, 0, targetRevision, "canary"); err != nil {
		return false, base, err
	}
	if err := r.deleteCanaryDualServices(ctx, svc, ns); err != nil {
		return false, base, err
	}
	svc.Status.StableService = ""
	svc.Status.CanaryService = ""
	svc.Status.CanaryReplicas = 0
	svc.Status.CanaryReadyReplicas = 0
	svc.Status.CanaryTrafficPercent = 0

	// ManualBatch wave control when transitioning between revisions without full :promote.
	shouldAutoPause := false
	if strategy == "ManualBatch" && currentRev != "" && currentRev != targetRevision && desired > 0 && stableReady > 0 && !svc.Spec.Paused && !promoted {
		rolling, shouldAutoPause, err = r.scaleManualBatch(ctx, svc, opts, ns, desired, targetRevision)
		if err != nil {
			return false, base, err
		}
	} else {
		rolling, err = r.scale(ctx, svc, opts, ns, desired, targetRevision, "stable")
		if err != nil {
			return false, base, err
		}
	}

	// Check how many pods match targetRevision vs remain stale.
	updated, staleRemaining, cErr := r.countUpdatedAndStale(ctx, svc, ns, targetRevision)
	if cErr != nil {
		return false, base, cErr
	}

	if shouldAutoPause && staleRemaining > 0 && !svc.Spec.Paused {
		svc.Spec.Paused = true
		if err := r.Patch(ctx, svc, client.MergeFrom(base)); err != nil {
			return false, base, fmt.Errorf("auto-pause ManualBatch rollout: %w", err)
		}
		base = svc.DeepCopy()
	}

	completed := staleRemaining == 0 && (desired == 0 || updated == desired || stableReady == 0)
	if promoted && completed {
		if kubeutil.RemoveAnnotation(svc, wellknown.AnnotationInferPromoteRevision) {
			if err := r.Patch(ctx, svc, client.MergeFrom(base)); err != nil {
				return false, base, fmt.Errorf("clear promote annotation: %w", err)
			}
			base = svc.DeepCopy()
		}
	}

	svc.Status.TargetRevision = targetRevision
	switch {
	case completed:
		svc.Status.CurrentRevision = targetRevision
		svc.Status.RolloutState = inferpack.RolloutStateIdle
	case svc.Spec.Paused:
		svc.Status.RolloutState = inferpack.RolloutStatePaused
	default:
		svc.Status.RolloutState = inferpack.RolloutStateRolling
	}
	if currentRev == "" {
		svc.Status.CurrentRevision = targetRevision
		svc.Status.RolloutState = inferpack.RolloutStateIdle
	}
	return rolling, base, nil
}

func (r *InferServiceReconciler) scaleManualBatch(
	ctx context.Context,
	svc *inferv1alpha1.InferService,
	opts *inferpack.PodBuildOptions,
	ns string,
	desired int32,
	targetRevision string,
) (rolling, autoPause bool, err error) {
	pods, err := r.listTrackPods(ctx, svc, ns, "stable")
	if err != nil {
		return false, false, err
	}
	byName := make(map[string]*corev1.Pod, len(pods))
	var unavailable, alreadyTargetOrMissing, totalStaleReady int32
	for i := range pods {
		if !metav1.IsControlledBy(&pods[i], svc) {
			continue
		}
		byName[pods[i].Name] = &pods[i]
		if !pods[i].DeletionTimestamp.IsZero() || !kubeutil.PodReady(&pods[i]) {
			unavailable++
		}
	}

	batchSize := inferpack.ManualBatchSize(svc)
	maxUnavailable := int32(1)
	if svc.Spec.Rollout != nil && svc.Spec.Rollout.MaxUnavailable > 0 {
		maxUnavailable = svc.Spec.Rollout.MaxUnavailable
	}

	for i := int32(0); i < desired; i++ {
		buildOpts := *opts
		buildOpts.Replica = i
		buildOpts.Revision = targetRevision
		buildOpts.Track = "stable"
		pod := inferpack.PodWithOptions(svc, &buildOpts)
		cur, exists := byName[pod.Name]
		if !exists || !cur.DeletionTimestamp.IsZero() || cur.Labels[wellknown.LabelInferRevision] == targetRevision {
			alreadyTargetOrMissing++
			continue
		}
		if kubeutil.PodReady(cur) {
			totalStaleReady++
		}
	}

	// Wave budget lets at most batchSize pods replace before auto-pausing.
	remainingInBatch := batchSize - (alreadyTargetOrMissing % batchSize)
	if alreadyTargetOrMissing > 0 && alreadyTargetOrMissing%batchSize == 0 && totalStaleReady > 0 {
		// If we haven't started the next wave yet after unpause, allow a fresh batch.
		remainingInBatch = batchSize
	}

	var replacedNow int32
	for i := int32(0); i < desired; i++ {
		buildOpts := *opts
		buildOpts.Replica = i
		buildOpts.Revision = targetRevision
		buildOpts.Track = "stable"
		pod := inferpack.PodWithOptions(svc, &buildOpts)
		cur, exists := byName[pod.Name]
		if exists {
			if !cur.DeletionTimestamp.IsZero() {
				rolling = true
				continue
			}
			if cur.Labels[wellknown.LabelInferRevision] == targetRevision {
				continue
			}
			if replacedNow >= remainingInBatch {
				autoPause = true
				continue
			}
			if kubeutil.PodReady(cur) && unavailable >= maxUnavailable {
				rolling = true
				continue
			}
			if err := kubeutil.DeleteIfExists(ctx, r.Client, cur); err != nil {
				return false, false, err
			}
			if kubeutil.PodReady(cur) {
				unavailable++
			}
			replacedNow++
			rolling = true
			continue
		}
		if err := controllerutil.SetControllerReference(svc, pod, r.Scheme()); err != nil {
			return false, false, fmt.Errorf("own replica: %w", err)
		}
		if err := r.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
			return false, false, fmt.Errorf("create replica %s: %w", pod.Name, err)
		}
	}

	if replacedNow >= remainingInBatch && totalStaleReady > replacedNow {
		autoPause = true
	}
	if err := r.pruneSurplusPods(ctx, svc, pods, desired); err != nil {
		return false, false, err
	}
	return rolling, autoPause, nil
}

// scale creates missing replicas, performs bounded rolling updates respecting
// Paused and MaxUnavailable without delete/create name races, and deletes surplus replicas.
func (r *InferServiceReconciler) scale(
	ctx context.Context,
	svc *inferv1alpha1.InferService,
	opts *inferpack.PodBuildOptions,
	ns string,
	desired int32,
	revision string,
	track string,
) (bool, error) {
	pods, err := r.listTrackPods(ctx, svc, ns, track)
	if err != nil {
		return false, err
	}

	byName := make(map[string]*corev1.Pod, len(pods))
	var unavailable int32
	for i := range pods {
		if !metav1.IsControlledBy(&pods[i], svc) {
			continue
		}
		byName[pods[i].Name] = &pods[i]
		if !pods[i].DeletionTimestamp.IsZero() || !kubeutil.PodReady(&pods[i]) {
			unavailable++
		}
	}

	maxUnavailable := int32(1)
	if svc.Spec.Rollout != nil && svc.Spec.Rollout.MaxUnavailable > 0 {
		maxUnavailable = svc.Spec.Rollout.MaxUnavailable
	}
	var rolling bool

	for i := int32(0); i < desired; i++ {
		buildOpts := *opts
		buildOpts.Replica = i
		buildOpts.Revision = revision
		buildOpts.Track = track
		pod := inferpack.PodWithOptions(svc, &buildOpts)
		cur, exists := byName[pod.Name]
		if exists {
			if !cur.DeletionTimestamp.IsZero() {
				rolling = true
				continue
			}
			if cur.Labels[wellknown.LabelInferRevision] == revision {
				continue
			}
			if svc.Spec.Paused {
				continue
			}
			if kubeutil.PodReady(cur) && unavailable >= maxUnavailable {
				rolling = true
				continue
			}
			if err := kubeutil.DeleteIfExists(ctx, r.Client, cur); err != nil {
				return false, err
			}
			if kubeutil.PodReady(cur) {
				unavailable++
			}
			rolling = true
			continue
		}
		if err := controllerutil.SetControllerReference(svc, pod, r.Scheme()); err != nil {
			return false, fmt.Errorf("own replica: %w", err)
		}
		if err := r.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
			return false, fmt.Errorf("create replica %s: %w", pod.Name, err)
		}
	}

	if err := r.pruneSurplusPods(ctx, svc, pods, desired); err != nil {
		return false, err
	}
	return rolling, nil
}

func (r *InferServiceReconciler) listTrackPods(ctx context.Context, svc *inferv1alpha1.InferService, ns, track string) ([]corev1.Pod, error) {
	allPods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{
		wellknown.LabelInferService: svc.Name,
	})
	if err != nil {
		return nil, err
	}
	var out []corev1.Pod
	for i := range allPods {
		if allPods[i].Labels[wellknown.LabelInferRole] != "" {
			continue
		}
		t := allPods[i].Labels[wellknown.LabelInferTrack]
		if t == "" {
			t = "stable"
		}
		if t == track {
			out = append(out, allPods[i])
		}
	}
	return out, nil
}

func (r *InferServiceReconciler) pruneSurplusPods(ctx context.Context, svc *inferv1alpha1.InferService, pods []corev1.Pod, desired int32) error {
	for i := range pods {
		if !metav1.IsControlledBy(&pods[i], svc) {
			continue
		}
		idx, convErr := strconv.Atoi(pods[i].Labels[wellknown.LabelInferReplica])
		if convErr != nil {
			continue
		}
		if int32(idx) >= desired {
			if err := kubeutil.DeleteIfExists(ctx, r.Client, &pods[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *InferServiceReconciler) reconcileIsolation(ctx context.Context, svc, base *inferv1alpha1.InferService, ns string, lwsManaged bool) (int32, *inferv1alpha1.InferService, error) {
	isoSet := make(map[string]bool, len(svc.Spec.IsolatedPods))
	for _, n := range svc.Spec.IsolatedPods {
		n = strings.TrimSpace(n)
		if n != "" {
			isoSet[n] = true
		}
	}
	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{
		wellknown.LabelInferService: svc.Name,
	})
	if err != nil {
		return 0, base, err
	}

	liveNonDeleting := make(map[string]bool, len(pods))
	deletingNames := make(map[string]bool)
	var isolatedCount int32

	for i := range pods {
		p := &pods[i]
		if !p.DeletionTimestamp.IsZero() {
			deletingNames[p.Name] = true
			continue
		}
		if lwsManaged && p.Labels[inferpack.LabelLWSWorkerIndex] != "0" {
			continue
		}
		if !lwsManaged && !metav1.IsControlledBy(p, svc) {
			continue
		}
		liveNonDeleting[p.Name] = true

		wantIsolated := isoSet[p.Name]
		curServing := p.Labels[wellknown.LabelInferServing]
		curIsolated := p.Labels[wellknown.LabelInferIsolated]

		if wantIsolated {
			isolatedCount++
			if curServing != "false" || curIsolated != "true" {
				pBase := p.DeepCopy()
				if p.Labels == nil {
					p.Labels = map[string]string{}
				}
				p.Labels[wellknown.LabelInferServing] = "false"
				p.Labels[wellknown.LabelInferIsolated] = "true"
				if err := r.Patch(ctx, p, client.MergeFrom(pBase)); err != nil {
					return 0, base, fmt.Errorf("isolate pod %s: %w", p.Name, err)
				}
			}
		} else if curServing == "false" || curIsolated != "" {
			pBase := p.DeepCopy()
			if p.Labels == nil {
				p.Labels = map[string]string{}
			}
			p.Labels[wellknown.LabelInferServing] = "true"
			delete(p.Labels, wellknown.LabelInferIsolated)
			if err := r.Patch(ctx, p, client.MergeFrom(pBase)); err != nil {
				return 0, base, fmt.Errorf("unisolate pod %s: %w", p.Name, err)
			}
		}
	}

	if len(svc.Spec.IsolatedPods) > 0 {
		var filtered []string
		changed := false
		for _, n := range svc.Spec.IsolatedPods {
			trimmed := strings.TrimSpace(n)
			if trimmed == "" {
				changed = true
				continue
			}
			missingOrDeleting := deletingNames[trimmed] || (!lwsManaged && !liveNonDeleting[trimmed])
			if missingOrDeleting {
				changed = true
				continue
			}
			if !slices.Contains(filtered, trimmed) {
				filtered = append(filtered, trimmed)
			} else {
				changed = true
			}
		}
		if changed {
			svc.Spec.IsolatedPods = filtered
			if err := r.Patch(ctx, svc, client.MergeFrom(base)); err != nil {
				return 0, base, fmt.Errorf("prune isolatedPods: %w", err)
			}
			base = svc.DeepCopy()
		}
	}
	return isolatedCount, base, nil
}

type disaggCounts struct {
	prefillReady  int32
	decodeTotal   int32
	decodeReady   int32
	decodeUpdated int32
	isolated      int32
}

type disaggRolloutResult struct {
	disaggCounts
	prefillDesired int32
	decodeDesired  int32
	prefillLWS     bool
	decodeLWS      bool
	rolling        bool
}

func (r *InferServiceReconciler) resolveEffectiveQueue(ctx context.Context, ns, explicitQueue string, allowPreemptible, poolOmitted bool) string {
	if q := strings.TrimSpace(explicitQueue); q != "" {
		return q
	}
	var ws workspacev1alpha1.Workspace
	if err := r.Get(ctx, client.ObjectKey{Name: ns}, &ws); err != nil {
		return ""
	}
	return kubeutil.ResolveWorkspaceQueue(&ws, explicitQueue, allowPreemptible, poolOmitted)
}

func (r *InferServiceReconciler) reconcileDisaggregated(
	ctx context.Context,
	svc *inferv1alpha1.InferService,
	wsPtr *workspacev1alpha1.Workspace,
	defaultPool *workspacev1alpha1.ResourcePoolSpec,
	defaultIT *workspacev1alpha1.InstanceTypeSpec,
	sharedVolumes map[string]*storagev1alpha1.SharedVolume,
	objectMounts []inferpack.ResolvedObjectMount,
	resolvedModelVersion, ns string,
	scaledDown bool,
	revision string,
	effectiveQueue string,
) (*disaggRolloutResult, error) {
	d := svc.Spec.Distributed
	res := &disaggRolloutResult{}

	for _, entry := range []struct {
		role string
		spec *inferv1alpha1.InferDisaggRoleSpec
	}{
		{role: "prefill", spec: d.Prefill},
		{role: "decode", spec: d.Decode},
	} {
		desired := int32(0)
		if entry.spec != nil && !scaledDown {
			desired = entry.spec.Replicas
		}
		if entry.role == "prefill" {
			res.prefillDesired = desired
		} else {
			res.decodeDesired = desired
		}

		rolePool, roleIT, err := r.resolveRoleHardware(ctx, svc, wsPtr, entry.spec, defaultPool, defaultIT)
		if err != nil {
			return nil, err
		}
		roleOpts := &inferpack.PodBuildOptions{
			Pool:                 rolePool,
			InstanceType:         roleIT,
			Revision:             revision,
			Role:                 entry.role,
			RoleSpec:             entry.spec,
			SharedVolumes:        sharedVolumes,
			ObjectMounts:         objectMounts,
			ResolvedModelVersion: resolvedModelVersion,
			EffectiveQueue:       effectiveQueue,
		}

		if entry.spec != nil && entry.spec.Workers > 0 && r.lwsInstalled() {
			if entry.role == "prefill" {
				res.prefillLWS = true
			} else {
				res.decodeLWS = true
			}
			lws := inferpack.DisaggregatedLWS(svc, entry.role, entry.spec, roleOpts, desired)
			if err := r.syncDisaggLWS(ctx, svc, lws, revision); err != nil {
				return nil, err
			}
			continue
		}
		if err := r.deleteNamedLWSIfExists(ctx, svc, ns, svc.Name+"-"+entry.role); err != nil {
			return nil, err
		}

		rRoll, err := r.scaleRolePods(ctx, svc, roleOpts, ns, desired, entry.role, revision)
		if err != nil {
			return nil, err
		}
		if rRoll {
			res.rolling = true
		}
	}

	counts, err := r.countDisaggregated(ctx, svc, ns, revision)
	if err != nil {
		return nil, err
	}
	res.disaggCounts = counts
	return res, nil
}

func (r *InferServiceReconciler) resolveRoleHardware(
	ctx context.Context,
	svc *inferv1alpha1.InferService,
	wsPtr *workspacev1alpha1.Workspace,
	roleSpec *inferv1alpha1.InferDisaggRoleSpec,
	defaultPool *workspacev1alpha1.ResourcePoolSpec,
	defaultIT *workspacev1alpha1.InstanceTypeSpec,
) (*workspacev1alpha1.ResourcePoolSpec, *workspacev1alpha1.InstanceTypeSpec, error) {
	poolOut := defaultPool
	itOut := defaultIT
	if roleSpec == nil {
		return poolOut, itOut, nil
	}
	if name := strings.TrimSpace(roleSpec.InstanceType); name != "" && name != svc.Spec.InstanceType {
		var roleIT workspacev1alpha1.InstanceType
		if err := r.Get(ctx, client.ObjectKey{Name: name}, &roleIT); err != nil {
			return nil, nil, fmt.Errorf("get role instancetype %s: %w", name, err)
		}
		itOut = &roleIT.Spec
	}
	if poolName := strings.TrimSpace(roleSpec.ResourcePool); poolName != "" && poolName != svc.Spec.ResourcePool {
		var rolePool workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, client.ObjectKey{Name: poolName}, &rolePool); err != nil {
			return nil, nil, fmt.Errorf("get role resourcepool %s: %w", poolName, err)
		}
		if err := kubeutil.ValidatePoolAccessWithOptions(wsPtr, &rolePool, wellknown.WorkloadInfer, svc.Spec.AllowPreemptible); err != nil {
			return nil, nil, err
		}
		poolOut = kubeutil.EffectivePoolSpec(&rolePool)
	}
	return poolOut, itOut, nil
}

func (r *InferServiceReconciler) scaleRolePods(
	ctx context.Context,
	svc *inferv1alpha1.InferService,
	opts *inferpack.PodBuildOptions,
	ns string,
	desired int32,
	role, revision string,
) (bool, error) {
	allPods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{
		wellknown.LabelInferService: svc.Name,
		wellknown.LabelInferRole:    role,
	})
	if err != nil {
		return false, err
	}
	byName := make(map[string]*corev1.Pod, len(allPods))
	var unavailable int32
	for i := range allPods {
		if !metav1.IsControlledBy(&allPods[i], svc) {
			continue
		}
		byName[allPods[i].Name] = &allPods[i]
		if !allPods[i].DeletionTimestamp.IsZero() || !kubeutil.PodReady(&allPods[i]) {
			unavailable++
		}
	}
	maxUnavailable := int32(1)
	if svc.Spec.Rollout != nil && svc.Spec.Rollout.MaxUnavailable > 0 {
		maxUnavailable = svc.Spec.Rollout.MaxUnavailable
	}
	var rolling bool
	for i := int32(0); i < desired; i++ {
		buildOpts := *opts
		buildOpts.Replica = i
		pod := inferpack.PodWithOptions(svc, &buildOpts)
		cur, exists := byName[pod.Name]
		if exists {
			if !cur.DeletionTimestamp.IsZero() {
				rolling = true
				continue
			}
			if cur.Labels[wellknown.LabelInferRevision] == revision || svc.Spec.Paused {
				continue
			}
			if kubeutil.PodReady(cur) && unavailable >= maxUnavailable {
				rolling = true
				continue
			}
			if err := kubeutil.DeleteIfExists(ctx, r.Client, cur); err != nil {
				return false, err
			}
			if kubeutil.PodReady(cur) {
				unavailable++
			}
			rolling = true
			continue
		}
		if err := controllerutil.SetControllerReference(svc, pod, r.Scheme()); err != nil {
			return false, fmt.Errorf("own role pod: %w", err)
		}
		if err := r.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
			return false, fmt.Errorf("create role pod %s: %w", pod.Name, err)
		}
	}
	if err := r.pruneSurplusPods(ctx, svc, allPods, desired); err != nil {
		return false, err
	}
	return rolling, nil
}

func (r *InferServiceReconciler) syncDisaggLWS(ctx context.Context, svc *inferv1alpha1.InferService, desired *unstructured.Unstructured, revision string) error {
	if desired == nil {
		return nil
	}
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(desired.GroupVersionKind())
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(svc, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own disagg lws: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create disagg lws: %w", err)
		}
		return nil
	}
	if err != nil {
		return err
	}
	wantReplicas, _, _ := unstructured.NestedInt64(desired.Object, "spec", "replicas")
	curReplicas, _, _ := unstructured.NestedInt64(cur.Object, "spec", "replicas")
	curHash := cur.GetAnnotations()[wellknown.AnnotationPodSpecHash]
	if curReplicas == wantReplicas && (curHash == revision || svc.Spec.Paused) {
		return nil
	}
	if err := unstructured.SetNestedField(cur.Object, wantReplicas, "spec", "replicas"); err != nil {
		return err
	}
	if curHash != revision && !svc.Spec.Paused {
		if lwt, found, _ := unstructured.NestedMap(desired.Object, "spec", "leaderWorkerTemplate"); found {
			if err := unstructured.SetNestedMap(cur.Object, lwt, "spec", "leaderWorkerTemplate"); err != nil {
				return err
			}
		}
		anns := cur.GetAnnotations()
		if anns == nil {
			anns = map[string]string{}
		}
		anns[wellknown.AnnotationPodSpecHash] = revision
		cur.SetAnnotations(anns)
	}
	return r.Update(ctx, &cur)
}

func (r *InferServiceReconciler) cleanupNonDisaggWorkload(ctx context.Context, svc *inferv1alpha1.InferService, ns string) error {
	if err := r.deleteNamedLWSIfExists(ctx, svc, ns, svc.Name); err != nil {
		return err
	}
	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{wellknown.LabelInferService: svc.Name})
	if err != nil {
		return err
	}
	for i := range pods {
		if pods[i].Labels[wellknown.LabelInferRole] == "" && metav1.IsControlledBy(&pods[i], svc) {
			if err := kubeutil.DeleteIfExists(ctx, r.Client, &pods[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *InferServiceReconciler) cleanupDisaggWorkload(ctx context.Context, svc *inferv1alpha1.InferService, ns string) error {
	if err := r.deleteOwnedServiceIfExists(ctx, svc, ns, inferpack.PrefillServiceName(svc)); err != nil {
		return err
	}
	for _, role := range []string{"prefill", "decode"} {
		if err := r.deleteNamedLWSIfExists(ctx, svc, ns, svc.Name+"-"+role); err != nil {
			return err
		}
	}
	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{wellknown.LabelInferService: svc.Name})
	if err != nil {
		return err
	}
	for i := range pods {
		if pods[i].Labels[wellknown.LabelInferRole] != "" && metav1.IsControlledBy(&pods[i], svc) {
			if err := kubeutil.DeleteIfExists(ctx, r.Client, &pods[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *InferServiceReconciler) deleteNamedLWSIfExists(ctx context.Context, svc *inferv1alpha1.InferService, ns, name string) error {
	if !r.lwsInstalled() {
		return nil
	}
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(inferpack.LeaderWorkerSetGVK)
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &cur); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil
		}
		return err
	}
	if !metav1.IsControlledBy(&cur, svc) {
		return nil
	}
	return kubeutil.DeleteIfExists(ctx, r.Client, &cur)
}

func (r *InferServiceReconciler) countDisaggregated(ctx context.Context, svc *inferv1alpha1.InferService, ns, revision string) (disaggCounts, error) {
	var counts disaggCounts
	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{wellknown.LabelInferService: svc.Name})
	if err != nil {
		return counts, err
	}
	for i := range pods {
		p := &pods[i]
		if !p.DeletionTimestamp.IsZero() {
			continue
		}
		role := p.Labels[wellknown.LabelInferRole]
		if role == "" {
			continue
		}
		if idx, ok := p.Labels[inferpack.LabelLWSWorkerIndex]; ok && idx != "0" {
			continue
		}
		isolated := p.Labels[wellknown.LabelInferIsolated] == "true" || p.Labels[wellknown.LabelInferServing] == "false"
		if isolated {
			counts.isolated++
		}
		switch role {
		case "prefill":
			if !isolated && kubeutil.PodReady(p) {
				counts.prefillReady++
			}
		case "decode":
			counts.decodeTotal++
			if !isolated && kubeutil.PodReady(p) {
				counts.decodeReady++
			}
			if p.Labels[wellknown.LabelInferRevision] == revision {
				counts.decodeUpdated++
			}
		}
	}
	return counts, nil
}

func disaggPhase(prefillDesired, prefillReady, decodeDesired, decodeReady, decodeTotal int32) string {
	if prefillDesired == 0 && decodeDesired == 0 {
		return wellknown.PhaseStopped
	}
	if decodeTotal == 0 {
		return "Deploying"
	}
	if decodeReady == decodeDesired && (prefillDesired == 0 || prefillReady == prefillDesired) {
		return wellknown.PhaseRunning
	}
	if decodeReady > 0 && (prefillDesired == 0 || prefillReady > 0) {
		return "Degraded"
	}
	return "Deploying"
}

func (r *InferServiceReconciler) countReadyForRevision(ctx context.Context, svc *inferv1alpha1.InferService, ns, revision, track string) (int32, error) {
	pods, err := r.listTrackPods(ctx, svc, ns, track)
	if err != nil {
		return 0, err
	}
	var ready int32
	for i := range pods {
		p := &pods[i]
		if !p.DeletionTimestamp.IsZero() || !metav1.IsControlledBy(p, svc) {
			continue
		}
		isolated := p.Labels[wellknown.LabelInferIsolated] == "true" || p.Labels[wellknown.LabelInferServing] == "false"
		if p.Labels[wellknown.LabelInferRevision] == revision && !isolated && kubeutil.PodReady(p) {
			ready++
		}
	}
	return ready, nil
}

func (r *InferServiceReconciler) countUpdatedAndStale(ctx context.Context, svc *inferv1alpha1.InferService, ns, targetRevision string) (updated, stale int32, err error) {
	pods, err := r.listTrackPods(ctx, svc, ns, "stable")
	if err != nil {
		return 0, 0, err
	}
	for i := range pods {
		if !pods[i].DeletionTimestamp.IsZero() || !metav1.IsControlledBy(&pods[i], svc) {
			continue
		}
		if pods[i].Labels[wellknown.LabelInferRevision] == targetRevision {
			updated++
		} else {
			stale++
		}
	}
	return updated, stale, nil
}

// countReplicas reports total, ready, current-revision, and isolated replica counts.
func (r *InferServiceReconciler) countReplicas(ctx context.Context, svc *inferv1alpha1.InferService, ns, revision string, lwsManaged bool) (total, ready, updated, isolatedCount int32, err error) {
	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{
		wellknown.LabelInferService: svc.Name,
	})
	if err != nil {
		return 0, 0, 0, 0, err
	}
	for i := range pods {
		p := &pods[i]
		if !p.DeletionTimestamp.IsZero() {
			continue
		}
		if lwsManaged {
			if p.Labels[inferpack.LabelLWSWorkerIndex] != "0" {
				continue
			}
		} else {
			if !metav1.IsControlledBy(p, svc) {
				continue
			}
			if p.Labels[wellknown.LabelInferTrack] == "canary" {
				continue
			}
		}
		isolated := p.Labels[wellknown.LabelInferIsolated] == "true" || p.Labels[wellknown.LabelInferServing] == "false"
		if isolated {
			isolatedCount++
		}
		total++
		if !isolated && kubeutil.PodReady(p) {
			ready++
		}
		if p.Labels[wellknown.LabelInferRevision] == revision {
			updated++
		}
	}
	return total, ready, updated, isolatedCount, nil
}

func (r *InferServiceReconciler) restMapper() meta.RESTMapper {
	if r.RESTMapper != nil {
		return r.RESTMapper
	}
	return r.Client.RESTMapper()
}

func (r *InferServiceReconciler) lwsInstalled() bool {
	return r.crdInstalled(inferpack.LeaderWorkerSetGVK)
}

func (r *InferServiceReconciler) crdInstalled(gvk schema.GroupVersionKind) bool {
	mapper := r.restMapper()
	if mapper == nil {
		return false
	}
	mappings, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	return err == nil && mappings != nil
}

func applyUnstructuredSpec(ctx context.Context, c client.Client, obj *unstructured.Unstructured) error {
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(obj.GroupVersionKind())
	err := c.Get(ctx, client.ObjectKeyFromObject(obj), &cur)
	if apierrors.IsNotFound(err) {
		if err := c.Create(ctx, obj); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
	}
	wantSpec, _, _ := unstructured.NestedMap(obj.Object, "spec")
	curSpec, _, _ := unstructured.NestedMap(cur.Object, "spec")
	if apiequality.Semantic.DeepEqual(curSpec, wantSpec) &&
		maps.Equal(cur.GetLabels(), obj.GetLabels()) &&
		apiequality.Semantic.DeepEqual(cur.GetOwnerReferences(), obj.GetOwnerReferences()) {
		return nil
	}
	cur.Object["spec"] = wantSpec
	cur.SetLabels(obj.GetLabels())
	if refs := obj.GetOwnerReferences(); len(refs) > 0 {
		cur.SetOwnerReferences(refs)
	}
	if err := c.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
	}
	return nil
}

func sortRevisionsDescending(revs []appsv1.ControllerRevision) {
	slices.SortFunc(revs, func(a, b appsv1.ControllerRevision) int {
		if a.Revision != b.Revision {
			if a.Revision > b.Revision {
				return -1
			}
			return 1
		}
		return strings.Compare(b.Name, a.Name)
	})
}

func (r *InferServiceReconciler) writeStatus(ctx context.Context, svc, base *inferv1alpha1.InferService) error {
	svc.Status.ObservedGeneration = svc.Generation
	if err := r.Status().Patch(ctx, svc, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch inferservice status: %w", err)
	}
	return nil
}

func boolCond(ok bool) metav1.ConditionStatus {
	if ok {
		return metav1.ConditionTrue
	}
	return metav1.ConditionFalse
}

func servicePortsEqual(a, b []corev1.ServicePort) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Port != b[i].Port || a[i].TargetPort != b[i].TargetPort || a[i].Protocol != b[i].Protocol {
			return false
		}
	}
	return true
}
