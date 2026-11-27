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
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/capacity"
	"github.com/scclabs/kubeport/pkg/kubeutil"
	"github.com/scclabs/kubeport/pkg/nodealloc"
)

// ResourcePoolReconciler projects real node capacity into pool status,
// handles declarative spec.autoAllocate idle-node claims, and enforces physical
// taint isolation for dedicated workspace pools.
type ResourcePoolReconciler struct {
	client.Client
	// Now is injectable for deterministic tidal schedule tests.
	Now func() time.Time
}

const (
	// condCapacity is the condition describing node inventory health.
	condCapacity = "CapacityObserved"
	// condTidalWindow reports whether a Tidal pool is currently open for scheduling.
	condTidalWindow = "TidalWindowOpen"
	// condPoolDrained reports whether a Tidal pool is completely drained for node handoff.
	condPoolDrained = "PoolDrained"
)

func (r *ResourcePoolReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// SetupWithManager registers the pool controller plus node and pod watches.
func (r *ResourcePoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &corev1.Pod{}, "spec.nodeName", func(obj client.Object) []string {
		pod, ok := obj.(*corev1.Pod)
		if !ok || pod.Spec.NodeName == "" {
			return nil
		}
		return []string{pod.Spec.NodeName}
	}); err != nil {
		return fmt.Errorf("index pods by spec.nodeName: %w", err)
	}
	deletionTransition := predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			return e.ObjectOld != nil && e.ObjectNew != nil &&
				e.ObjectOld.GetDeletionTimestamp().IsZero() &&
				!e.ObjectNew.GetDeletionTimestamp().IsZero()
		},
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.ResourcePool{}, builder.WithPredicates(predicate.Or(predicate.GenerationChangedPredicate{}, deletionTransition))).
		Watches(&corev1.Node{}, handler.EnqueueRequestsFromMapFunc(r.poolsForNode)).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.poolsForPod)).
		Named("resourcepool").
		Complete(r)
}

// poolsForPod enqueues every pool affected by the pod's node, plus any
// AutoAllocate pool still short of its requested nodeCount.
func (r *ResourcePoolReconciler) poolsForPod(ctx context.Context, obj client.Object) []reconcile.Request {
	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return nil
	}
	seen := map[string]struct{}{}
	var out []reconcile.Request
	add := func(name string) {
		if _, dup := seen[name]; dup {
			return
		}
		seen[name] = struct{}{}
		out = append(out, reconcile.Request{NamespacedName: client.ObjectKey{Name: name}})
	}
	if pod.Spec.NodeName != "" {
		var node corev1.Node
		if err := r.Get(ctx, client.ObjectKey{Name: pod.Spec.NodeName}, &node); err == nil {
			for _, req := range r.poolsForNode(ctx, &node) {
				add(req.Name)
			}
		}
	}
	var pools workspacev1alpha1.ResourcePoolList
	if err := r.List(ctx, &pools); err == nil {
		for i := range pools.Items {
			p := &pools.Items[i]
			if p.Spec.AutoAllocate != nil && int32(len(p.Status.AllocatedNodes)) < p.Spec.AutoAllocate.NodeCount {
				add(p.Name)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// poolsForNode enqueues every pool whose effective selector matches node, whose
// managed taints or allocated-node ownership reference node, or that is an
// auto-managed / under-provisioned pool.
func (r *ResourcePoolReconciler) poolsForNode(ctx context.Context, obj client.Object) []reconcile.Request {
	node, ok := obj.(*corev1.Node)
	if !ok {
		return nil
	}
	var pools workspacev1alpha1.ResourcePoolList
	if err := r.List(ctx, &pools); err != nil {
		return nil
	}
	managed := parseManagedPoolTaints(node.Annotations[wellknown.AnnotationManagedPoolTaints])
	out := make([]reconcile.Request, 0, len(pools.Items))
	for i := range pools.Items {
		p := &pools.Items[i]
		eff := kubeutil.EffectivePoolSpec(p)
		sel := labels.SelectorFromSet(eff.NodeSelector)
		_, ownsTaint := managed[p.Name]
		ownsLabel := node.Labels[wellknown.LabelNodePool] == p.Name
		allocated := slices.Contains(p.Status.AllocatedNodes, node.Name)
		autoShrink := p.Annotations[wellknown.AnnotationAutoManaged] == "true" && p.Status.TotalNodes > 0
		pendingAutoAlloc := p.Spec.AutoAllocate != nil && int32(len(p.Status.AllocatedNodes)) < p.Spec.AutoAllocate.NodeCount
		if sel.Matches(labels.Set(node.Labels)) || ownsTaint || ownsLabel || allocated || autoShrink || pendingAutoAlloc {
			out = append(out, reconcile.Request{NamespacedName: client.ObjectKey{Name: p.Name}})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Reconcile enforces dedicated pool isolation, runs AutoAllocate idle-node claims
// when requested, and recomputes pool capacity from matching nodes.
func (r *ResourcePoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var pool workspacev1alpha1.ResourcePool
	if err := r.Get(ctx, req.NamespacedName, &pool); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := pool.DeepCopy()

	if !pool.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.cleanup(ctx, &pool, base)
	}

	// Dedicated workspace pools must declare a non-empty nodeSelector or autoAllocate
	// so they never accidentally claim and taint the entire cluster.
	if len(pool.Spec.ReservedForWorkspaces) > 0 && len(pool.Spec.NodeSelector) == 0 && pool.Spec.AutoAllocate == nil {
		if err := r.releasePoolOwnership(ctx, &pool, &base); err != nil {
			return ctrl.Result{}, err
		}
		clearInvalidPoolStatus(&pool, "SelectorRequired", "nodeSelector or autoAllocate is required when reservedForWorkspaces is set")
		if err := r.Status().Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("patch resourcepool status: %w", err)
		}
		return ctrl.Result{}, nil
	}
	if kubeutil.IsTidalPool(&pool) && len(pool.Spec.NodeSelector) == 0 {
		if err := r.releasePoolOwnership(ctx, &pool, &base); err != nil {
			return ctrl.Result{}, err
		}
		clearInvalidPoolStatus(&pool, "SelectorRequired", "nodeSelector is required for Tidal ResourcePool")
		if err := r.Status().Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("patch resourcepool status: %w", err)
		}
		return ctrl.Result{}, nil
	}
	if kubeutil.IsTidalPool(&pool) && pool.Spec.AutoAllocate != nil && !kubeutil.PoolAllowsAutoAllocate(&pool) {
		if err := r.releasePoolOwnership(ctx, &pool, &base); err != nil {
			return ctrl.Result{}, err
		}
		clearInvalidPoolStatus(&pool, "AutoAllocateDisallowed", "autoAllocate is disallowed on Tidal ResourcePool unless availability.allowAutoAllocate is true")
		if err := r.Status().Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("patch resourcepool status: %w", err)
		}
		return ctrl.Result{}, nil
	}

	var allocErr error
	var invalidAllocMsg string
	var allocatedNames []string
	if pool.Spec.AutoAllocate != nil {
		allocatedNames, invalidAllocMsg, allocErr = r.reconcileAutoAllocate(ctx, &pool)
		if invalidAllocMsg != "" {
			if err := r.releasePoolOwnership(ctx, &pool, &base); err != nil {
				return ctrl.Result{}, err
			}
			pool.Status.Phase = "Invalid"
			pool.Status.TotalNodes = 0
			pool.Status.HealthyNodes = 0
			pool.Status.TotalGPU = 0
			pool.Status.AllocatedGPU = 0
			pool.Status.FreeGPU = 0
			pool.Status.AllocatedNodes = nil
			pool.Status.ObservedGeneration = pool.Generation
			kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
				Type:               condCapacity,
				Status:             metav1.ConditionFalse,
				Reason:             "InvalidAutoAllocate",
				Message:            invalidAllocMsg,
				ObservedGeneration: pool.Generation,
			})
			if err := r.Status().Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("patch resourcepool status: %w", err)
			}
			return ctrl.Result{}, nil
		}
		var capErr *nodealloc.CapacityError
		if allocErr != nil && !errors.As(allocErr, &capErr) {
			return ctrl.Result{}, allocErr
		}
	} else if len(pool.Status.AllocatedNodes) > 0 {
		// If AutoAllocate was removed cleanly, release any previous auto-allocated node labels.
		if err := r.cleanupPoolTaints(ctx, pool.Name); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.cleanupAutoAllocatedLabels(ctx, pool.Name); err != nil {
			return ctrl.Result{}, err
		}
	}

	eff := kubeutil.EffectivePoolSpec(&pool)
	isTidal := kubeutil.IsTidalPool(&pool)
	sel := labels.SelectorFromSet(eff.NodeSelector)

	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return ctrl.Result{}, fmt.Errorf("list nodes: %w", err)
	}

	matchedNodes := make([]*corev1.Node, 0, len(nodes.Items))
	matchedSet := make(map[string]bool)
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if !sel.Matches(labels.Set(node.Labels)) {
			continue
		}
		matchedNodes = append(matchedNodes, node)
		matchedSet[node.Name] = true
	}

	var activeDrainingCount int32
	if isTidal && len(matchedSet) > 0 {
		cnt, err := r.countDrainingWorkloads(ctx, matchedSet)
		if err != nil {
			return ctrl.Result{}, err
		}
		activeDrainingCount = cnt
	}

	eval := kubeutil.EvaluateTidalAvailability(pool.Spec.Availability, r.now(), int32(len(matchedNodes)), activeDrainingCount)

	if isTidal && eval.WindowOpen {
		for _, node := range matchedNodes {
			if nodealloc.NodeHasTaintKey(node, wellknown.TaintTidalDraining) {
				if err := r.stripTaintKeyFromNode(ctx, node, wellknown.TaintTidalDraining); err != nil {
					return ctrl.Result{}, err
				}
			}
			warmingReady := !nodealloc.NodeHasTaintKey(node, wellknown.TaintNodeWarming) || nodealloc.NodeWarmingReady(node, &pool)
			if nodealloc.NodeHasTaintKey(node, wellknown.TaintNodeWarming) && warmingReady {
				if err := r.stripTaintKeyFromNode(ctx, node, wellknown.TaintNodeWarming); err != nil {
					return ctrl.Result{}, err
				}
			}
			if warmingReady && node.Spec.Unschedulable && node.Annotations[wellknown.AnnotationTidalCordoned] == pool.Name {
				if err := r.setTidalCordonOnNode(ctx, node, pool.Name, false); err != nil {
					return ctrl.Result{}, err
				}
			}
		}
	} else if isTidal && (eval.State == workspacev1alpha1.ResourcePoolAvailabilityStateDraining ||
		eval.State == workspacev1alpha1.ResourcePoolAvailabilityStateDrained) {
		for _, node := range matchedNodes {
			if !node.Spec.Unschedulable {
				if err := r.setTidalCordonOnNode(ctx, node, pool.Name, true); err != nil {
					return ctrl.Result{}, err
				}
			}
		}
	}

	wantTaints := append([]workspacev1alpha1.ResourcePoolTaint(nil), eff.Taints...)
	if isTidal && (eval.State == workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain ||
		eval.State == workspacev1alpha1.ResourcePoolAvailabilityStateDraining ||
		eval.State == workspacev1alpha1.ResourcePoolAvailabilityStateDrained) {
		wantTaints = append(wantTaints, workspacev1alpha1.ResourcePoolTaint{
			Key:    wellknown.TaintTidalDraining,
			Value:  pool.Name,
			Effect: string(corev1.TaintEffectNoSchedule),
		})
	}

	hasManagedTaints := len(eff.NodeSelector) > 0 && (len(wantTaints) > 0 || isTidal)
	if hasManagedTaints && kubeutil.AddFinalizer(&pool, wellknown.FinalizerResourcePool) {
		if err := r.Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add resourcepool finalizer: %w", err)
		}
		base = pool.DeepCopy()
	}

	if len(eff.NodeSelector) > 0 {
		if err := r.syncNodeTaintsAndLabels(ctx, &pool, wantTaints, sel, nodes.Items); err != nil {
			return ctrl.Result{}, err
		}
	} else if kubeutil.HasFinalizer(&pool, wellknown.FinalizerResourcePool) {
		if err := r.cleanupPoolTaints(ctx, pool.Name); err != nil {
			return ctrl.Result{}, err
		}
	}

	isOnDemandPool := capacity.EffectivePoolProvisioning(&pool) == wellknown.ProvisioningOnDemand
	var total, healthy, totalGPU, schedulableNodes, schedulableGPU, schedulableFreeGPU, reclaimableSpotGPU, allocated int32
	var nodeSlots []workspacev1alpha1.ResourcePoolNodeSlot
	var hasWarmingNodes bool
	for _, node := range matchedNodes {
		total++
		ready := nodealloc.NodeReady(node)
		if ready {
			healthy++
		}
		gpu := nodealloc.NodeGPUCount(node)
		totalGPU += gpu
		allocStats := inspectNodeAllocation(ctx, r.Client, node, isOnDemandPool)
		allocated += allocStats.allocGPU
		warming := nodealloc.NodeHasTaintKey(node, wellknown.TaintNodeWarming)
		draining := nodealloc.NodeHasTaintKey(node, wellknown.TaintTidalDraining)
		if warming {
			hasWarmingNodes = true
		}
		if ready && !node.Spec.Unschedulable && !warming && !draining {
			schedulableNodes++
			schedulableGPU += gpu
			availGPU := max(gpu-allocStats.allocGPU, 0)
			schedulableFreeGPU += availGPU
			reclaimableSpotGPU += allocStats.reclaimGPU

			totalCPU := int32(nodealloc.NodeResource(node, corev1.ResourceCPU))
			totalMemGiB := int32(nodealloc.NodeResource(node, corev1.ResourceMemory) / (1 << 30))
			slot := workspacev1alpha1.ResourcePoolNodeSlot{
				Node:               node.Name,
				TotalCPU:           totalCPU,
				TotalMemoryGiB:     totalMemGiB,
				FreeGPU:            availGPU,
				ReclaimableSpotGPU: allocStats.reclaimGPU,
			}
			if totalCPU > 0 {
				slot.FreeCPU = max(totalCPU-allocStats.usedCPU, 0)
				slot.ReclaimableSpotCPU = allocStats.reclaimCPU
			}
			if totalMemGiB > 0 {
				slot.FreeMemoryGiB = max(totalMemGiB-allocStats.usedMemGiB, 0)
				slot.ReclaimableSpotMemoryGiB = allocStats.reclaimMemGiB
			}
			nodeSlots = append(nodeSlots, slot)
		}
	}
	sort.Slice(nodeSlots, func(i, j int) bool {
		return nodeSlots[i].Node < nodeSlots[j].Node
	})

	if err := r.ensureHardwareInstanceTypes(ctx, matchedNodes); err != nil {
		return ctrl.Result{}, err
	}
	if pool.Spec.AutoAllocate != nil && len(matchedNodes) > 0 {
		if err := r.syncAutoPoolInstanceTypes(ctx, &pool, matchedNodes, &base); err != nil {
			return ctrl.Result{}, err
		}
	}

	free := schedulableFreeGPU
	if free < 0 {
		free = 0
	}
	if isTidal && !eval.WindowOpen {
		schedulableNodes = 0
		schedulableGPU = 0
		free = 0
		reclaimableSpotGPU = 0
		nodeSlots = nil
	}
	pool.Status.TotalNodes = total
	pool.Status.HealthyNodes = healthy
	pool.Status.TotalGPU = totalGPU
	pool.Status.AllocatedGPU = allocated
	pool.Status.FreeGPU = free
	pool.Status.ReclaimableSpotGPU = reclaimableSpotGPU
	pool.Status.AllocatedNodes = allocatedNames
	pool.Status.NodeSlots = nodeSlots
	pool.Status.SchedulableNodes = schedulableNodes
	pool.Status.SchedulableGPU = schedulableGPU
	pool.Status.DrainingWorkloads = activeDrainingCount
	pool.Status.ObservedGeneration = pool.Generation

	var capErr *nodealloc.CapacityError
	switch {
	case errors.As(allocErr, &capErr):
		pool.Status.Phase = wellknown.PhasePending
		if total > 0 {
			pool.Status.Phase = "Degraded"
		}
		pool.Status.AvailabilityState = workspacev1alpha1.ResourcePoolAvailabilityStateOnline
		pool.Status.NextTransitionAt = nil
		kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
			Type:               condCapacity,
			Status:             metav1.ConditionFalse,
			Reason:             "InsufficientCapacity",
			Message:            allocErr.Error(),
			ObservedGeneration: pool.Generation,
		})
	case isTidal:
		pool.Status.AvailabilityState = eval.State
		if eval.NextTransitionAt != nil {
			nt := metav1.NewTime(*eval.NextTransitionAt)
			pool.Status.NextTransitionAt = &nt
		} else {
			pool.Status.NextTransitionAt = nil
		}
		switch eval.State {
		case workspacev1alpha1.ResourcePoolAvailabilityStateOnline:
			pool.Status.Phase = wellknown.PhaseRunning
			if healthy < total || schedulableNodes == 0 {
				pool.Status.Phase = "Degraded"
			}
			kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
				Type:               condCapacity,
				Status:             metav1.ConditionTrue,
				Reason:             "Observed",
				Message:            fmt.Sprintf("%d nodes (%d schedulable), %d GPUs (%d free)", total, schedulableNodes, totalGPU, free),
				ObservedGeneration: pool.Generation,
			})
		case workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain, workspacev1alpha1.ResourcePoolAvailabilityStateDraining:
			pool.Status.Phase = wellknown.PhaseDraining
			kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
				Type:               condCapacity,
				Status:             metav1.ConditionTrue,
				Reason:             "TidalDraining",
				Message:            eval.Message,
				ObservedGeneration: pool.Generation,
			})
		case workspacev1alpha1.ResourcePoolAvailabilityStateDrained:
			pool.Status.Phase = wellknown.PhaseDraining
			kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
				Type:               condCapacity,
				Status:             metav1.ConditionTrue,
				Reason:             "PoolDrained",
				Message:            eval.Message,
				ObservedGeneration: pool.Generation,
			})
		default:
			pool.Status.Phase = wellknown.PhaseOffline
			kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
				Type:               condCapacity,
				Status:             metav1.ConditionTrue,
				Reason:             "TidalOffline",
				Message:            eval.Message,
				ObservedGeneration: pool.Generation,
			})
		}

		winStatus := metav1.ConditionFalse
		if eval.WindowOpen {
			winStatus = metav1.ConditionTrue
		}
		kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
			Type:               condTidalWindow,
			Status:             winStatus,
			Reason:             eval.Reason,
			Message:            eval.Message,
			ObservedGeneration: pool.Generation,
		})

		drainedReady := eval.Drained && !eval.WindowOpen
		drainedStatus := metav1.ConditionFalse
		drainedReason := "WorkloadsActive"
		switch {
		case drainedReady:
			drainedStatus = metav1.ConditionTrue
			drainedReason = "Drained"
		case eval.WindowOpen:
			drainedReason = "WindowOpen"
		}
		kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
			Type:               condPoolDrained,
			Status:             drainedStatus,
			Reason:             drainedReason,
			Message:            eval.Message,
			ObservedGeneration: pool.Generation,
		})
	default:
		pool.Status.AvailabilityState = workspacev1alpha1.ResourcePoolAvailabilityStateOnline
		pool.Status.NextTransitionAt = nil
		kubeutil.RemoveCondition(&pool.Status.Conditions, condTidalWindow)
		kubeutil.RemoveCondition(&pool.Status.Conditions, condPoolDrained)
		pool.Status.Phase = wellknown.PhaseRunning
		if healthy < total {
			pool.Status.Phase = "Degraded"
		}
		if total == 0 {
			pool.Status.Phase = wellknown.PhasePending
		}
		kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
			Type:               condCapacity,
			Status:             metav1.ConditionTrue,
			Reason:             "Observed",
			Message:            fmt.Sprintf("%d nodes, %d GPUs, %d free", total, totalGPU, free),
			ObservedGeneration: pool.Generation,
		})
	}

	if err := r.Status().Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, fmt.Errorf("patch resourcepool status: %w", err)
	}
	if !hasManagedTaints && kubeutil.HasFinalizer(&pool, wellknown.FinalizerResourcePool) {
		metaBase := pool.DeepCopy()
		kubeutil.RemoveFinalizer(&pool, wellknown.FinalizerResourcePool)
		if err := r.Patch(ctx, &pool, client.MergeFrom(metaBase)); err != nil {
			return ctrl.Result{}, fmt.Errorf("remove resourcepool finalizer: %w", err)
		}
	}
	if isTidal {
		if requeue := tidalRequeueInterval(eval, r.now(), hasWarmingNodes); requeue > 0 {
			return ctrl.Result{RequeueAfter: requeue}, nil
		}
	}
	return ctrl.Result{}, nil
}

func (r *ResourcePoolReconciler) reconcileAutoAllocate(
	ctx context.Context,
	pool *workspacev1alpha1.ResourcePool,
) (owned []string, invalidMsg string, err error) {
	aa := pool.Spec.AutoAllocate
	if aa.NodeCount < 1 {
		return nil, "autoAllocate.nodeCount must be >= 1", nil
	}
	if strings.TrimSpace(aa.InstanceType) == "" {
		return nil, "autoAllocate.instanceType is required", nil
	}
	var it workspacev1alpha1.InstanceType
	if getErr := r.Get(ctx, client.ObjectKey{Name: aa.InstanceType}, &it); getErr != nil {
		if apierrors.IsNotFound(getErr) {
			return nil, fmt.Sprintf("autoAllocate instanceType %q not found", aa.InstanceType), nil
		}
		return nil, "", fmt.Errorf("get instancetype %s: %w", aa.InstanceType, getErr)
	}

	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return nil, "", fmt.Errorf("list nodes: %w", err)
	}
	var pods corev1.PodList
	if err := r.List(ctx, &pods); err != nil {
		return nil, "", fmt.Errorf("list pods: %w", err)
	}
	var pools workspacev1alpha1.ResourcePoolList
	if err := r.List(ctx, &pools); err != nil {
		return nil, "", fmt.Errorf("list pools: %w", err)
	}

	busy := nodealloc.BusyWorkloadNodes(pods.Items)
	prevOrder := make(map[string]int, len(pool.Status.AllocatedNodes))
	for i, n := range pool.Status.AllocatedNodes {
		prevOrder[n] = i
	}
	var ownedNodes []*corev1.Node
	for i := range nodes.Items {
		n := &nodes.Items[i]
		if n.Labels[wellknown.LabelNodePool] == pool.Name {
			ownedNodes = append(ownedNodes, n)
		}
	}
	// Keep busy nodes first so shrink releases idle nodes first; preserve prior ordering, then name.
	sort.Slice(ownedNodes, func(i, j int) bool {
		bi, bj := busy[ownedNodes[i].Name], busy[ownedNodes[j].Name]
		if bi != bj {
			return bi
		}
		pi, okI := prevOrder[ownedNodes[i].Name]
		pj, okJ := prevOrder[ownedNodes[j].Name]
		if okI != okJ {
			return okI
		}
		if okI && pi != pj {
			return pi < pj
		}
		return ownedNodes[i].Name < ownedNodes[j].Name
	})

	target := int(aa.NodeCount)
	if len(ownedNodes) > target {
		for _, rel := range ownedNodes[target:] {
			if err := r.stripPoolTaintFromNode(ctx, rel, pool.Name); err != nil {
				return nil, "", err
			}
			if err := r.stripPoolLabelFromNode(ctx, rel, pool.Name); err != nil {
				return nil, "", err
			}
		}
		ownedNodes = ownedNodes[:target]
	}

	for _, n := range ownedNodes {
		owned = append(owned, n.Name)
	}

	need := aa.NodeCount - int32(len(ownedNodes))
	if need > 0 {
		picked, selErr := nodealloc.SelectIdleNodes(nodes.Items, pods.Items, pools.Items, &it, need)
		if selErr != nil {
			sort.Strings(owned)
			return owned, "", selErr
		}
		pickedSet := make(map[string]bool, len(picked))
		for _, name := range picked {
			pickedSet[name] = true
		}
		for i := range nodes.Items {
			n := &nodes.Items[i]
			if !pickedSet[n.Name] {
				continue
			}
			orig := n.DeepCopy()
			if n.Labels == nil {
				n.Labels = map[string]string{}
			}
			n.Labels[wellknown.LabelNodePool] = pool.Name
			delete(n.Labels, wellknown.LabelAutoPool)
			if !equality.Semantic.DeepEqual(orig, n) {
				if err := r.Patch(ctx, n, client.MergeFrom(orig)); err != nil {
					return nil, "", fmt.Errorf("claim node %s for pool %s: %w", n.Name, pool.Name, err)
				}
			}
			owned = append(owned, n.Name)
		}
	}
	sort.Strings(owned)
	return owned, "", nil
}

func (r *ResourcePoolReconciler) syncAutoPoolInstanceTypes(
	ctx context.Context,
	pool *workspacev1alpha1.ResourcePool,
	matchedNodes []*corev1.Node,
	base **workspacev1alpha1.ResourcePool,
) error {
	want := make(map[string]struct{}, len(pool.Spec.InstanceTypes)+5)
	for _, n := range pool.Spec.InstanceTypes {
		if strings.TrimSpace(n) != "" {
			want[n] = struct{}{}
		}
	}
	if pool.Spec.AutoAllocate != nil && pool.Spec.AutoAllocate.InstanceType != "" {
		want[pool.Spec.AutoAllocate.InstanceType] = struct{}{}
	}
	for _, it := range nodealloc.SynthesizeInstanceTypesFromNodes(matchedNodes) {
		want[it.Name] = struct{}{}
	}
	merged := make([]string, 0, len(want))
	for k := range want {
		merged = append(merged, k)
	}
	sort.Strings(merged)
	if slices.Equal(pool.Spec.InstanceTypes, merged) {
		return nil
	}
	metaBase := pool.DeepCopy()
	pool.Spec.InstanceTypes = merged
	if err := r.Patch(ctx, pool, client.MergeFrom(metaBase)); err != nil {
		return fmt.Errorf("sync auto-allocated instanceTypes on pool %s: %w", pool.Name, err)
	}
	*base = pool.DeepCopy()
	return nil
}

func (r *ResourcePoolReconciler) stripPoolTaintFromNode(ctx context.Context, node *corev1.Node, poolName string) error {
	managed := parseManagedPoolTaints(node.Annotations[wellknown.AnnotationManagedPoolTaints])
	prev, had := managed[poolName]
	orig := node.DeepCopy()
	if had {
		delete(managed, poolName)
		node.Spec.Taints = reconcileNodeTaints(node.Spec.Taints, prev, nil, managed)
		setManagedPoolTaints(node, managed)
	} else {
		// Defensive: remove the default dedicated taint even if annotation tracking was absent.
		node.Spec.Taints = reconcileNodeTaints(
			node.Spec.Taints,
			[]workspacev1alpha1.ResourcePoolTaint{{Key: wellknown.TaintDedicatedPool, Value: poolName, Effect: string(corev1.TaintEffectNoSchedule)}},
			nil,
			managed,
		)
	}
	if !equality.Semantic.DeepEqual(orig, node) {
		if err := r.Patch(ctx, node, client.MergeFrom(orig)); err != nil {
			return fmt.Errorf("strip pool taints from node %s: %w", node.Name, err)
		}
	}
	return nil
}

func (r *ResourcePoolReconciler) stripPoolLabelFromNode(ctx context.Context, node *corev1.Node, poolName string) error {
	if node.Labels[wellknown.LabelNodePool] != poolName {
		return nil
	}
	orig := node.DeepCopy()
	delete(node.Labels, wellknown.LabelNodePool)
	if err := r.Patch(ctx, node, client.MergeFrom(orig)); err != nil {
		return fmt.Errorf("strip pool label from node %s: %w", node.Name, err)
	}
	return nil
}

func (r *ResourcePoolReconciler) releasePoolOwnership(ctx context.Context, pool *workspacev1alpha1.ResourcePool, base **workspacev1alpha1.ResourcePool) error {
	if kubeutil.HasFinalizer(pool, wellknown.FinalizerResourcePool) {
		if err := r.cleanupPoolTaints(ctx, pool.Name); err != nil {
			return err
		}
	}
	if err := r.cleanupAutoAllocatedLabels(ctx, pool.Name); err != nil {
		return err
	}
	if kubeutil.HasFinalizer(pool, wellknown.FinalizerResourcePool) {
		kubeutil.RemoveFinalizer(pool, wellknown.FinalizerResourcePool)
		if err := r.Patch(ctx, pool, client.MergeFrom(*base)); err != nil {
			return fmt.Errorf("remove resourcepool finalizer: %w", err)
		}
		*base = pool.DeepCopy()
	}
	return nil
}

func (r *ResourcePoolReconciler) cleanup(ctx context.Context, pool, base *workspacev1alpha1.ResourcePool) error {
	if err := r.cleanupPoolTaints(ctx, pool.Name); err != nil {
		return err
	}
	if pool.Spec.AutoAllocate != nil {
		if err := r.cleanupAutoAllocatedLabels(ctx, pool.Name); err != nil {
			return err
		}
	}
	if kubeutil.HasFinalizer(pool, wellknown.FinalizerResourcePool) {
		kubeutil.RemoveFinalizer(pool, wellknown.FinalizerResourcePool)
		if err := r.Patch(ctx, pool, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("remove resourcepool finalizer: %w", err)
		}
	}
	return nil
}

func (r *ResourcePoolReconciler) cleanupAutoAllocatedLabels(ctx context.Context, poolName string) error {
	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return fmt.Errorf("list nodes for pool label cleanup: %w", err)
	}
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if err := r.stripPoolLabelFromNode(ctx, node, poolName); err != nil {
			return err
		}
	}
	return nil
}

func (r *ResourcePoolReconciler) cleanupPoolTaints(ctx context.Context, poolName string) error {
	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return fmt.Errorf("list nodes for pool cleanup: %w", err)
	}
	for i := range nodes.Items {
		node := &nodes.Items[i]
		managed := parseManagedPoolTaints(node.Annotations[wellknown.AnnotationManagedPoolTaints])
		prev, ok := managed[poolName]
		if !ok {
			continue
		}
		orig := node.DeepCopy()
		delete(managed, poolName)
		node.Spec.Taints = reconcileNodeTaints(node.Spec.Taints, prev, nil, managed)
		setManagedPoolTaints(node, managed)
		if !equality.Semantic.DeepEqual(orig, node) {
			if err := r.Patch(ctx, node, client.MergeFrom(orig)); err != nil {
				return fmt.Errorf("cleanup taints on node %s: %w", node.Name, err)
			}
		}
	}
	return nil
}

func (r *ResourcePoolReconciler) syncNodeTaintsAndLabels(
	ctx context.Context,
	pool *workspacev1alpha1.ResourcePool,
	wantTaints []workspacev1alpha1.ResourcePoolTaint,
	sel labels.Selector,
	nodes []corev1.Node,
) error {
	isAutoPool := pool.Annotations[wellknown.AnnotationAutoManaged] == "true"
	for i := range nodes {
		node := &nodes[i]
		matched := sel.Matches(labels.Set(node.Labels))
		managed := parseManagedPoolTaints(node.Annotations[wellknown.AnnotationManagedPoolTaints])
		prev, hadManaged := managed[pool.Name]
		if !matched && !hadManaged {
			continue
		}

		orig := node.DeepCopy()
		if matched {
			if !isAutoPool && node.Labels[wellknown.LabelAutoPool] != "" {
				delete(node.Labels, wellknown.LabelAutoPool)
			}
			if len(wantTaints) > 0 || hadManaged {
				if managed == nil {
					managed = map[string][]workspacev1alpha1.ResourcePoolTaint{}
				}
				node.Spec.Taints = reconcileNodeTaints(node.Spec.Taints, prev, wantTaints, managed)
				if len(wantTaints) > 0 {
					managed[pool.Name] = append([]workspacev1alpha1.ResourcePoolTaint(nil), wantTaints...)
				} else {
					delete(managed, pool.Name)
				}
				setManagedPoolTaints(node, managed)
			}
		} else {
			delete(managed, pool.Name)
			node.Spec.Taints = reconcileNodeTaints(node.Spec.Taints, prev, nil, managed)
			setManagedPoolTaints(node, managed)
		}

		if !equality.Semantic.DeepEqual(orig, node) {
			if err := r.Patch(ctx, node, client.MergeFrom(orig)); err != nil {
				return fmt.Errorf("sync node %s for pool %s: %w", node.Name, pool.Name, err)
			}
		}
	}
	return nil
}

func parseManagedPoolTaints(raw string) map[string][]workspacev1alpha1.ResourcePoolTaint {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out map[string][]workspacev1alpha1.ResourcePoolTaint
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func setManagedPoolTaints(node *corev1.Node, managed map[string][]workspacev1alpha1.ResourcePoolTaint) {
	if len(managed) == 0 {
		if node.Annotations != nil {
			delete(node.Annotations, wellknown.AnnotationManagedPoolTaints)
		}
		return
	}
	raw, err := json.Marshal(managed)
	if err != nil {
		return
	}
	if node.Annotations == nil {
		node.Annotations = map[string]string{}
	}
	node.Annotations[wellknown.AnnotationManagedPoolTaints] = string(raw)
}

func reconcileNodeTaints(
	existing []corev1.Taint,
	prev []workspacev1alpha1.ResourcePoolTaint,
	want []workspacev1alpha1.ResourcePoolTaint,
	otherManaged map[string][]workspacev1alpha1.ResourcePoolTaint,
) []corev1.Taint {
	taintOwnedElsewhere := func(t corev1.Taint) bool {
		for _, pt := range want {
			if sameTaint(t, pt) {
				return true
			}
		}
		for _, list := range otherManaged {
			for _, pt := range list {
				if sameTaint(t, pt) {
					return true
				}
			}
		}
		return false
	}
	wasPrev := func(t corev1.Taint) bool {
		for _, pt := range prev {
			if sameTaint(t, pt) {
				return true
			}
		}
		return false
	}

	out := make([]corev1.Taint, 0, len(existing)+len(want))
	for _, t := range existing {
		if wasPrev(t) && !taintOwnedElsewhere(t) {
			continue
		}
		out = append(out, t)
	}
	for _, pt := range want {
		found := false
		for _, t := range out {
			if sameTaint(t, pt) {
				found = true
				break
			}
		}
		if !found {
			effect := corev1.TaintEffect(pt.Effect)
			if effect == "" {
				effect = corev1.TaintEffectNoSchedule
			}
			out = append(out, corev1.Taint{
				Key:    pt.Key,
				Value:  pt.Value,
				Effect: effect,
			})
		}
	}
	return out
}

func sameTaint(a corev1.Taint, b workspacev1alpha1.ResourcePoolTaint) bool {
	eff := b.Effect
	if eff == "" {
		eff = string(corev1.TaintEffectNoSchedule)
	}
	return a.Key == b.Key && a.Value == b.Value && string(a.Effect) == eff
}

// setTidalCordonOnNode cordons a tidal node during draining (tagging AnnotationTidalCordoned
// with poolName) and only uncordons nodes carrying that same pool tag when reopening, so manual
// administrator cordons are never cleared automatically.
func (r *ResourcePoolReconciler) setTidalCordonOnNode(ctx context.Context, node *corev1.Node, poolName string, cordon bool) error {
	orig := node.DeepCopy()
	if cordon {
		if node.Spec.Unschedulable {
			return nil
		}
		node.Spec.Unschedulable = true
		if node.Annotations == nil {
			node.Annotations = map[string]string{}
		}
		node.Annotations[wellknown.AnnotationTidalCordoned] = poolName
	} else {
		if !node.Spec.Unschedulable || node.Annotations[wellknown.AnnotationTidalCordoned] != poolName {
			return nil
		}
		node.Spec.Unschedulable = false
		delete(node.Annotations, wellknown.AnnotationTidalCordoned)
	}
	if err := r.Patch(ctx, node, client.MergeFrom(orig)); err != nil {
		return fmt.Errorf("tidal cordon=%v node %s: %w", cordon, node.Name, err)
	}
	return nil
}

type nodeAllocationStats struct {
	allocGPU      int32
	reclaimGPU    int32
	usedCPU       int32
	reclaimCPU    int32
	usedMemGiB    int32
	reclaimMemGiB int32
}

func isReclaimableSpotPod(p *corev1.Pod) bool {
	if p == nil {
		return false
	}
	if p.Labels[wellknown.LabelQueueClass] == wellknown.QueueClassSpot ||
		p.Labels[wellknown.LabelBillingMode] == wellknown.BillingSpot {
		return true
	}
	if p.Spec.PriorityClassName == wellknown.PrioritySpotOpportunistic ||
		p.Spec.PriorityClassName == wellknown.PriorityTidalBatch {
		return true
	}
	if p.Spec.Priority != nil && *p.Spec.Priority <= wellknown.DefaultBorrowMaxPriorityThreshold {
		return true
	}
	return false
}

func inspectNodeAllocation(ctx context.Context, c client.Client, node *corev1.Node, isOnDemandPool bool) nodeAllocationStats {
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.MatchingFields{"spec.nodeName": node.Name}); err != nil {
		if listErr := c.List(ctx, &pods); listErr != nil {
			return nodeAllocationStats{}
		}
	}
	var (
		stats           nodeAllocationStats
		usedMilliCPU    int64
		reclaimMilliCPU int64
		usedMemBytes    int64
		reclaimMemBytes int64
	)
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Spec.NodeName != node.Name {
			continue
		}
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		gpuReq, milliCPU, memBytes := podEffectiveRequests(p)
		stats.allocGPU += gpuReq
		usedMilliCPU += milliCPU
		usedMemBytes += memBytes
		if isOnDemandPool && isReclaimableSpotPod(p) {
			stats.reclaimGPU += gpuReq
			reclaimMilliCPU += milliCPU
			reclaimMemBytes += memBytes
		}
	}
	if usedMilliCPU > 0 {
		stats.usedCPU = int32((usedMilliCPU + 999) / 1000)
	}
	if reclaimMilliCPU > 0 {
		stats.reclaimCPU = int32((reclaimMilliCPU + 999) / 1000)
	}
	if usedMemBytes > 0 {
		stats.usedMemGiB = int32((usedMemBytes + (1 << 30) - 1) >> 30)
	}
	if reclaimMemBytes > 0 {
		stats.reclaimMemGiB = int32((reclaimMemBytes + (1 << 30) - 1) >> 30)
	}
	return stats
}

func podEffectiveRequests(p *corev1.Pod) (gpu int32, milliCPU, memBytes int64) {
	gpuKey := corev1.ResourceName(kubeutil.ResourceNVIDIA)
	for j := range p.Spec.Containers {
		reqs := p.Spec.Containers[j].Resources.Requests
		if q, ok := reqs[gpuKey]; ok {
			gpu += int32(q.Value())
		}
		if q, ok := reqs[corev1.ResourceCPU]; ok {
			milliCPU += q.MilliValue()
		}
		if q, ok := reqs[corev1.ResourceMemory]; ok {
			memBytes += q.Value()
		}
	}
	for j := range p.Spec.InitContainers {
		reqs := p.Spec.InitContainers[j].Resources.Requests
		if q, ok := reqs[gpuKey]; ok {
			if v := int32(q.Value()); v > gpu {
				gpu = v
			}
		}
		if q, ok := reqs[corev1.ResourceCPU]; ok && q.MilliValue() > milliCPU {
			milliCPU = q.MilliValue()
		}
		if q, ok := reqs[corev1.ResourceMemory]; ok && q.Value() > memBytes {
			memBytes = q.Value()
		}
	}
	return gpu, milliCPU, memBytes
}

func podGPURequests(p *corev1.Pod) int32 {
	gpu, _, _ := podEffectiveRequests(p)
	return gpu
}

func (r *ResourcePoolReconciler) countDrainingWorkloads(ctx context.Context, matchedNodes map[string]bool) (int32, error) {
	var pods corev1.PodList
	if err := r.List(ctx, &pods); err != nil {
		return 0, fmt.Errorf("list pods for tidal drain check: %w", err)
	}
	var count int32
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Spec.NodeName == "" || !matchedNodes[p.Spec.NodeName] {
			continue
		}
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if p.Labels[wellknown.LabelWorkloadKind] != "" ||
			p.Labels[wellknown.LabelWorkspace] != "" ||
			podGPURequests(p) > 0 {
			count++
		}
	}
	if r.Scheme() != nil && r.Scheme().Recognizes(storagev1.SchemeGroupVersion.WithKind("VolumeAttachment")) {
		var vas storagev1.VolumeAttachmentList
		err := r.List(ctx, &vas)
		if err == nil {
			for i := range vas.Items {
				va := &vas.Items[i]
				if va.Status.Attached && matchedNodes[va.Spec.NodeName] {
					count++
				}
			}
		} else if !meta.IsNoMatchError(err) && !runtime.IsNotRegisteredError(err) {
			return 0, fmt.Errorf("list volumeattachments for tidal drain check: %w", err)
		}
	}
	return count, nil
}

func (r *ResourcePoolReconciler) stripTaintKeyFromNode(ctx context.Context, node *corev1.Node, key string) error {
	if !nodealloc.NodeHasTaintKey(node, key) {
		return nil
	}
	orig := node.DeepCopy()
	kept := make([]corev1.Taint, 0, len(node.Spec.Taints))
	for _, t := range node.Spec.Taints {
		if t.Key == key {
			continue
		}
		kept = append(kept, t)
	}
	node.Spec.Taints = kept
	if !equality.Semantic.DeepEqual(orig, node) {
		if err := r.Patch(ctx, node, client.MergeFrom(orig)); err != nil {
			return fmt.Errorf("strip taint %s from node %s: %w", key, node.Name, err)
		}
	}
	return nil
}

func clearInvalidPoolStatus(pool *workspacev1alpha1.ResourcePool, reason, msg string) {
	pool.Status.Phase = "Invalid"
	pool.Status.TotalNodes = 0
	pool.Status.HealthyNodes = 0
	pool.Status.TotalGPU = 0
	pool.Status.AllocatedGPU = 0
	pool.Status.FreeGPU = 0
	pool.Status.ReclaimableSpotGPU = 0
	pool.Status.AllocatedNodes = nil
	pool.Status.NodeSlots = nil
	pool.Status.SchedulableNodes = 0
	pool.Status.SchedulableGPU = 0
	pool.Status.DrainingWorkloads = 0
	pool.Status.NextTransitionAt = nil
	if kubeutil.IsTidalPool(pool) {
		pool.Status.AvailabilityState = workspacev1alpha1.ResourcePoolAvailabilityStateOffline
	}
	pool.Status.ObservedGeneration = pool.Generation
	kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
		Type:               condCapacity,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            msg,
		ObservedGeneration: pool.Generation,
	})
}

func tidalRequeueInterval(eval kubeutil.TidalEvaluation, now time.Time, hasWarmingNodes bool) time.Duration {
	if eval.State == workspacev1alpha1.ResourcePoolAvailabilityStateDraining {
		return 5 * time.Second
	}
	var best time.Duration
	consider := func(d time.Duration) {
		if d <= 0 {
			return
		}
		if best == 0 || d < best {
			best = d
		}
	}
	if eval.State == workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain {
		consider(10 * time.Second)
	}
	if hasWarmingNodes && eval.WindowOpen {
		consider(10 * time.Second)
	}
	if eval.NextTransitionAt != nil {
		until := eval.NextTransitionAt.Sub(now)
		if until < time.Second {
			until = time.Second
		}
		if until > 30*time.Second {
			until = 30 * time.Second
		}
		consider(until)
	}
	return best
}
