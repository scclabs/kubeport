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
		Named("aicoder").
		Complete(r)
}

// Reconcile creates the free instance's pod and publishes its URL.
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
			return ctrl.Result{}, r.Status().Patch(ctx, &aic, client.MergeFrom(base))
		}
		return ctrl.Result{}, fmt.Errorf("get instancetype: %w", err)
	}

	// Reuse the devbox pod builder by projecting the free instance onto a
	// throwaway DevBox spec: one pod shape means one place to fix it.
	projected := &devboxv1alpha1.DevBox{ObjectMeta: metav1.ObjectMeta{Name: aic.Name, Namespace: aic.Namespace}}
	projected.Spec = devboxv1alpha1.DevBoxSpec{
		Workspace:    aic.Spec.Workspace,
		Image:        image(&aic),
		ResourcePool: aic.Spec.ResourcePool,
		InstanceType: aic.Spec.InstanceType,
		SSHEnabled:   false,
		Command:      []string{"/usr/local/bin/aicoder", "--listen", fmt.Sprintf("0.0.0.0:%d", AICoderPort)},
	}
	desired := devboxpack.Pod(projected, &it.Spec)
	desired.Name = wellknown.SanitizeName(aic.Name)
	// The builder stamps the DevBox it was handed as the pod's owner, and that
	// DevBox ([projected]) is a fiction invented to reuse the pod shape. Left
	// in place, SetControllerReference sees a pod already owned by a DevBox
	// controller and refuses, so the pod is never created at all.
	desired.OwnerReferences = nil
	desired.Labels[wellknown.LabelWorkloadKind] = "aicoder"
	desired.Spec.Containers[0].Ports = append(desired.Spec.Containers[0].Ports, kubeutil.HTTPPort("http", AICoderPort))
	if err := ctrl.SetControllerReference(&aic, desired, r.Scheme()); err != nil {
		return ctrl.Result{}, fmt.Errorf("own aicoder pod: %w", err)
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
	aic.Status.WebURL = fmt.Sprintf("http://%s.%s:%d", wellknown.SanitizeName(aic.Name), ns, AICoderPort)
	kubeutil.SetCondition(&aic.Status.Conditions, &metav1.Condition{
		Type: condPod, Status: metav1.ConditionTrue, Reason: "Running",
		Message: "free coding instance is running", ObservedGeneration: aic.Generation,
	})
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
