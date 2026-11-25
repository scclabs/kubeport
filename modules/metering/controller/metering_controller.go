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
	"math/big"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

const condUsageValid = "Valid"

// UsageRecordReconciler validates physical UsageRecords and projects status.
// Single-cluster metering emits raw physical consumption only; pricing, rating,
// wallets, and invoicing live outside the cluster (e.g. kubeport-cloud).
type UsageRecordReconciler struct {
	client.Client
}

// SetupWithManager registers the UsageRecord validator controller.
func (r *UsageRecordReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&meteringv1alpha1.UsageRecord{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("usagerecord").
		Complete(r)
}

// Reconcile validates the physical fields of a UsageRecord and updates its Status.
func (r *UsageRecordReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var rec meteringv1alpha1.UsageRecord
	if err := r.Get(ctx, req.NamespacedName, &rec); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	base := rec.DeepCopy()
	if err := validateUsageRecord(&rec); err != nil {
		rec.Status.Phase = "Invalid"
		rec.Status.ObservedGeneration = rec.Generation
		kubeutil.SetCondition(&rec.Status.Conditions, &metav1.Condition{
			Type:               condUsageValid,
			Status:             metav1.ConditionFalse,
			Reason:             "InvalidSpec",
			Message:            err.Error(),
			ObservedGeneration: rec.Generation,
		})
	} else {
		rec.Status.Phase = "Recorded"
		rec.Status.ObservedGeneration = rec.Generation
		kubeutil.SetCondition(&rec.Status.Conditions, &metav1.Condition{
			Type:               condUsageValid,
			Status:             metav1.ConditionTrue,
			Reason:             "PhysicalRecorded",
			Message:            fmt.Sprintf("%s %s recorded", rec.Spec.Quantity, rec.Spec.Metric),
			ObservedGeneration: rec.Generation,
		})
	}
	if err := r.Status().Patch(ctx, &rec, client.MergeFrom(base)); err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("patch usage record status %s: %w", req.NamespacedName, err)
	}
	return ctrl.Result{}, nil
}

func validateUsageRecord(rec *meteringv1alpha1.UsageRecord) error {
	if strings.TrimSpace(rec.Spec.Workspace) == "" {
		return fmt.Errorf("usage record %s/%s: workspace is required", rec.Namespace, rec.Name)
	}
	if rec.Spec.Metric == "" {
		return fmt.Errorf("usage record %s/%s: metric is required", rec.Namespace, rec.Name)
	}
	q, ok := new(big.Rat).SetString(strings.TrimSpace(rec.Spec.Quantity))
	if !ok || q.Sign() < 0 {
		return fmt.Errorf("usage record %s/%s: quantity %q must be a non-negative decimal", rec.Namespace, rec.Name, rec.Spec.Quantity)
	}
	if rec.Spec.WindowEnd != nil && rec.Spec.WindowEnd.Time.Before(rec.Spec.WindowStart.Time) {
		return fmt.Errorf("usage record %s/%s: windowEnd precedes windowStart", rec.Namespace, rec.Name)
	}
	return nil
}
