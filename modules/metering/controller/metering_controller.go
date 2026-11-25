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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	"github.com/scclabs/kubeport/modules/metering/pkg/meteringpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// UsageRecordReconciler prices usage records.
//
// A record is an immutable fact: the window is closed, the quantity is fixed,
// and all this controller adds is the price and the amount that were in force
// when the window opened. Re-pricing a closed record would rewrite a past
// bill, so a record that already carries an amount is left alone.
type UsageRecordReconciler struct {
	client.Client
}

// SetupWithManager registers the usage-record controller.
func (r *UsageRecordReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&meteringv1alpha1.UsageRecord{}).
		Watches(&meteringv1alpha1.BillingRule{}, handler.EnqueueRequestsFromMapFunc(r.enqueueUnpricedForRule)).
		Named("usagerecord").
		Complete(r)
}

// enqueueUnpricedForRule re-queues unpriced UsageRecords matching a created or
// updated BillingRule's metric so records emitted before a rule existed are
// priced automatically once the rule is added.
func (r *UsageRecordReconciler) enqueueUnpricedForRule(ctx context.Context, obj client.Object) []reconcile.Request {
	rule, ok := obj.(*meteringv1alpha1.BillingRule)
	if !ok {
		return nil
	}
	var records meteringv1alpha1.UsageRecordList
	if err := r.List(ctx, &records); err != nil {
		logf.FromContext(ctx).Error(err, "list usage records for billing rule watch", "rule", rule.Name)
		return nil
	}
	var reqs []reconcile.Request
	for i := range records.Items {
		rec := &records.Items[i]
		if rec.Spec.Amount != "" || rec.Spec.Quantity == "" {
			continue
		}
		if rec.Spec.Metric != rule.Spec.Metric {
			continue
		}
		reqs = append(reqs, reconcile.Request{
			NamespacedName: types.NamespacedName{Namespace: rec.Namespace, Name: rec.Name},
		})
	}
	return reqs
}

// Reconcile prices an unpriced record.
func (r *UsageRecordReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var rec meteringv1alpha1.UsageRecord
	if err := r.Get(ctx, req.NamespacedName, &rec); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if rec.Spec.Amount != "" {
		return ctrl.Result{}, nil
	}
	if rec.Spec.Quantity == "" {
		return ctrl.Result{}, nil
	}

	unitPrice := rec.Spec.UnitPrice
	currency := rec.Spec.Currency
	if unitPrice == "" {
		var rules meteringv1alpha1.BillingRuleList
		if err := r.List(ctx, &rules); err != nil {
			return ctrl.Result{}, fmt.Errorf("list billing rules: %w", err)
		}
		rule := meteringpack.SelectRule(rules.Items, &rec.Spec)
		if rule == nil {
			// No price means no invoice line, not a zero invoice line: a missing
			// rule is an operator omission, and reporting the record unpriced is
			// how it gets noticed.
			return ctrl.Result{}, nil
		}
		unitPrice = rule.Spec.UnitPrice
		if rule.Spec.Currency != "" {
			currency = rule.Spec.Currency
		}
	}

	// BillingRule.Spec.FreeTier is a monthly allowance; subtracting it from
	// each hourly UsageRecord would multiply the free tier by ~720x per month.
	// Hourly records are priced directly at Quantity × UnitPrice, and monthly
	// free-tier deductions are applied when aggregating monthly invoices.
	amount, err := meteringpack.Amount(rec.Spec.Quantity, unitPrice, "")
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("price record %s: %w", rec.Name, err)
	}
	base := rec.DeepCopy()
	rec.Spec.UnitPrice = unitPrice
	rec.Spec.Amount = amount
	if currency != "" {
		rec.Spec.Currency = currency
	}
	if err := r.Patch(ctx, &rec, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, fmt.Errorf("write priced record: %w", err)
	}
	return ctrl.Result{}, nil
}

// BillingRuleReconciler validates the price catalogue.
//
// Prices are cluster-scoped and read by every tenant's bill, so a malformed
// price must be caught at write time rather than discovered when a month of
// records fails to price.
type BillingRuleReconciler struct {
	client.Client
}

// SetupWithManager registers the billing-rule controller.
func (r *BillingRuleReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&meteringv1alpha1.BillingRule{}).
		Named("billingrule").
		Complete(r)
}

// Reconcile validates the rule and writes Valid condition to status. Static
// validation errors are recorded in Status without requeuing so a malformed rule
// does not spin in an infinite backoff loop; the next spec edit will trigger a
// fresh reconcile automatically.
func (r *BillingRuleReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var rule meteringv1alpha1.BillingRule
	if err := r.Get(ctx, req.NamespacedName, &rule); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := rule.DeepCopy()
	if err := validateBillingRule(&rule); err != nil {
		logf.FromContext(ctx).Error(err, "invalid billing rule spec", "rule", rule.Name)
		rule.Status.Phase = "Invalid"
		rule.Status.ObservedGeneration = rule.Generation
		kubeutil.SetCondition(&rule.Status.Conditions, &metav1.Condition{
			Type:               "Valid",
			Status:             metav1.ConditionFalse,
			Reason:             "InvalidSpec",
			Message:            err.Error(),
			ObservedGeneration: rule.Generation,
		})
		if stErr := r.Status().Patch(ctx, &rule, client.MergeFrom(base)); stErr != nil {
			return ctrl.Result{}, fmt.Errorf("write invalid billing rule status: %w", stErr)
		}
		return ctrl.Result{}, nil
	}
	rule.Status.Phase = "Ready"
	rule.Status.ObservedGeneration = rule.Generation
	kubeutil.SetCondition(&rule.Status.Conditions, &metav1.Condition{
		Type:               "Valid",
		Status:             metav1.ConditionTrue,
		Reason:             "ValidSpec",
		Message:            "billing rule spec is valid",
		ObservedGeneration: rule.Generation,
	})
	if stErr := r.Status().Patch(ctx, &rule, client.MergeFrom(base)); stErr != nil {
		return ctrl.Result{}, fmt.Errorf("write valid billing rule status: %w", stErr)
	}
	return ctrl.Result{}, nil
}

func validateBillingRule(rule *meteringv1alpha1.BillingRule) error {
	p, ok := new(big.Rat).SetString(rule.Spec.UnitPrice)
	if !ok || p.Sign() < 0 {
		return fmt.Errorf("billing rule %s: unitPrice %q must be a non-negative decimal", rule.Name, rule.Spec.UnitPrice)
	}
	if rule.Spec.FreeTier != "" {
		f, ok := new(big.Rat).SetString(rule.Spec.FreeTier)
		if !ok || f.Sign() < 0 {
			return fmt.Errorf("billing rule %s: freeTier %q must be a non-negative decimal", rule.Name, rule.Spec.FreeTier)
		}
	}
	if rule.Spec.EffectiveFrom != nil && rule.Spec.EffectiveTo != nil &&
		rule.Spec.EffectiveTo.Before(rule.Spec.EffectiveFrom) {
		return fmt.Errorf("billing rule %s: effectiveTo precedes effectiveFrom", rule.Name)
	}
	return nil
}
