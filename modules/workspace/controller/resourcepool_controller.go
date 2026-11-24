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
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// ResourcePoolReconciler projects real node capacity into pool status and
// enforces physical taint isolation for dedicated workspace pools.
//
// The pool is the unit an operator cares about: "how many GPUs do we have, how
// many are free, is any node unhealthy". Deriving it from the live node list
// rather than from a static inventory means a drained or failed node shrinks
// the pool immediately, which is what the console and the admission path both
// need.
type ResourcePoolReconciler struct {
	client.Client
}

// condCapacity is the condition describing node inventory health.
const condCapacity = "CapacityObserved"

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

// poolsForPod enqueues every pool whose selector matches the pod's node.
func (r *ResourcePoolReconciler) poolsForPod(ctx context.Context, obj client.Object) []reconcile.Request {
	pod, ok := obj.(*corev1.Pod)
	if !ok || pod.Spec.NodeName == "" {
		return nil
	}
	var node corev1.Node
	if err := r.Get(ctx, client.ObjectKey{Name: pod.Spec.NodeName}, &node); err != nil {
		return nil
	}
	return r.poolsForNode(ctx, &node)
}

// poolsForNode enqueues every pool whose selector matches the node, whose
// managed taints are currently present on the node, or that is an auto-managed
// pool tracking non-zero nodes (so shrinking out of an elastic pool recounts
// immediately).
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
		sel := labels.SelectorFromSet(p.Spec.NodeSelector)
		_, ownsTaint := managed[p.Name]
		autoShrink := p.Annotations[wellknown.AnnotationAutoManaged] == "true" && p.Status.TotalNodes > 0
		if sel.Matches(labels.Set(node.Labels)) || ownsTaint || autoShrink {
			out = append(out, reconcile.Request{NamespacedName: client.ObjectKey{Name: p.Name}})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Reconcile enforces dedicated pool isolation and recomputes pool capacity from matching nodes.
func (r *ResourcePoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var pool workspacev1alpha1.ResourcePool
	if err := r.Get(ctx, req.NamespacedName, &pool); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := pool.DeepCopy()

	if !pool.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.cleanup(ctx, &pool, base)
	}

	// Dedicated workspace pools must declare a non-empty nodeSelector so they
	// never accidentally claim and taint the entire cluster.
	if len(pool.Spec.ReservedForWorkspaces) > 0 && len(pool.Spec.NodeSelector) == 0 {
		if kubeutil.HasFinalizer(&pool, wellknown.FinalizerResourcePool) {
			if err := r.cleanupPoolTaints(ctx, pool.Name); err != nil {
				return ctrl.Result{}, err
			}
			kubeutil.RemoveFinalizer(&pool, wellknown.FinalizerResourcePool)
			if err := r.Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("remove resourcepool finalizer: %w", err)
			}
			base = pool.DeepCopy()
		}
		pool.Status.Phase = "Invalid"
		pool.Status.TotalNodes = 0
		pool.Status.HealthyNodes = 0
		pool.Status.TotalGPU = 0
		pool.Status.AllocatedGPU = 0
		pool.Status.FreeGPU = 0
		pool.Status.ObservedGeneration = pool.Generation
		kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
			Type:               condCapacity,
			Status:             metav1.ConditionFalse,
			Reason:             "SelectorRequired",
			Message:            "nodeSelector is required when reservedForWorkspaces is set",
			ObservedGeneration: pool.Generation,
		})
		if err := r.Status().Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("patch resourcepool status: %w", err)
		}
		return ctrl.Result{}, nil
	}

	eff := kubeutil.EffectivePoolSpec(&pool)
	hasManagedTaints := len(pool.Spec.NodeSelector) > 0 && len(eff.Taints) > 0
	if hasManagedTaints && kubeutil.AddFinalizer(&pool, wellknown.FinalizerResourcePool) {
		if err := r.Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add resourcepool finalizer: %w", err)
		}
		base = pool.DeepCopy()
	}

	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return ctrl.Result{}, fmt.Errorf("list nodes: %w", err)
	}
	sel := labels.SelectorFromSet(pool.Spec.NodeSelector)

	if len(pool.Spec.NodeSelector) > 0 {
		if err := r.syncNodeTaintsAndLabels(ctx, &pool, eff.Taints, sel, nodes.Items); err != nil {
			return ctrl.Result{}, err
		}
	} else if kubeutil.HasFinalizer(&pool, wellknown.FinalizerResourcePool) {
		if err := r.cleanupPoolTaints(ctx, pool.Name); err != nil {
			return ctrl.Result{}, err
		}
	}

	var total, healthy, totalGPU, schedulableGPU, allocated int32
	matchedNodes := make([]*corev1.Node, 0, len(nodes.Items))
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if !sel.Matches(labels.Set(node.Labels)) {
			continue
		}
		matchedNodes = append(matchedNodes, node)
		total++
		ready := false
		for _, c := range node.Status.Conditions {
			if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
				ready = true
				break
			}
		}
		if ready {
			healthy++
		}
		gpu := nodeGPUCount(node)
		totalGPU += gpu
		nodeAllocated := allocatedGPUOnNode(ctx, r.Client, node)
		allocated += nodeAllocated
		if ready && !node.Spec.Unschedulable {
			if avail := gpu - nodeAllocated; avail > 0 {
				schedulableGPU += avail
			}
		}
	}

	free := schedulableGPU
	if free < 0 {
		free = 0
	}
	pool.Status.TotalNodes = total
	pool.Status.HealthyNodes = healthy
	pool.Status.TotalGPU = totalGPU
	pool.Status.AllocatedGPU = allocated
	pool.Status.FreeGPU = free
	pool.Status.ObservedGeneration = pool.Generation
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
	if err := r.ensureHardwareInstanceTypes(ctx, matchedNodes); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *ResourcePoolReconciler) cleanup(ctx context.Context, pool, base *workspacev1alpha1.ResourcePool) error {
	if err := r.cleanupPoolTaints(ctx, pool.Name); err != nil {
		return err
	}
	if kubeutil.HasFinalizer(pool, wellknown.FinalizerResourcePool) {
		kubeutil.RemoveFinalizer(pool, wellknown.FinalizerResourcePool)
		if err := r.Patch(ctx, pool, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("remove resourcepool finalizer: %w", err)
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

// nodeGPUCount prefers Allocatable over Capacity so device-plugin reservations
// and unhealthy GPUs are reflected accurately, falling back to Capacity only
// when Allocatable has no GPU entry.
func nodeGPUCount(node *corev1.Node) int32 {
	key := corev1.ResourceName(kubeutil.ResourceNVIDIA)
	if q, ok := node.Status.Allocatable[key]; ok {
		return int32(q.Value())
	}
	if q, ok := node.Status.Capacity[key]; ok {
		return int32(q.Value())
	}
	return 0
}

// allocatedGPUOnNode sums GPU requests of pods already assigned to node.
func allocatedGPUOnNode(ctx context.Context, c client.Client, node *corev1.Node) int32 {
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.MatchingFields{"spec.nodeName": node.Name}); err != nil {
		return 0
	}
	key := corev1.ResourceName(kubeutil.ResourceNVIDIA)
	var sum int32
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		var podReq int32
		for j := range p.Spec.Containers {
			q := p.Spec.Containers[j].Resources.Requests[key]
			podReq += int32(q.Value())
		}
		for j := range p.Spec.InitContainers {
			q := p.Spec.InitContainers[j].Resources.Requests[key]
			if v := int32(q.Value()); v > podReq {
				podReq = v
			}
		}
		sum += podReq
	}
	return sum
}
