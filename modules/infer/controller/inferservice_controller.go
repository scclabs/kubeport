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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/infer/pkg/inferpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// InferServiceReconciler serves a model.
//
// The service owns N replica pods plus one ClusterIP service. Replicas are
// created and deleted one at a time against the desired count rather than
// through a ReplicaSet, because a replica here is a GPU pod with a 30-second
// model load: replacing a healthy one to change a label is a 30-second outage,
// and the platform would rather leave it alone.
type InferServiceReconciler struct {
	client.Client
}

// Conditions this reconciler owns.
const (
	condReplicas = "ReplicasReady"
	condEndpoint = "EndpointReady"
	condCanary   = "CanaryPassed"
)

// requeueInfer is how often a serving service is re-examined for HPA input.
const requeueInfer = 30 * time.Second

// SetupWithManager registers the inference controller.
func (r *InferServiceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&inferv1alpha1.InferService{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.Service{}).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.servicesForWorkspace)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.servicesForResourcePool)).
		Watches(&workspacev1alpha1.InstanceType{}, handler.EnqueueRequestsFromMapFunc(r.servicesForInstanceType)).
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
		// Pods, the service and the LeaderWorkerSet all carry owner references,
		// so garbage collection removes them; nothing here outlives the
		// InferService and no finalizer is needed.
		return ctrl.Result{}, nil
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

	var poolSpec *workspacev1alpha1.ResourcePoolSpec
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
		if vErr := kubeutil.ValidatePoolAccess(wsPtr, &pool, wellknown.WorkloadInfer); vErr != nil {
			svc.Status.Phase = wellknown.PhasePending
			kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
				Type: condReplicas, Status: metav1.ConditionFalse, Reason: "ResourcePoolDenied",
				Message: vErr.Error(), ObservedGeneration: svc.Generation,
			})
			return ctrl.Result{RequeueAfter: requeueInfer}, r.writeStatus(ctx, &svc, base)
		}
		poolSpec = kubeutil.EffectivePoolSpec(&pool)
	}

	sharedVolumes, volErr := r.resolveVolumes(ctx, &svc)
	if volErr != nil {
		if strings.Contains(volErr.Error(), "unsupported") || strings.Contains(volErr.Error(), "not allowed") {
			svc.Status.Phase = wellknown.PhaseFailed
			kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
				Type: condReplicas, Status: metav1.ConditionFalse, Reason: "InvalidVolume",
				Message: volErr.Error(), ObservedGeneration: svc.Generation,
			})
			return ctrl.Result{}, r.writeStatus(ctx, &svc, base)
		}
		svc.Status.Phase = wellknown.PhasePending
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condReplicas, Status: metav1.ConditionFalse, Reason: "SharedVolumePending",
			Message: volErr.Error(), ObservedGeneration: svc.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueInfer}, r.writeStatus(ctx, &svc, base)
	}

	wsSuspended := wsPtr != nil && wsPtr.Spec.Suspend
	if wsSuspended {
		if kubeutil.ApplyAnnotation(&svc, wellknown.AnnotationDiagnosisCode, wellknown.DiagWorkspaceSuspended) {
			if err := r.Patch(ctx, &svc, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("mark inferservice workspace-suspended: %w", err)
			}
			base = svc.DeepCopy()
		}
	} else if svc.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagWorkspaceSuspended {
		if kubeutil.RemoveAnnotation(&svc, wellknown.AnnotationDiagnosisCode) {
			if err := r.Patch(ctx, &svc, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("clear inferservice workspace-suspended annotation: %w", err)
			}
			base = svc.DeepCopy()
		}
	}

	scaledDown := wsSuspended || inferpack.ShouldScaleDown(svc.Spec.Schedule, time.Now())
	desired := inferpack.Replicas(&svc, scaledDown)
	revision := inferpack.PodRevisionHash(&svc, poolSpec, &it.Spec)

	lwsManaged, err := r.ensureLWS(ctx, &svc, poolSpec, &it.Spec, sharedVolumes, scaledDown, revision)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.ensureEndpoint(ctx, &svc, ns, lwsManaged); err != nil {
		return ctrl.Result{}, err
	}

	var rolling bool
	if lwsManaged {
		// Delete any orphaned standalone pods from an earlier non-distributed revision.
		if _, err := r.scale(ctx, &svc, poolSpec, &it.Spec, sharedVolumes, ns, 0, revision); err != nil {
			return ctrl.Result{}, err
		}
	} else {
		rolling, err = r.scale(ctx, &svc, poolSpec, &it.Spec, sharedVolumes, ns, desired, revision)
		if err != nil {
			return ctrl.Result{}, err
		}
	}

	total, ready, updated, err := r.countReplicas(ctx, &svc, ns, revision, lwsManaged)
	if err != nil {
		return ctrl.Result{}, err
	}
	svc.Status.TotalReplicas = total
	svc.Status.ReadyReplicas = ready
	svc.Status.UpdatedReplicas = updated
	svc.Status.Phase = inferpack.Phase(desired, ready, total)
	if wsSuspended {
		svc.Status.Phase = wellknown.PhasePaused
	}
	svc.Status.URL = inferpack.ServiceURL(&svc)
	svc.Status.ScaledDown = scaledDown
	svc.Status.CurrentRevision = revision
	if svc.Spec.Rollout != nil && svc.Spec.Rollout.Strategy == "Canary" {
		svc.Status.TargetRevision = revision
	}

	kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
		Type: condReplicas, Status: boolCond(desired > 0 && ready == desired),
		Reason: "Observed", Message: fmt.Sprintf("%d/%d replicas ready", ready, desired),
		ObservedGeneration: svc.Generation,
	})
	kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
		Type: condEndpoint, Status: metav1.ConditionTrue, Reason: "Ready",
		Message: inferpack.ServiceURL(&svc), ObservedGeneration: svc.Generation,
	})
	if svc.Spec.Rollout != nil && svc.Spec.Rollout.Strategy == "Canary" {
		canaryOK := desired > 0 && ready == desired && updated == desired
		canaryReason := "CanaryPending"
		canaryMsg := fmt.Sprintf("%d/%d replicas ready (%d updated)", ready, desired, updated)
		if canaryOK {
			canaryReason = "CanaryHealthy"
			canaryMsg = fmt.Sprintf("%d/%d canary replicas healthy", ready, desired)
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

// ensureEndpoint creates or updates the serving service selector and ports.
func (r *InferServiceReconciler) ensureEndpoint(ctx context.Context, svc *inferv1alpha1.InferService, ns string, lwsManaged bool) error {
	desired := inferpack.ServiceFor(svc, lwsManaged)
	var cur corev1.Service
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: desired.Name}, &cur)
	if apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(svc, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own service: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create serving service: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get serving service: %w", err)
	}
	// Keep both the selector (which tracks ownership labels and LWS leader
	// targeting) and the serving port in sync with the InferService spec.
	if !labelsEqual(cur.Spec.Selector, desired.Spec.Selector) || !servicePortsEqual(cur.Spec.Ports, desired.Spec.Ports) {
		cur.Spec.Selector = desired.Spec.Selector
		cur.Spec.Ports = desired.Spec.Ports
		if err := r.Update(ctx, &cur); err != nil {
			return fmt.Errorf("update serving service: %w", err)
		}
	}
	return nil
}

func (r *InferServiceReconciler) resolveVolumes(ctx context.Context, svc *inferv1alpha1.InferService) (map[string]*storagev1alpha1.SharedVolume, error) {
	out := make(map[string]*storagev1alpha1.SharedVolume)
	for _, v := range svc.Spec.Volumes {
		if v.Kind == "objectMount" {
			return nil, fmt.Errorf("unsupported volume kind %q on InferService", v.Kind)
		}
		if v.Kind != "sharedVolume" {
			continue
		}
		if _, ok := out[v.Name]; ok {
			continue
		}
		sv, err := kubeutil.ResolveSharedVolume(ctx, r.Client, v.Name, svc.Spec.Workspace)
		if err != nil {
			return nil, err
		}
		out[v.Name] = sv
	}
	return out, nil
}

// ensureLWS creates the LeaderWorkerSet for distributed serving when LWS is
// installed, and keeps its replica count and pod template in step. Returns true
// when LWS owns the serving pods so standalone scale() is skipped.
func (r *InferServiceReconciler) ensureLWS(ctx context.Context, svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, sharedVolumes map[string]*storagev1alpha1.SharedVolume, scaledDown bool, revision string) (bool, error) {
	desired := inferpack.LeaderWorkerSetWithVolumes(svc, pool, it, scaledDown, revision, sharedVolumes)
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
		// LWS not installed: the standalone replica pods below still serve,
		// they just cannot shard one model across nodes.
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
	if curReplicas == wantReplicas && curHash == revision {
		return true, nil
	}
	if err := unstructured.SetNestedField(cur.Object, wantReplicas, "spec", "replicas"); err != nil {
		return false, fmt.Errorf("set lws replicas: %w", err)
	}
	if curHash != revision {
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

// lwsInstalled reports whether the LeaderWorkerSet CRD is served. It is a
// discovery question, so a missing API group is an ordinary "no", not an error.
func (r *InferServiceReconciler) lwsInstalled() bool {
	if r.RESTMapper() == nil {
		return false
	}
	mappings, err := r.RESTMapper().RESTMapping(inferpack.LeaderWorkerSetGVK.GroupKind(), inferpack.LeaderWorkerSetGVK.Version)
	return err == nil && mappings != nil
}

// scale creates missing replicas, performs bounded rolling updates respecting
// Paused and MaxUnavailable without delete/create name races, and deletes
// surplus replicas.
func (r *InferServiceReconciler) scale(ctx context.Context, svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, sharedVolumes map[string]*storagev1alpha1.SharedVolume, ns string, desired int32, revision string) (bool, error) {
	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{
		"kubeport.scclabs.dev/service": svc.Name,
	})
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
		pod := inferpack.PodWithVolumes(svc, pool, it, i, revision, sharedVolumes)
		cur, exists := byName[pod.Name]
		if exists {
			if !cur.DeletionTimestamp.IsZero() {
				// Pod is still terminating: wait for removal instead of racing Create.
				rolling = true
				continue
			}
			if cur.Labels["kubeport.scclabs.dev/revision"] == revision {
				continue
			}
			if svc.Spec.Paused {
				continue
			}
			// Only block eviction of Ready pods once unavailability reaches budget;
			// already-unready stale pods do not worsen availability when replaced.
			if kubeutil.PodReady(cur) && unavailable >= maxUnavailable {
				rolling = true
				continue
			}
			// Bounded rolling replacement: delete this pod and wait for graceful
			// drain + deletion before recreating it on the next reconcile.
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

	for i := range pods {
		if !metav1.IsControlledBy(&pods[i], svc) {
			continue
		}
		idx, convErr := strconv.Atoi(pods[i].Labels["kubeport.scclabs.dev/replica"])
		if convErr != nil {
			continue
		}
		if int32(idx) >= desired {
			if err := kubeutil.DeleteIfExists(ctx, r.Client, &pods[i]); err != nil {
				return false, err
			}
		}
	}
	return rolling, nil
}

// countReplicas reports total, ready, and current-revision replica counts.
// When lwsManaged is true, LeaderWorkerSet owns the pods rather than svc
// directly, so each leader pod (worker-index "0") counts as one replica.
func (r *InferServiceReconciler) countReplicas(ctx context.Context, svc *inferv1alpha1.InferService, ns, revision string, lwsManaged bool) (total, ready, updated int32, err error) {
	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{
		"kubeport.scclabs.dev/service": svc.Name,
	})
	if err != nil {
		return 0, 0, 0, err
	}
	for i := range pods {
		if !pods[i].DeletionTimestamp.IsZero() {
			continue
		}
		if lwsManaged {
			if pods[i].Labels[inferpack.LabelLWSWorkerIndex] != "0" {
				continue
			}
		} else if !metav1.IsControlledBy(&pods[i], svc) {
			continue
		}
		total++
		if kubeutil.PodReady(&pods[i]) {
			ready++
		}
		if pods[i].Labels["kubeport.scclabs.dev/revision"] == revision {
			updated++
		}
	}
	return total, ready, updated, nil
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

func labelsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func servicePortsEqual(a, b []corev1.ServicePort) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Port != b[i].Port || a[i].TargetPort != b[i].TargetPort {
			return false
		}
	}
	return true
}
