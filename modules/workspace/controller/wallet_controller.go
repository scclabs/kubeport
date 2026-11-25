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

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
	walletpkg "github.com/scclabs/kubeport/pkg/wallet"
)

// WalletReconciler keeps one WorkspaceWallet per Workspace and derives its
// status from the ledger.
//
// The wallet is the answer to "may this tenant buy a dedicated resource
// group?". Making the controller own wallet creation means a Workspace is
// immediately spendable-or-not regardless of whether anyone remembered to
// create a wallet; making it own status means the console reads one object
// instead of summing transactions itself.
//
// spec.balance is written by platform administrators and by the API server's
// debit/refund path, never here. This reconciler only observes it, so a reboot
// of the operator can never resurrect an old balance.
type WalletReconciler struct {
	client.Client
}

// Condition types owned by the wallet reconciler.
const (
	condWalletFunded    = "Funded"
	condWalletLow       = "LowBalance"
	condWalletSuspended = "Suspended"
	condWalletLedger    = "LedgerValid"
)

// SetupWithManager registers the wallet controller.
func (r *WalletReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.WorkspaceWallet{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.walletForWorkspace)).
		Watches(&workspacev1alpha1.WalletTransaction{}, handler.EnqueueRequestsFromMapFunc(r.walletForTransaction)).
		Named("workspacewallet").
		Complete(r)
}

// walletForWorkspace maps a Workspace to its wallet, which shares the name.
func (r *WalletReconciler) walletForWorkspace(_ context.Context, obj client.Object) []reconcile.Request {
	name := obj.GetName()
	if name == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: name}}}
}

// walletForTransaction maps a ledger entry to the wallet it changed.
func (r *WalletReconciler) walletForTransaction(_ context.Context, obj client.Object) []reconcile.Request {
	txn, ok := obj.(*workspacev1alpha1.WalletTransaction)
	if !ok || txn.Spec.Wallet == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: txn.Spec.Wallet}}}
}

// Reconcile creates a missing workspace wallet and refreshes an existing one's
// status from spec.balance plus the ledger.
func (r *WalletReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var w workspacev1alpha1.WorkspaceWallet
	if err := r.Get(ctx, req.NamespacedName, &w); err != nil {
		if apierrors.IsNotFound(err) {
			return r.ensureWorkspaceWallet(ctx, req.Name)
		}
		return ctrl.Result{}, err
	}
	if !w.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	base := w.DeepCopy()
	if r.applyDefaults(ctx, &w) {
		return ctrl.Result{}, nil
	}

	status, err := r.deriveStatus(ctx, &w)
	if err != nil {
		return ctrl.Result{}, err
	}
	if apiequality.Semantic.DeepEqual(base.Status, status) {
		return ctrl.Result{}, nil
	}
	w.Status = status
	if err := r.Status().Patch(ctx, &w, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, fmt.Errorf("patch wallet status: %w", err)
	}
	return ctrl.Result{}, nil
}

// ensureWorkspaceWallet materializes the wallet for a Workspace that does not
// have one yet. The wallet name equals the workspace name so a lookup never
// needs an index.
func (r *WalletReconciler) ensureWorkspaceWallet(ctx context.Context, name string) (ctrl.Result, error) {
	var ws workspacev1alpha1.Workspace
	if err := r.Get(ctx, types.NamespacedName{Name: name}, &ws); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	w := &workspacev1alpha1.WorkspaceWallet{
		ObjectMeta: metav1.ObjectMeta{
			Name:   ws.Name,
			Labels: map[string]string{wellknown.LabelWorkspace: ws.Name},
		},
		Spec: workspacev1alpha1.WorkspaceWalletSpec{
			Workspace: ws.Name,
			Currency:  workspacev1alpha1.DefaultWalletCurrency,
			Balance:   workspacev1alpha1.DefaultWalletBalance,
		},
	}
	if err := r.Create(ctx, w); err != nil && !apierrors.IsAlreadyExists(err) {
		return ctrl.Result{}, fmt.Errorf("create wallet for workspace %s: %w", ws.Name, err)
	}
	return ctrl.Result{}, nil
}

// applyDefaults fills the two fields a hand-created wallet may omit. It
// reports whether an update was issued, in which case the caller requeues on
// the resulting generation change.
func (r *WalletReconciler) applyDefaults(ctx context.Context, w *workspacev1alpha1.WorkspaceWallet) bool {
	changed := false
	if strings.TrimSpace(w.Spec.Currency) == "" {
		w.Spec.Currency = workspacev1alpha1.DefaultWalletCurrency
		changed = true
	}
	if strings.TrimSpace(w.Spec.Balance) == "" {
		w.Spec.Balance = workspacev1alpha1.DefaultWalletBalance
		changed = true
	}
	if !changed {
		return false
	}
	if err := r.Update(ctx, w); err != nil {
		// A conflict means another writer touched the wallet; let the watch
		// deliver the next event rather than spinning here.
		return true
	}
	return true
}

// deriveStatus computes the observable wallet state. Ledger totals are summed
// here rather than trusted from spec so an administrator can reconcile a
// hand-corrected balance against what was actually charged.
func (r *WalletReconciler) deriveStatus(ctx context.Context, w *workspacev1alpha1.WorkspaceWallet) (workspacev1alpha1.WorkspaceWalletStatus, error) {
	status := workspacev1alpha1.WorkspaceWalletStatus{
		Phase:              workspacev1alpha1.WorkspaceWalletActive,
		ObservedGeneration: w.Generation,
	}

	balance := strings.TrimSpace(w.Spec.Balance)
	if balance == "" {
		balance = workspacev1alpha1.DefaultWalletBalance
	}
	bal, err := walletpkg.Parse(balance)
	if err != nil {
		kubeutil.SetCondition(&status.Conditions, &metav1.Condition{
			Type:               condWalletLedger,
			Status:             metav1.ConditionFalse,
			Reason:             "InvalidBalance",
			Message:            fmt.Sprintf("spec.balance %q is not a decimal amount: %v", w.Spec.Balance, err),
			ObservedGeneration: w.Generation,
		})
		status.Phase = "Invalid"
		return status, nil
	}
	status.Balance = walletpkg.Format(bal)
	status.Available = status.Balance

	var txns workspacev1alpha1.WalletTransactionList
	if err := r.List(ctx, &txns); err != nil {
		return status, fmt.Errorf("list wallet transactions: %w", err)
	}
	credited, debited := "0.00", "0.00"
	ledgerValid := true
	for i := range txns.Items {
		t := &txns.Items[i]
		if t.Spec.Wallet != w.Name {
			continue
		}
		switch t.Spec.Type {
		case workspacev1alpha1.WalletEntryCredit, workspacev1alpha1.WalletEntryRefund:
			next, err := walletpkg.Add(credited, t.Spec.Amount)
			if err != nil {
				ledgerValid = false
				continue
			}
			credited = next
		case workspacev1alpha1.WalletEntryDebit:
			next, err := walletpkg.Add(debited, t.Spec.Amount)
			if err != nil {
				ledgerValid = false
				continue
			}
			debited = next
		}
		if status.LastTransactionAt == nil || t.CreationTimestamp.After(status.LastTransactionAt.Time) {
			status.LastTransaction = t.Name
			status.LastTransactionAt = t.CreationTimestamp.DeepCopy()
		}
	}
	status.TotalCredited = credited
	status.TotalDebited = debited

	kubeutil.SetCondition(&status.Conditions, &metav1.Condition{
		Type:               condWalletFunded,
		Status:             conditionStatus(bal.Sign() > 0),
		Reason:             reasonIf(bal.Sign() > 0, "BalancePositive", "BalanceZero"),
		Message:            fmt.Sprintf("available balance %s %s", status.Balance, currencyOf(w)),
		ObservedGeneration: w.Generation,
	})

	low := false
	if strings.TrimSpace(w.Spec.LowBalanceThreshold) != "" {
		if cmp, err := walletpkg.Cmp(status.Balance, w.Spec.LowBalanceThreshold); err == nil {
			low = cmp < 0
		}
	}
	kubeutil.SetCondition(&status.Conditions, &metav1.Condition{
		Type:               condWalletLow,
		Status:             conditionStatus(low),
		Reason:             reasonIf(low, "BelowThreshold", "AboveThreshold"),
		Message:            lowBalanceMessage(low, w.Spec.LowBalanceThreshold),
		ObservedGeneration: w.Generation,
	})
	kubeutil.SetCondition(&status.Conditions, &metav1.Condition{
		Type:               condWalletSuspended,
		Status:             conditionStatus(w.Spec.Suspended),
		Reason:             reasonIf(w.Spec.Suspended, "SuspendedByPolicy", "NotSuspended"),
		Message:            reasonMessage(w.Spec.Suspended, "purchases are blocked by a platform administrator", "purchases are allowed"),
		ObservedGeneration: w.Generation,
	})
	if !ledgerValid {
		kubeutil.SetCondition(&status.Conditions, &metav1.Condition{
			Type:               condWalletLedger,
			Status:             metav1.ConditionFalse,
			Reason:             "InvalidLedgerEntry",
			Message:            "one or more WalletTransactions carry an unparseable amount; totals are incomplete",
			ObservedGeneration: w.Generation,
		})
	} else {
		kubeutil.SetCondition(&status.Conditions, &metav1.Condition{
			Type:               condWalletLedger,
			Status:             metav1.ConditionTrue,
			Reason:             "LedgerReadable",
			Message:            "every ledger entry parsed",
			ObservedGeneration: w.Generation,
		})
	}

	switch {
	case w.Spec.Suspended:
		status.Phase = workspacev1alpha1.WorkspaceWalletSuspended
	case bal.Sign() == 0:
		status.Phase = workspacev1alpha1.WorkspaceWalletEmpty
	case low:
		status.Phase = workspacev1alpha1.WorkspaceWalletLowBalance
	}
	return status, nil
}

func currencyOf(w *workspacev1alpha1.WorkspaceWallet) string {
	if c := strings.ToUpper(strings.TrimSpace(w.Spec.Currency)); c != "" {
		return c
	}
	return workspacev1alpha1.DefaultWalletCurrency
}

func conditionStatus(ok bool) metav1.ConditionStatus {
	if ok {
		return metav1.ConditionTrue
	}
	return metav1.ConditionFalse
}

func reasonIf(ok bool, yes, no string) string {
	if ok {
		return yes
	}
	return no
}

func reasonMessage(ok bool, yes, no string) string {
	if ok {
		return yes
	}
	return no
}

func lowBalanceMessage(low bool, threshold string) string {
	if low {
		return fmt.Sprintf("available balance is below the %s warning line", threshold)
	}
	if strings.TrimSpace(threshold) == "" {
		return "no low-balance warning is configured"
	}
	return fmt.Sprintf("available balance is at or above the %s warning line", threshold)
}
