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
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// ResourcePoolReconciler projects real node capacity into pool status.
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
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.ResourcePool{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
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

// poolsForNode enqueues every pool whose selector matches the node.
func (r *ResourcePoolReconciler) poolsForNode(ctx context.Context, obj client.Object) []reconcile.Request {
	node, ok := obj.(*corev1.Node)
	if !ok {
		return nil
	}
	var pools workspacev1alpha1.ResourcePoolList
	if err := r.List(ctx, &pools); err != nil {
		return nil
	}
	out := make([]reconcile.Request, 0, len(pools.Items))
	for i := range pools.Items {
		sel := labels.SelectorFromSet(pools.Items[i].Spec.NodeSelector)
		if sel.Matches(labels.Set(node.Labels)) {
			out = append(out, reconcile.Request{NamespacedName: client.ObjectKey{Name: pools.Items[i].Name}})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Reconcile recomputes pool capacity from matching nodes.
func (r *ResourcePoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var pool workspacev1alpha1.ResourcePool
	if err := r.Get(ctx, req.NamespacedName, &pool); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := pool.DeepCopy()

	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return ctrl.Result{}, fmt.Errorf("list nodes: %w", err)
	}
	sel := labels.SelectorFromSet(pool.Spec.NodeSelector)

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
	r.ensureHardwareInstanceTypes(ctx, matchedNodes)
	return ctrl.Result{}, nil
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
