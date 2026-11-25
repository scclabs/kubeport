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
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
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
	"github.com/scclabs/kubeport/pkg/poolorder"
	walletpkg "github.com/scclabs/kubeport/pkg/wallet"
)

// ResourcePoolOrderReconciler turns a paid order into a dedicated resource
// group: it chooses idle nodes, labels them into a private pool, creates the
// ResourcePool, and releases the whole thing when the paid period ends.
//
// The order object is the tenancy-safe half of ResourcePool. A workspace
// administrator may create an order because the order carries only commercial
// fields; the node selector, taints and billing mode are decided here and
// never accepted from the buyer. That is the entire point of the split.
type ResourcePoolOrderReconciler struct {
	client.Client
	// Now is injectable so expiry and proration tests do not sleep.
	Now func() time.Time
}

// Condition types owned by the order reconciler.
const (
	condOrderProvisioned = "Provisioned"
	condOrderReleased    = "Released"
	condOrderRefunded    = "Refunded"
)

// orderSettleRetry bounds how long a terminal order waits before retrying the
// release/refund it could not finish. Terminal orders get no further spec
// events, so this timer is what closes a crash window.
const orderSettleRetry = 30 * time.Second

// SetupWithManager registers the order controller.
func (r *ResourcePoolOrderReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.ResourcePoolOrder{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.orderForPool)).
		Watches(&corev1.Node{}, handler.EnqueueRequestsFromMapFunc(r.pendingOrders)).
		Named("resourcepoolorder").
		Complete(r)
}

func (r *ResourcePoolOrderReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// orderForPool maps a generated pool back to its order.
func (r *ResourcePoolOrderReconciler) orderForPool(_ context.Context, obj client.Object) []reconcile.Request {
	name := obj.GetAnnotations()[wellknown.AnnotationPoolOrder]
	if name == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: name}}}
}

// pendingOrders requeues every order that may still be waiting for capacity.
// Node events are infrequent, so enqueueing all in-flight orders is cheaper
// than maintaining a node-to-order index that would need the same rebuild on
// every order change.
func (r *ResourcePoolOrderReconciler) pendingOrders(ctx context.Context, _ client.Object) []reconcile.Request {
	var list workspacev1alpha1.ResourcePoolOrderList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	out := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		switch list.Items[i].Status.Phase {
		case workspacev1alpha1.ResourcePoolOrderPending, workspacev1alpha1.ResourcePoolOrderProvisioning, "":
			out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Name: list.Items[i].Name}})
		}
	}
	return out
}

// Reconcile drives one order through its lifecycle.
func (r *ResourcePoolOrderReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var order workspacev1alpha1.ResourcePoolOrder
	if err := r.Get(ctx, req.NamespacedName, &order); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !order.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &order)
	}

	switch order.Status.Phase {
	case workspacev1alpha1.ResourcePoolOrderCancelled,
		workspacev1alpha1.ResourcePoolOrderExpired,
		workspacev1alpha1.ResourcePoolOrderFailed:
		return r.settleTerminal(ctx, &order)
	}

	if order.Spec.CancelRequested {
		return r.cancel(ctx, &order)
	}

	if order.Status.Phase == workspacev1alpha1.ResourcePoolOrderActive {
		now := r.now()
		if expired(&order, now) {
			return r.expire(ctx, &order, now)
		}
		// A pool deleted out from under a paid reservation is rebuilt from the
		// nodes still carrying its label; the clock keeps running either way.
		var pool workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, types.NamespacedName{Name: order.Status.ResourcePool}, &pool); err != nil {
			if !apierrors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
			return r.provision(ctx, &order)
		}
		return ctrl.Result{RequeueAfter: untilExpiry(&order, now)}, nil
	}
	return r.provision(ctx, &order)
}

// provision selects nodes, creates the pool, and starts the paid clock.
func (r *ResourcePoolOrderReconciler) provision(ctx context.Context, order *workspacev1alpha1.ResourcePoolOrder) (ctrl.Result, error) {
	if kubeutil.AddFinalizer(order, wellknown.FinalizerResourcePoolOrder) {
		if err := r.Update(ctx, order); err != nil {
			return ctrl.Result{}, fmt.Errorf("add order finalizer: %w", err)
		}
		// Metadata changes do not bump generation, so the generation predicate
		// will not deliver another event: requeue explicitly.
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	base := order.DeepCopy()
	now := r.now()

	charged := strings.TrimSpace(order.Spec.Quote.TotalPrice)
	if charged == "" {
		return r.fail(ctx, order, base, "InvalidQuote",
			errors.New("spec.quote.totalPrice is required; create orders through the kubeport API so they are paid before provisioning"))
	}
	if positive, err := walletpkg.Positive(charged); err != nil || !positive {
		return r.fail(ctx, order, base, "InvalidQuote",
			fmt.Errorf("spec.quote.totalPrice %q is not a positive amount", charged))
	}
	if err := poolorder.ValidateRequest(order.Spec.NodeCount, order.Spec.DurationDays); err != nil {
		return r.fail(ctx, order, base, "InvalidRequest", err)
	}
	if strings.TrimSpace(order.Spec.Workspace) == "" {
		return r.fail(ctx, order, base, "InvalidWorkspace", errors.New("spec.workspace is required"))
	}

	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, types.NamespacedName{Name: order.Spec.InstanceType}, &it); err != nil {
		if apierrors.IsNotFound(err) {
			return r.fail(ctx, order, base, "FlavorNotFound",
				fmt.Errorf("instance type %s no longer exists", order.Spec.InstanceType))
		}
		return ctrl.Result{}, err
	}
	if !it.Spec.IsResourceSpec {
		return r.fail(ctx, order, base, "FlavorNotReservable",
			fmt.Errorf("instance type %s is a sliced flavor; only whole-node flavors can be reserved", it.Name))
	}

	if order.Status.ResourcePool == "" {
		order.Status.ResourcePool = poolorder.OrderPoolName(order.Name)
	}
	if order.Status.Wallet == "" {
		order.Status.Wallet = r.walletName(order)
	}
	order.Status.ChargedAmount = charged
	order.Status.Phase = workspacev1alpha1.ResourcePoolOrderProvisioning
	order.Status.Reason = "SelectingNodes"
	order.Status.Message = "choosing idle nodes for the reservation"
	order.Status.ObservedGeneration = order.Generation

	nodes, err := r.reserveNodes(ctx, order, &it)
	if err != nil {
		var capErr *poolorder.CapacityError
		if errors.As(err, &capErr) {
			return r.fail(ctx, order, base, "InsufficientCapacity", err)
		}
		return ctrl.Result{}, err
	}
	order.Status.Nodes = nodes
	// Persist the reserved node list before creating the pool: if the process
	// dies here, the next reconcile of this order can still release exactly
	// the nodes it labeled instead of guessing.
	if err := r.patchStatus(ctx, order, base); err != nil {
		return ctrl.Result{}, err
	}
	base = order.DeepCopy()

	if err := r.ensurePool(ctx, order, &it); err != nil {
		return r.fail(ctx, order, base, "PoolCreateFailed", err)
	}
	if err := r.allowPoolInWorkspace(ctx, order.Spec.Workspace, order.Status.ResourcePool); err != nil {
		if apierrors.IsNotFound(err) {
			return r.fail(ctx, order, base, "WorkspaceNotFound",
				fmt.Errorf("workspace %s no longer exists", order.Spec.Workspace))
		}
		return ctrl.Result{}, err
	}

	if order.Status.StartedAt == nil {
		start := metav1.NewTime(now)
		order.Status.StartedAt = &start
		order.Status.ExpiresAt = &metav1.Time{Time: now.AddDate(0, 0, int(order.Spec.DurationDays))}
	}
	order.Status.Phase = workspacev1alpha1.ResourcePoolOrderActive
	order.Status.Reason = "Reserved"
	order.Status.Message = fmt.Sprintf("%d node(s) reserved in pool %s until %s",
		len(nodes), order.Status.ResourcePool, order.Status.ExpiresAt.UTC().Format(time.RFC3339))
	order.Status.ObservedGeneration = order.Generation
	kubeutil.SetCondition(&order.Status.Conditions, &metav1.Condition{
		Type:               condOrderProvisioned,
		Status:             metav1.ConditionTrue,
		Reason:             "ReservationActive",
		Message:            order.Status.Message,
		ObservedGeneration: order.Generation,
	})
	if err := r.patchStatus(ctx, order, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: untilExpiry(order, now)}, nil
}

// reserveNodes reuses nodes already labeled for this order and fills any gap
// from sellable inventory. Reuse matters: a node that is already ours has the
// pool label, which SelectNodes correctly refuses to hand out again.
func (r *ResourcePoolOrderReconciler) reserveNodes(ctx context.Context, order *workspacev1alpha1.ResourcePoolOrder, it *workspacev1alpha1.InstanceType) ([]string, error) {
	poolName := order.Status.ResourcePool

	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	var pools workspacev1alpha1.ResourcePoolList
	if err := r.List(ctx, &pools); err != nil {
		return nil, fmt.Errorf("list resource pools: %w", err)
	}
	var orders workspacev1alpha1.ResourcePoolOrderList
	if err := r.List(ctx, &orders); err != nil {
		return nil, fmt.Errorf("list resource pool orders: %w", err)
	}
	claimed := map[string]string{}
	for i := range orders.Items {
		other := &orders.Items[i]
		if other.Name == order.Name {
			continue
		}
		switch other.Status.Phase {
		case workspacev1alpha1.ResourcePoolOrderPending,
			workspacev1alpha1.ResourcePoolOrderProvisioning,
			workspacev1alpha1.ResourcePoolOrderActive:
			for _, name := range other.Status.Nodes {
				claimed[name] = other.Name
			}
		}
	}

	reserved := make([]string, 0, order.Spec.NodeCount)
	seen := map[string]bool{}
	for _, name := range order.Status.Nodes {
		if seen[name] {
			continue
		}
		var node corev1.Node
		if err := r.Get(ctx, types.NamespacedName{Name: name}, &node); err != nil {
			continue
		}
		if node.Labels[wellknown.LabelNodePool] != poolName {
			continue
		}
		reserved = append(reserved, name)
		seen[name] = true
	}

	if need := int(order.Spec.NodeCount) - len(reserved); need > 0 {
		picks, err := poolorder.SelectNodes(nodes.Items, pools.Items, claimed, it, int32(need))
		if err != nil {
			return nil, err
		}
		reserved = append(reserved, picks...)
	}
	if int32(len(reserved)) < order.Spec.NodeCount {
		return nil, &poolorder.CapacityError{Needed: order.Spec.NodeCount, Found: int32(len(reserved))}
	}
	sort.Strings(reserved)

	for _, name := range reserved {
		var node corev1.Node
		if err := r.Get(ctx, types.NamespacedName{Name: name}, &node); err != nil {
			return nil, fmt.Errorf("get node %s: %w", name, err)
		}
		if node.Labels[wellknown.LabelNodePool] == poolName {
			continue
		}
		orig := node.DeepCopy()
		if node.Labels == nil {
			node.Labels = map[string]string{}
		}
		node.Labels[wellknown.LabelNodePool] = poolName
		// Moving the node out of the elastic pool is what stops the auto pool
		// from counting capacity that has been sold twice.
		delete(node.Labels, wellknown.LabelAutoPool)
		if err := r.Patch(ctx, &node, client.MergeFrom(orig)); err != nil {
			// A conflict means another order took this node between our list
			// and our patch; surface it so the retry picks a replacement.
			return nil, fmt.Errorf("reserve node %s: %w", name, err)
		}
	}
	return reserved, nil
}

// ensurePool creates the dedicated pool once. A pool that already exists is
// ours because its name is derived from the order name.
func (r *ResourcePoolOrderReconciler) ensurePool(ctx context.Context, order *workspacev1alpha1.ResourcePoolOrder, it *workspacev1alpha1.InstanceType) error {
	name := order.Status.ResourcePool
	var existing workspacev1alpha1.ResourcePool
	err := r.Get(ctx, types.NamespacedName{Name: name}, &existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get resource pool %s: %w", name, err)
	}

	display := strings.TrimSpace(order.Spec.DisplayName)
	if display == "" {
		display = strings.TrimSpace(it.Spec.DisplayName)
	}
	if display == "" {
		display = it.Name
	}
	spec := workspacev1alpha1.ResourcePoolSpec{
		DisplayName: display,
		Mode:        workspacev1alpha1.ResourcePoolModeDedicated,
		NodeSelector: map[string]string{
			wellknown.LabelNodePool: name,
		},
		Taints: []workspacev1alpha1.ResourcePoolTaint{{
			Key:    wellknown.TaintDedicatedPool,
			Value:  order.Spec.Workspace,
			Effect: string(corev1.TaintEffectNoSchedule),
		}},
		BillingMode:           wellknown.BillingSubscription,
		InstanceTypes:         []string{it.Name},
		ReservedForWorkspaces: []string{order.Spec.Workspace},
		RDMAEnabled:           it.Spec.RDMA,
	}
	if order.Spec.Quote.Metric == "gpu-hour" {
		spec.PricePerGPUHour = order.Spec.Quote.UnitPrice
	}

	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{wellknown.LabelWorkspace: order.Spec.Workspace},
			Annotations: map[string]string{
				wellknown.AnnotationPoolOrder: order.Name,
			},
		},
		Spec: spec,
	}
	if err := r.Create(ctx, pool); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create resource pool %s: %w", name, err)
	}
	return nil
}

// allowPoolInWorkspace adds the generated pool to the workspace's allowlist so
// its queues and workloads may select it.
func (r *ResourcePoolOrderReconciler) allowPoolInWorkspace(ctx context.Context, workspace, pool string) error {
	var ws workspacev1alpha1.Workspace
	if err := r.Get(ctx, types.NamespacedName{Name: workspace}, &ws); err != nil {
		return err
	}
	for _, p := range ws.Spec.ResourcePools {
		if p == pool {
			return nil
		}
	}
	orig := ws.DeepCopy()
	ws.Spec.ResourcePools = append(ws.Spec.ResourcePools, pool)
	sort.Strings(ws.Spec.ResourcePools)
	if err := r.Patch(ctx, &ws, client.MergeFrom(orig)); err != nil {
		return fmt.Errorf("add pool %s to workspace %s: %w", pool, workspace, err)
	}
	return nil
}

func (r *ResourcePoolOrderReconciler) removePoolFromWorkspace(ctx context.Context, workspace, pool string) error {
	var ws workspacev1alpha1.Workspace
	if err := r.Get(ctx, types.NamespacedName{Name: workspace}, &ws); err != nil {
		return client.IgnoreNotFound(err)
	}
	kept := make([]string, 0, len(ws.Spec.ResourcePools))
	for _, p := range ws.Spec.ResourcePools {
		if p != pool {
			kept = append(kept, p)
		}
	}
	if len(kept) == len(ws.Spec.ResourcePools) {
		return nil
	}
	orig := ws.DeepCopy()
	ws.Spec.ResourcePools = kept
	if err := r.Patch(ctx, &ws, client.MergeFrom(orig)); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("remove pool %s from workspace %s: %w", pool, workspace, err)
	}
	return nil
}

// fail marks the order failed and settles it. The status write comes first so
// the user sees the failure immediately; settleTerminal then releases and
// refunds, and is idempotent if it is retried.
func (r *ResourcePoolOrderReconciler) fail(ctx context.Context, order, base *workspacev1alpha1.ResourcePoolOrder, reason string, cause error) (ctrl.Result, error) {
	order.Status.Phase = workspacev1alpha1.ResourcePoolOrderFailed
	order.Status.Reason = reason
	order.Status.Message = cause.Error()
	order.Status.ObservedGeneration = order.Generation
	kubeutil.SetCondition(&order.Status.Conditions, &metav1.Condition{
		Type:               condOrderProvisioned,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            cause.Error(),
		ObservedGeneration: order.Generation,
	})
	if err := r.patchStatus(ctx, order, base); err != nil {
		return ctrl.Result{}, err
	}
	return r.settleTerminal(ctx, order)
}

// cancel releases the reservation and refunds the unused portion.
func (r *ResourcePoolOrderReconciler) cancel(ctx context.Context, order *workspacev1alpha1.ResourcePoolOrder) (ctrl.Result, error) {
	base := order.DeepCopy()
	order.Status.Phase = workspacev1alpha1.ResourcePoolOrderCancelled
	order.Status.Reason = "CancelledByUser"
	order.Status.Message = "the buyer released this reservation"
	order.Status.ObservedGeneration = order.Generation
	kubeutil.SetCondition(&order.Status.Conditions, &metav1.Condition{
		Type:               condOrderProvisioned,
		Status:             metav1.ConditionFalse,
		Reason:             "Cancelled",
		Message:            order.Status.Message,
		ObservedGeneration: order.Generation,
	})
	if err := r.patchStatus(ctx, order, base); err != nil {
		return ctrl.Result{}, err
	}
	return r.settleTerminal(ctx, order)
}

// expire ends a reservation whose paid period has run out. Expiry never
// refunds: the time was made available for the whole period.
func (r *ResourcePoolOrderReconciler) expire(ctx context.Context, order *workspacev1alpha1.ResourcePoolOrder, now time.Time) (ctrl.Result, error) {
	base := order.DeepCopy()
	order.Status.Phase = workspacev1alpha1.ResourcePoolOrderExpired
	order.Status.Reason = "ReservationExpired"
	order.Status.Message = fmt.Sprintf("the paid period ended at %s", now.UTC().Format(time.RFC3339))
	order.Status.ObservedGeneration = order.Generation
	kubeutil.SetCondition(&order.Status.Conditions, &metav1.Condition{
		Type:               condOrderProvisioned,
		Status:             metav1.ConditionFalse,
		Reason:             "Expired",
		Message:            order.Status.Message,
		ObservedGeneration: order.Generation,
	})
	if err := r.patchStatus(ctx, order, base); err != nil {
		return ctrl.Result{}, err
	}
	return r.settleTerminal(ctx, order)
}

// settleTerminal releases resources and applies the phase's refund policy.
// Every step is idempotent, so a terminal order can be retried until it is
// fully settled.
func (r *ResourcePoolOrderReconciler) settleTerminal(ctx context.Context, order *workspacev1alpha1.ResourcePoolOrder) (ctrl.Result, error) {
	base := order.DeepCopy()

	if err := r.release(ctx, order); err != nil {
		return ctrl.Result{}, err
	}

	amount := "0.00"
	switch order.Status.Phase {
	case workspacev1alpha1.ResourcePoolOrderFailed:
		amount = order.Status.ChargedAmount
	case workspacev1alpha1.ResourcePoolOrderCancelled:
		amount = r.cancelRefund(order, r.now())
	}
	if amount != "0.00" {
		refunded, err := r.refund(ctx, order, amount, terminalReason(order.Status.Phase))
		if err != nil {
			return ctrl.Result{}, err
		}
		if refunded != "0.00" {
			order.Status.RefundedAmount = refunded
			kubeutil.SetCondition(&order.Status.Conditions, &metav1.Condition{
				Type:               condOrderRefunded,
				Status:             metav1.ConditionTrue,
				Reason:             "Refunded",
				Message:            fmt.Sprintf("refunded %s %s", refunded, order.Spec.Quote.Currency),
				ObservedGeneration: order.Generation,
			})
		}
	}

	kubeutil.SetCondition(&order.Status.Conditions, &metav1.Condition{
		Type:               condOrderReleased,
		Status:             metav1.ConditionTrue,
		Reason:             "Released",
		Message:            "reserved nodes and the generated pool were released",
		ObservedGeneration: order.Generation,
	})
	if err := r.patchStatus(ctx, order, base); err != nil {
		return ctrl.Result{}, err
	}

	done := kubeutil.IsConditionTrue(order.Status.Conditions, condOrderReleased)
	if amount != "0.00" {
		done = done && kubeutil.IsConditionTrue(order.Status.Conditions, condOrderRefunded)
	}
	if done {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: orderSettleRetry}, nil
}

// release removes the pool, the workspace allowlist entry, and this order's
// node labels. Node taints are stripped by the pool's own finalizer.
func (r *ResourcePoolOrderReconciler) release(ctx context.Context, order *workspacev1alpha1.ResourcePoolOrder) error {
	poolName := order.Status.ResourcePool
	if poolName != "" {
		var pool workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, types.NamespacedName{Name: poolName}, &pool); err == nil {
			if pool.Annotations[wellknown.AnnotationPoolOrder] == order.Name {
				if err := r.Delete(ctx, &pool); err != nil && !apierrors.IsNotFound(err) {
					return fmt.Errorf("delete resource pool %s: %w", poolName, err)
				}
			}
		} else if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get resource pool %s: %w", poolName, err)
		}
		if err := r.removePoolFromWorkspace(ctx, order.Spec.Workspace, poolName); err != nil {
			return err
		}
	}

	for _, name := range order.Status.Nodes {
		var node corev1.Node
		if err := r.Get(ctx, types.NamespacedName{Name: name}, &node); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return fmt.Errorf("get node %s: %w", name, err)
		}
		if node.Labels[wellknown.LabelNodePool] != poolName {
			continue
		}
		orig := node.DeepCopy()
		delete(node.Labels, wellknown.LabelNodePool)
		// Removing the label wakes the hardware probe, which re-labels the
		// node for its elastic pool once the dedicated taint is gone.
		if err := r.Patch(ctx, &node, client.MergeFrom(orig)); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("release node %s: %w", name, err)
		}
	}
	return nil
}

// finalize runs when an administrator deletes an order outright. It refunds
// the same way a cancellation would, so deleting is never a way to skip the
// customer's money.
func (r *ResourcePoolOrderReconciler) finalize(ctx context.Context, order *workspacev1alpha1.ResourcePoolOrder) (ctrl.Result, error) {
	switch order.Status.Phase {
	case workspacev1alpha1.ResourcePoolOrderPending,
		workspacev1alpha1.ResourcePoolOrderProvisioning,
		workspacev1alpha1.ResourcePoolOrderActive:
		amount := order.Status.ChargedAmount
		if order.Status.Phase == workspacev1alpha1.ResourcePoolOrderActive {
			amount = r.cancelRefund(order, r.now())
		}
		if amount != "" && amount != "0.00" {
			if _, err := r.refund(ctx, order, amount, "order deleted"); err != nil {
				return ctrl.Result{}, err
			}
		}
	}
	if err := r.release(ctx, order); err != nil {
		return ctrl.Result{}, err
	}
	if kubeutil.RemoveFinalizer(order, wellknown.FinalizerResourcePoolOrder) {
		if err := r.Update(ctx, order); err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("remove order finalizer: %w", err)
		}
	}
	return ctrl.Result{}, nil
}

// refund credits the order's wallet exactly once and records a ledger entry.
//
// The amount is frozen in an annotation before the wallet is touched, and the
// wallet write carries an applied-entry map under one resourceVersion, so a
// retry after a crash cannot pay twice.
func (r *ResourcePoolOrderReconciler) refund(ctx context.Context, order *workspacev1alpha1.ResourcePoolOrder, amount, reason string) (string, error) {
	amount = strings.TrimSpace(amount)
	if amount == "" {
		return "0.00", nil
	}
	positive, err := walletpkg.Positive(amount)
	if err != nil {
		return "", fmt.Errorf("refund amount %q: %w", amount, err)
	}
	if !positive {
		return "0.00", nil
	}

	if frozen := strings.TrimSpace(order.Annotations[wellknown.AnnotationOrderRefund]); frozen != "" {
		amount = frozen
	} else {
		orig := order.DeepCopy()
		if order.Annotations == nil {
			order.Annotations = map[string]string{}
		}
		order.Annotations[wellknown.AnnotationOrderRefund] = amount
		if err := r.Patch(ctx, order, client.MergeFrom(orig)); err != nil {
			return "", fmt.Errorf("record refund amount: %w", err)
		}
	}

	walletName := order.Status.Wallet
	if walletName == "" {
		walletName = r.walletName(order)
	}
	entryID := "refund-" + order.Name

	var res walletpkg.ApplyResult
	var owner, currency string
	appliedOK := false
	for attempt := 0; attempt < 5; attempt++ {
		var w workspacev1alpha1.WorkspaceWallet
		if err := r.Get(ctx, types.NamespacedName{Name: walletName}, &w); err != nil {
			return "", fmt.Errorf("get wallet %s for refund: %w", walletName, err)
		}
		owner = w.Spec.Owner
		currency = w.Spec.Currency
		out, next, err := walletpkg.Apply(
			w.Spec.Balance,
			walletpkg.DecodeApplied(w.Annotations[wellknown.AnnotationWalletApplied]),
			walletpkg.Entry{ID: entryID, Type: walletpkg.Refund, Amount: amount},
		)
		if err != nil {
			return "", fmt.Errorf("apply refund to wallet %s: %w", walletName, err)
		}
		res = out
		if out.AlreadyApplied {
			appliedOK = true
			break
		}
		if w.Annotations == nil {
			w.Annotations = map[string]string{}
		}
		w.Annotations[wellknown.AnnotationWalletApplied] = walletpkg.EncodeApplied(next)
		w.Spec.Balance = out.Balance
		if err := r.Update(ctx, &w); err != nil {
			if apierrors.IsConflict(err) {
				continue
			}
			return "", fmt.Errorf("credit wallet %s: %w", walletName, err)
		}
		appliedOK = true
		break
	}
	if !appliedOK {
		return "", fmt.Errorf("wallet %s kept changing; refund not applied", walletName)
	}

	txn := &workspacev1alpha1.WalletTransaction{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "wtx-refund-" + order.Name,
			Labels:      map[string]string{wellknown.LabelWorkspace: order.Spec.Workspace},
			Annotations: map[string]string{wellknown.AnnotationPoolOrder: order.Name},
		},
		Spec: workspacev1alpha1.WalletTransactionSpec{
			Wallet:        walletName,
			Workspace:     order.Spec.Workspace,
			Owner:         owner,
			Type:          workspacev1alpha1.WalletEntryRefund,
			Amount:        amount,
			Currency:      currency,
			BalanceBefore: res.BalanceBefore,
			BalanceAfter:  res.Balance,
			EntryID:       entryID,
			Reason:        reason,
			Operator:      "system",
			OrderRef:      order.Name,
		},
	}
	if err := r.Create(ctx, txn); err != nil && !apierrors.IsAlreadyExists(err) {
		return "", fmt.Errorf("record refund transaction: %w", err)
	}
	return amount, nil
}

// cancelRefund prorates an active reservation down to whole remaining hours
// and refunds a reservation that never started in full.
func (r *ResourcePoolOrderReconciler) cancelRefund(order *workspacev1alpha1.ResourcePoolOrder, now time.Time) string {
	charged := strings.TrimSpace(order.Status.ChargedAmount)
	if charged == "" {
		charged = strings.TrimSpace(order.Spec.Quote.TotalPrice)
	}
	if charged == "" {
		return "0.00"
	}
	if order.Status.StartedAt == nil {
		return charged
	}
	if order.Status.ExpiresAt == nil {
		return "0.00"
	}
	hoursPerDay := int64(order.Spec.Quote.HoursPerDay)
	if hoursPerDay <= 0 {
		hoursPerDay = poolorder.HoursPerDay
	}
	totalHours := hoursPerDay * int64(order.Spec.DurationDays)
	remaining := int64(order.Status.ExpiresAt.Sub(now).Hours())
	if remaining < 0 {
		remaining = 0
	}
	amount, err := poolorder.ProratedRefund(charged, totalHours, remaining)
	if err != nil {
		return "0.00"
	}
	return amount
}

func (r *ResourcePoolOrderReconciler) walletName(order *workspacev1alpha1.ResourcePoolOrder) string {
	if order.Spec.Payer == workspacev1alpha1.ResourcePoolOrderPayerMember && strings.TrimSpace(order.Spec.PayerName) != "" {
		return walletpkg.WalletName(order.Spec.Workspace, order.Spec.PayerName)
	}
	return walletpkg.WalletName(order.Spec.Workspace, "")
}

func (r *ResourcePoolOrderReconciler) patchStatus(ctx context.Context, order, base *workspacev1alpha1.ResourcePoolOrder) error {
	if apiequality.Semantic.DeepEqual(base.Status, order.Status) {
		return nil
	}
	if err := r.Status().Patch(ctx, order, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch order status: %w", err)
	}
	return nil
}

func expired(order *workspacev1alpha1.ResourcePoolOrder, now time.Time) bool {
	return order.Status.ExpiresAt != nil && !now.Before(order.Status.ExpiresAt.Time)
}

func untilExpiry(order *workspacev1alpha1.ResourcePoolOrder, now time.Time) time.Duration {
	if order.Status.ExpiresAt == nil {
		return orderSettleRetry
	}
	d := order.Status.ExpiresAt.Sub(now)
	if d <= 0 {
		return time.Second
	}
	if d > 6*time.Hour {
		return 6 * time.Hour
	}
	return d
}

func terminalReason(phase string) string {
	switch phase {
	case workspacev1alpha1.ResourcePoolOrderCancelled:
		return "order cancelled"
	case workspacev1alpha1.ResourcePoolOrderFailed:
		return "order failed and was refunded"
	default:
		return "order settled"
	}
}
