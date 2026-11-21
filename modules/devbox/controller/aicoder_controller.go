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
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// AICoderReconciler keeps the free coding instance running.
//
// AICoder is deliberately a thin specialization of DevBox: same pod shape,
// same overlay disk, but CPU-only by default and with a browser entrypoint.
// Keeping it as its own kind (rather than a DevBox flag) lets the free tier be
// metered and capped separately without changing the devbox contract.
type AICoderReconciler struct {
	client.Client
}

// DefaultAICoderImage is used when the spec names none.
var DefaultAICoderImage = "ghcr.io/scclabs/kubeport/aicoder:latest"

// AICoderPort is the browser IDE port.
const AICoderPort = 8080

// SetupWithManager registers the AICoder controller.
func (r *AICoderReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&devboxv1alpha1.AICoder{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.Service{}).
		Named("aicoder").
		Complete(r)
}

// Reconcile creates the free instance's PVC, pod, and service and publishes its URL.
func (r *AICoderReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var aic devboxv1alpha1.AICoder
	if err := r.Get(ctx, req.NamespacedName, &aic); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := aic.DeepCopy()
	ns := wellknown.WorkspaceNamespace(aic.Spec.Workspace)

	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, client.ObjectKey{Name: aic.Spec.InstanceType}, &it); err != nil {
		if apierrors.IsNotFound(err) {
			kubeutil.SetCondition(&aic.Status.Conditions, &metav1.Condition{
				Type: condPod, Status: metav1.ConditionFalse, Reason: "InstanceTypeNotFound",
				Message: "instance type " + aic.Spec.InstanceType + " does not exist", ObservedGeneration: aic.Generation,
			})
			aic.Status.Phase = wellknown.PhasePending
			aic.Status.ObservedGeneration = aic.Generation
			return ctrl.Result{RequeueAfter: time.Minute}, r.Status().Patch(ctx, &aic, client.MergeFrom(base))
		}
		return ctrl.Result{}, fmt.Errorf("get instancetype: %w", err)
	}

	var poolSpec *workspacev1alpha1.ResourcePoolSpec
	if aic.Spec.ResourcePool != "" {
		var pool workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, client.ObjectKey{Name: aic.Spec.ResourcePool}, &pool); err == nil {
			poolSpec = &pool.Spec
			var ws workspacev1alpha1.Workspace
			var wsPtr *workspacev1alpha1.Workspace
			if wsErr := r.Get(ctx, client.ObjectKey{Name: aic.Spec.Workspace}, &ws); wsErr == nil {
				wsPtr = &ws
			}
			if vErr := kubeutil.ValidatePoolAccess(wsPtr, &pool, wellknown.WorkloadAICoder); vErr != nil {
				kubeutil.SetCondition(&aic.Status.Conditions, &metav1.Condition{
					Type: condPod, Status: metav1.ConditionFalse, Reason: "PoolAccessDenied",
					Message: vErr.Error(), ObservedGeneration: aic.Generation,
				})
				aic.Status.Phase = wellknown.PhaseFailed
				aic.Status.ObservedGeneration = aic.Generation
				return ctrl.Result{RequeueAfter: time.Minute}, r.Status().Patch(ctx, &aic, client.MergeFrom(base))
			}
		} else if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get resourcepool %s: %w", aic.Spec.ResourcePool, err)
		}
	}

	// Reuse the devbox builders by projecting the free instance onto a
	// throwaway DevBox spec: one pod/disk shape means one place to fix it.
	projected := &devboxv1alpha1.DevBox{ObjectMeta: metav1.ObjectMeta{Name: aic.Name, Namespace: aic.Namespace}}
	projected.Spec = devboxv1alpha1.DevBoxSpec{
		Workspace:    aic.Spec.Workspace,
		Image:        image(&aic),
		ResourcePool: aic.Spec.ResourcePool,
		InstanceType: aic.Spec.InstanceType,
		SSHEnabled:   false,
		Command:      []string{"/usr/local/bin/aicoder", "--listen", fmt.Sprintf("0.0.0.0:%d", AICoderPort)},
	}

	// Provision the system disk PVC referenced by the projected pod spec.
	pvc := devboxpack.SystemDiskClaim(projected)
	var existingPVC corev1.PersistentVolumeClaim
	if err := r.Get(ctx, client.ObjectKeyFromObject(pvc), &existingPVC); apierrors.IsNotFound(err) {
		if err := ctrl.SetControllerReference(&aic, pvc, r.Scheme()); err != nil {
			return ctrl.Result{}, fmt.Errorf("own aicoder pvc: %w", err)
		}
		if err := r.Create(ctx, pvc); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create aicoder pvc: %w", err)
		}
	} else if err != nil {
		return ctrl.Result{}, fmt.Errorf("get aicoder pvc: %w", err)
	}

	desired := devboxpack.PodWithPool(projected, poolSpec, &it.Spec)
	desired.Name = wellknown.SanitizeName(aic.Name)
	// The builder stamps the DevBox it was handed as the pod's owner, and that
	// DevBox ([projected]) is a fiction invented to reuse the pod shape. Left
	// in place, SetControllerReference sees a pod already owned by a DevBox
	// controller and refuses, so the pod is never created at all.
	desired.OwnerReferences = nil
	desired.Labels[wellknown.LabelWorkloadKind] = wellknown.WorkloadAICoder
	desired.Spec.Containers[0].Ports = append(desired.Spec.Containers[0].Ports, kubeutil.HTTPPort("http", AICoderPort))
	if err := ctrl.SetControllerReference(&aic, desired, r.Scheme()); err != nil {
		return ctrl.Result{}, fmt.Errorf("own aicoder pod: %w", err)
	}

	// Provision the ClusterIP Service backing aic.Status.WebURL.
	svcLabels := map[string]string{
		wellknown.LabelWorkspace:               aic.Spec.Workspace,
		wellknown.LabelWorkloadKind:            wellknown.WorkloadAICoder,
		wellknown.LabelWorkloadKind + "-claim": aic.Name,
	}
	svc := kubeutil.ServiceFor(
		desired.Name,
		ns,
		svcLabels,
		[]corev1.ServicePort{kubeutil.ServicePort("http", AICoderPort)},
		&aic,
	)
	svc.OwnerReferences = nil
	if err := ctrl.SetControllerReference(&aic, svc, r.Scheme()); err != nil {
		return ctrl.Result{}, fmt.Errorf("own aicoder service: %w", err)
	}
	var existingSvc corev1.Service
	if err := r.Get(ctx, client.ObjectKeyFromObject(svc), &existingSvc); apierrors.IsNotFound(err) {
		if err := r.Create(ctx, svc); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create aicoder service: %w", err)
		}
	} else if err != nil {
		return ctrl.Result{}, fmt.Errorf("get aicoder service: %w", err)
	}

	var cur corev1.Pod
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: desired.Name}, &cur)
	switch {
	case apierrors.IsNotFound(err):
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create aicoder pod: %w", err)
		}
		// Re-read so the status reflects the pod the API server accepted
		// rather than the zero value from the failed Get.
		if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: desired.Name}, &cur); err != nil {
			return ctrl.Result{}, fmt.Errorf("get aicoder pod: %w", err)
		}
	case err != nil:
		return ctrl.Result{}, fmt.Errorf("get aicoder pod: %w", err)
	}

	aic.Status.Phase = kubeutil.PodPhase(&cur)
	aic.Status.WebURL = fmt.Sprintf("http://%s.%s:%d", desired.Name, ns, AICoderPort)
	switch {
	case kubeutil.PodReady(&cur):
		kubeutil.SetCondition(&aic.Status.Conditions, &metav1.Condition{
			Type: condPod, Status: metav1.ConditionTrue, Reason: "Running",
			Message: "free coding instance is ready", ObservedGeneration: aic.Generation,
		})
	case cur.Status.Phase == corev1.PodFailed:
		kubeutil.SetCondition(&aic.Status.Conditions, &metav1.Condition{
			Type: condPod, Status: metav1.ConditionFalse, Reason: "PodFailed",
			Message: "free coding instance pod failed: " + cur.Status.Message, ObservedGeneration: aic.Generation,
		})
	default:
		kubeutil.SetCondition(&aic.Status.Conditions, &metav1.Condition{
			Type: condPod, Status: metav1.ConditionFalse, Reason: "ContainerCreating",
			Message: "free coding instance pod is starting", ObservedGeneration: aic.Generation,
		})
	}
	aic.Status.ObservedGeneration = aic.Generation
	if err := r.Status().Patch(ctx, &aic, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, fmt.Errorf("patch aicoder status: %w", err)
	}
	return ctrl.Result{}, nil
}

func image(aic *devboxv1alpha1.AICoder) string {
	if aic.Spec.Image != "" {
		return aic.Spec.Image
	}
	return DefaultAICoderImage
}
