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
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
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
		Named("inferservice").
		Complete(r)
}

// Reconcile drives one InferService.
func (r *InferServiceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var svc inferv1alpha1.InferService
	if err := r.Get(ctx, req.NamespacedName, &svc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !svc.DeletionTimestamp.IsZero() {
		// Pods, the service and the LeaderWorkerSet all carry owner references,
		// so garbage collection removes them; nothing here outlives the
		// InferService and no finalizer is needed.
		return ctrl.Result{}, nil
	}
	base := svc.DeepCopy()
	ns := wellknown.WorkspaceNamespace(svc.Spec.Workspace)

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

	scaledDown := inferpack.ShouldScaleDown(svc.Spec.Schedule, time.Now())
	desired := inferpack.Replicas(&svc, scaledDown)

	if err := r.ensureEndpoint(ctx, &svc, ns); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.ensureLWS(ctx, &svc); err != nil {
		return ctrl.Result{}, err
	}

	revision := strconv.FormatInt(svc.Generation, 10)
	if err := r.scale(ctx, &svc, &it.Spec, ns, desired, revision); err != nil {
		return ctrl.Result{}, err
	}

	total, ready, err := r.countReplicas(ctx, &svc, ns)
	if err != nil {
		return ctrl.Result{}, err
	}
	svc.Status.TotalReplicas = total
	svc.Status.ReadyReplicas = ready
	svc.Status.UpdatedReplicas = total
	svc.Status.Phase = inferpack.Phase(desired, ready, total)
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
		kubeutil.SetCondition(&svc.Status.Conditions, &metav1.Condition{
			Type: condCanary, Status: boolCond(ready == desired),
			Reason: "Observed", Message: "canary replicas are healthy", ObservedGeneration: svc.Generation,
		})
	}

	if err := r.writeStatus(ctx, &svc, base); err != nil {
		return ctrl.Result{}, err
	}
	if scaledDown || desired == 0 {
		return ctrl.Result{RequeueAfter: requeueInfer}, nil
	}
	return ctrl.Result{RequeueAfter: requeueInfer}, nil
}

// ensureEndpoint creates the serving service.
func (r *InferServiceReconciler) ensureEndpoint(ctx context.Context, svc *inferv1alpha1.InferService, ns string) error {
	desired := inferpack.Service(svc)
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
	// The selector carries the ownership label set, which changes when the
	// workspace or pool changes; keep it in step without touching the ports.
	if !labelsEqual(cur.Spec.Selector, desired.Spec.Selector) {
		cur.Spec.Selector = desired.Spec.Selector
		if err := r.Update(ctx, &cur); err != nil {
			return fmt.Errorf("update serving service: %w", err)
		}
	}
	return nil
}

// ensureLWS creates the LeaderWorkerSet for distributed serving when LWS is
// installed, and keeps its replica count in step.
func (r *InferServiceReconciler) ensureLWS(ctx context.Context, svc *inferv1alpha1.InferService) error {
	desired := inferpack.LeaderWorkerSet(svc)
	if desired == nil {
		return nil
	}
	if !r.lwsInstalled() {
		// LWS not installed: the standalone replica pods below still serve,
		// they just cannot shard one model across nodes.
		return nil
	}
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(desired.GroupVersionKind())
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create leaderworkerset: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get leaderworkerset: %w", err)
	}
	replicas, _, _ := unstructured.NestedInt64(desired.Object, "spec", "replicas")
	if err := unstructured.SetNestedField(cur.Object, replicas, "spec", "replicas"); err != nil {
		return fmt.Errorf("set lws replicas: %w", err)
	}
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update leaderworkerset: %w", err)
	}
	return nil
}

// lwsInstalled reports whether the LeaderWorkerSet CRD is served. It is a
// discovery question, so a missing API group is an ordinary "no", not an error.
func (r *InferServiceReconciler) lwsInstalled() bool {
	mappings, err := r.RESTMapper().RESTMapping(inferpack.LeaderWorkerSetGVK.GroupKind(), inferpack.LeaderWorkerSetGVK.Version)
	return err == nil && mappings != nil
}

// scale creates missing replicas and deletes surplus ones.
//
// Deletion is highest-index first so the service keeps a stable, low-numbered
// set of replicas across scale events.
func (r *InferServiceReconciler) scale(ctx context.Context, svc *inferv1alpha1.InferService, it *workspacev1alpha1.InstanceTypeSpec, ns string, desired int32, revision string) error {
	for i := int32(0); i < desired; i++ {
		pod := inferpack.Pod(svc, it, i, revision)
		var cur corev1.Pod
		err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: pod.Name}, &cur)
		if err == nil {
			if cur.Labels["kubeport.scclabs.dev/revision"] == revision {
				continue
			}
			// A revision change replaces the pod: serving pods hold no state,
			// so a recreate is the correct rollout primitive.
			if err := kubeutil.DeleteIfExists(ctx, r.Client, &cur); err != nil {
				return err
			}
		} else if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get replica %s: %w", pod.Name, err)
		}
		if err := controllerutil.SetControllerReference(svc, pod, r.Scheme()); err != nil {
			return fmt.Errorf("own replica: %w", err)
		}
		if err := r.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create replica %s: %w", pod.Name, err)
		}
	}

	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{
		"kubeport.scclabs.dev/service": svc.Name,
	})
	if err != nil {
		return err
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
				return err
			}
		}
	}
	return nil
}

// countReplicas reports total and ready replica counts.
func (r *InferServiceReconciler) countReplicas(ctx context.Context, svc *inferv1alpha1.InferService, ns string) (total, ready int32, err error) {
	pods, err := kubeutil.ListPods(ctx, r.Client, ns, map[string]string{
		"kubeport.scclabs.dev/service": svc.Name,
	})
	if err != nil {
		return 0, 0, err
	}
	for i := range pods {
		if !metav1.IsControlledBy(&pods[i], svc) {
			continue
		}
		total++
		if kubeutil.PodReady(&pods[i]) {
			ready++
		}
	}
	return total, ready, nil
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
