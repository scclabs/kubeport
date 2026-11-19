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
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// InstanceTypeReconciler validates flavors.
//
// InstanceType is a lookup table rather than a resource with a lifecycle, but
// it is the single input every workload module converts into a pod spec.
// Validating here means a flavor whose memory string does not parse, or that
// asks for GPUs without a type, is reported once on the flavor itself instead
// of failing deep inside five different modules with five different messages.
type InstanceTypeReconciler struct {
	client.Client
}

// condValid reports whether the flavor is usable.
const condValid = "Valid"

// SetupWithManager registers the flavor validator.
func (r *InstanceTypeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.InstanceType{}).
		Named("instancetype").
		Complete(r)
}

// Reconcile validates the flavor and publishes the verdict on its status.
func (r *InstanceTypeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, req.NamespacedName, &it); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := it.DeepCopy()

	problems := ValidateInstanceType(&it)
	status := metav1.ConditionTrue
	reason := "Valid"
	message := "flavor converts to a pod spec"
	phase := wellknownPhaseReady
	if len(problems) > 0 {
		status = metav1.ConditionFalse
		reason = "InvalidSpec"
		message = strings.Join(problems, "; ")
		phase = "Invalid"
	}
	kubeutil.SetCondition(&it.Status.Conditions, &metav1.Condition{
		Type:               condValid,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: it.Generation,
	})
	it.Status.Phase = phase
	it.Status.ObservedGeneration = it.Generation

	if err := r.Status().Patch(ctx, &it, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, fmt.Errorf("patch instancetype status: %w", err)
	}
	return ctrl.Result{}, nil
}

// wellknownPhaseReady is the Valid phase spelled with the platform vocabulary.
const wellknownPhaseReady = "Ready"

// ValidateInstanceType returns a human-readable list of spec problems.
func ValidateInstanceType(it *workspacev1alpha1.InstanceType) []string {
	var out []string
	if it.Spec.CPU <= 0 {
		out = append(out, "spec.cpu must be at least 1")
	}
	if _, err := kubeutil.Quantity(it.Spec.Memory); err != nil {
		out = append(out, "spec.memory: "+err.Error())
	}
	if it.Spec.EphemeralStorage != "" {
		if _, err := kubeutil.Quantity(it.Spec.EphemeralStorage); err != nil {
			out = append(out, "spec.ephemeralStorage: "+err.Error())
		}
	}
	if it.Spec.GPU != nil && *it.Spec.GPU > 0 && it.Spec.GPUType == "" {
		out = append(out, "spec.gpuType is required when spec.gpu is set")
	}
	if it.Spec.GPUType != "" && (it.Spec.GPU == nil || *it.Spec.GPU == 0) {
		out = append(out, "spec.gpu must be set when spec.gpuType is set")
	}
	return out
}
