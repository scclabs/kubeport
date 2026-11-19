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

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	"github.com/scclabs/kubeport/modules/metering/pkg/meteringpack"
)

// UsageRecordReconciler prices usage records.
//
// A record is an immutable fact: the window is closed, the quantity is fixed,
// and all this controller adds is the price and the amount that were in force
// when the window closed. Re-pricing a closed record would rewrite a past
// bill, so a record that already carries an amount is left alone.
type UsageRecordReconciler struct {
	client.Client
}

// SetupWithManager registers the usage-record controller.
func (r *UsageRecordReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&meteringv1alpha1.UsageRecord{}).
		Named("usagerecord").
		Complete(r)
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

	amount, err := meteringpack.Amount(rec.Spec.Quantity, rule.Spec.UnitPrice, rule.Spec.FreeTier)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("price record %s: %w", rec.Name, err)
	}
	rec.Spec.UnitPrice = rule.Spec.UnitPrice
	rec.Spec.Amount = amount
	if rule.Spec.Currency != "" {
		rec.Spec.Currency = rule.Spec.Currency
	}
	if err := r.Update(ctx, &rec); err != nil {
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

// Reconcile validates the rule.
func (r *BillingRuleReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var rule meteringv1alpha1.BillingRule
	if err := r.Get(ctx, req.NamespacedName, &rule); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if _, err := meteringpack.Amount("1", rule.Spec.UnitPrice, ""); err != nil {
		return ctrl.Result{}, fmt.Errorf("billing rule %s: %w", rule.Name, err)
	}
	if rule.Spec.FreeTier != "" {
		if _, err := meteringpack.Amount("1", rule.Spec.UnitPrice, rule.Spec.FreeTier); err != nil {
			return ctrl.Result{}, fmt.Errorf("billing rule %s free tier: %w", rule.Name, err)
		}
	}
	if rule.Spec.EffectiveFrom != nil && rule.Spec.EffectiveTo != nil &&
		rule.Spec.EffectiveTo.Before(rule.Spec.EffectiveFrom) {
		return ctrl.Result{}, fmt.Errorf("billing rule %s: effectiveTo precedes effectiveFrom", rule.Name)
	}
	return ctrl.Result{}, nil
}
