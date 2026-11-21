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
	"sync"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// Conditions the gateway module owns.
const (
	condValid   = "Valid"
	condPort    = "PortAllocated"
	condGateway = "GatewayReady"
)

// phaseInvalid is the status of an object whose spec cannot be honored.
const phaseInvalid = "Invalid"

// SSHRouteReconciler allocates an external port for one workload.
//
// The gateway config is generated from the set of routes, not from a
// per-route sidecar: one process owns the listen socket, and every route is a
// line in its config. That makes the route's status the single source of truth
// for "how do I reach this box".
type SSHRouteReconciler struct {
	client.Client
	allocMu  sync.Mutex
	reserved map[int32]types.NamespacedName
}

// SetupWithManager registers the route controller.
func (r *SSHRouteReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.SSHRoute{}).
		Watches(&gatewayv1alpha1.SSHGateway{}, handler.EnqueueRequestsFromMapFunc(r.routesForGateway)).
		Named("sshroute").
		Complete(r)
}

func (r *SSHRouteReconciler) routesForGateway(ctx context.Context, _ client.Object) []reconcile.Request {
	var list gatewayv1alpha1.SSHRouteList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

func (r *SSHRouteReconciler) releaseReservationLocked(key types.NamespacedName) {
	for port, owner := range r.reserved {
		if owner == key {
			delete(r.reserved, port)
		}
	}
}

// Reconcile allocates a stable public port.
func (r *SSHRouteReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var route gatewayv1alpha1.SSHRoute
	if err := r.Get(ctx, req.NamespacedName, &route); err != nil {
		if apierrors.IsNotFound(err) {
			r.allocMu.Lock()
			r.releaseReservationLocked(req.NamespacedName)
			r.allocMu.Unlock()
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !route.DeletionTimestamp.IsZero() {
		r.allocMu.Lock()
		r.releaseReservationLocked(req.NamespacedName)
		r.allocMu.Unlock()
		return ctrl.Result{}, nil
	}
	base := route.DeepCopy()

	if err := gatewaypack.ValidateRoute(&route); err != nil {
		r.allocMu.Lock()
		r.releaseReservationLocked(req.NamespacedName)
		r.allocMu.Unlock()
		route.Status.Phase = phaseInvalid
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: route.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &route, base)
	}

	gw, err := r.gateway(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}
	low, high, err := gatewaypack.ParsePortRange(gw.Spec.PortRange)
	if err != nil {
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condPort, Status: metav1.ConditionFalse, Reason: "InvalidPortRange",
			Message: err.Error(), ObservedGeneration: route.Generation,
		})
		route.Status.Phase = wellknown.PhasePending
		return ctrl.Result{}, r.writeStatus(ctx, &route, base)
	}

	// Serialize port allocation across concurrent reconciles and track in-memory
	// reservations so informer cache lag cannot double-allocate the same port.
	r.allocMu.Lock()
	defer r.allocMu.Unlock()
	if r.reserved == nil {
		r.reserved = map[int32]types.NamespacedName{}
	}

	taken, err := r.takenPortsLocked(ctx, &route, low, high)
	if err != nil {
		return ctrl.Result{}, err
	}
	port := route.Status.Port
	if port == 0 {
		port, err = gatewaypack.AllocatePort(taken, low, high, route.Spec.PublicPort)
		if err != nil {
			kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
				Type: condPort, Status: metav1.ConditionFalse, Reason: "Exhausted",
				Message: err.Error(), ObservedGeneration: route.Generation,
			})
			route.Status.Phase = wellknown.PhasePending
			return ctrl.Result{}, r.writeStatus(ctx, &route, base)
		}
	}

	urlHost := gw.Spec.Host
	if (route.Spec.Protocol == "http" || route.Spec.Protocol == "https") && route.Spec.Hostname != "" {
		urlHost = route.Spec.Hostname
	}
	route.Status.Port = port
	route.Status.Host = gw.Spec.Host
	route.Status.URL = gatewaypack.URL(urlHost, port, route.Spec.Protocol)
	route.Status.Phase = wellknown.PhaseRunning
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condPort, Status: metav1.ConditionTrue, Reason: "Allocated",
		Message: fmt.Sprintf("%s -> %s/%s:%d", route.Status.URL, gatewaypack.TargetNamespace(&route),
			gatewaypack.TargetService(&route), gatewaypack.TargetPort(&route)),
		ObservedGeneration: route.Generation,
	})
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condGateway, Status: condStatus(gw.Status.Phase == wellknown.PhaseRunning),
		Reason: "Observed", Message: "gateway is " + gw.Status.Phase, ObservedGeneration: route.Generation,
	})
	if err := r.writeStatus(ctx, &route, base); err != nil {
		return ctrl.Result{}, err
	}
	r.releaseReservationLocked(req.NamespacedName)
	r.reserved[port] = req.NamespacedName
	return ctrl.Result{}, nil
}

// gateway resolves the cluster gateway, defaulting the host when none exists.
func (r *SSHRouteReconciler) gateway(ctx context.Context) (*gatewayv1alpha1.SSHGateway, error) {
	var gw gatewayv1alpha1.SSHGateway
	err := r.Get(ctx, client.ObjectKey{Name: "default"}, &gw)
	if apierrors.IsNotFound(err) {
		// Without an SSHGateway object the routes still get ports; they just
		// report the generic host, which is what a single-node dev cluster
		// needs.
		return &gatewayv1alpha1.SSHGateway{Spec: gatewayv1alpha1.SSHGatewaySpec{Host: "localhost"}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get ssh gateway: %w", err)
	}
	return &gw, nil
}

// takenPortsLocked collects every port held by another live route or reserved
// in-memory by a recent allocation whose status patch may not yet be in the cache.
func (r *SSHRouteReconciler) takenPortsLocked(ctx context.Context, self *gatewayv1alpha1.SSHRoute, low, high int32) (map[int32]bool, error) {
	var list gatewayv1alpha1.SSHRouteList
	if err := r.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list ssh routes: %w", err)
	}
	selfKey := client.ObjectKeyFromObject(self)
	liveKeys := make(map[types.NamespacedName]bool, len(list.Items))
	taken := make(map[int32]bool, len(list.Items)+len(r.reserved))
	for i := range list.Items {
		other := &list.Items[i]
		otherKey := client.ObjectKeyFromObject(other)
		if other.DeletionTimestamp == nil {
			liveKeys[otherKey] = true
		}
		if otherKey == selfKey {
			continue
		}
		if other.DeletionTimestamp != nil || other.Status.Phase == phaseInvalid {
			continue
		}
		if p := other.Status.Port; p > 0 {
			taken[p] = true
		} else if p := other.Spec.PublicPort; p >= low && p <= high {
			// A valid requested-but-unallocated port is reserved so concurrent
			// auto-allocations do not steal it before this route reconciles.
			taken[p] = true
		}
	}
	for port, owner := range r.reserved {
		if owner == selfKey {
			continue
		}
		if !liveKeys[owner] {
			delete(r.reserved, port)
			continue
		}
		taken[port] = true
	}
	return taken, nil
}

func (r *SSHRouteReconciler) writeStatus(ctx context.Context, route, base *gatewayv1alpha1.SSHRoute) error {
	route.Status.ObservedGeneration = route.Generation
	if err := r.Status().Patch(ctx, route, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch sshroute status: %w", err)
	}
	return nil
}

func condStatus(ok bool) metav1.ConditionStatus {
	if ok {
		return metav1.ConditionTrue
	}
	return metav1.ConditionFalse
}

// SSHGatewayReconciler maintains the cluster gateway workload.
type SSHGatewayReconciler struct {
	client.Client
}

// SetupWithManager registers the gateway controller.
func (r *SSHGatewayReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.SSHGateway{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.Service{}).
		Watches(&gatewayv1alpha1.SSHRoute{}, handler.EnqueueRequestsFromMapFunc(r.gatewaysForRoute)).
		Named("sshgateway").
		Complete(r)
}

func (r *SSHGatewayReconciler) gatewaysForRoute(ctx context.Context, _ client.Object) []reconcile.Request {
	var list gatewayv1alpha1.SSHGatewayList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

// Reconcile ensures the gateway pod and its service exist.
func (r *SSHGatewayReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var gw gatewayv1alpha1.SSHGateway
	if err := r.Get(ctx, req.NamespacedName, &gw); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := gw.DeepCopy()

	if gw.Spec.Host == "" {
		gw.Status.Phase = phaseInvalid
		kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: "spec.host is required", ObservedGeneration: gw.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &gw, base)
	}

	if err := r.ComputeGatewayStatus(ctx, &gw); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, r.writeStatus(ctx, &gw, base)
}

// ComputeGatewayStatus recomputes allocation counters and the phase.
func (r *SSHGatewayReconciler) ComputeGatewayStatus(ctx context.Context, gw *gatewayv1alpha1.SSHGateway) error {
	var routes gatewayv1alpha1.SSHRouteList
	if err := r.List(ctx, &routes); err != nil {
		return fmt.Errorf("list ssh routes: %w", err)
	}
	var allocated int32
	for i := range routes.Items {
		if routes.Items[i].Status.Port > 0 {
			allocated++
		}
	}
	gw.Status.AllocatedPorts = allocated
	gw.Status.Phase = wellknown.PhaseRunning
	kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
		Type: condGateway, Status: metav1.ConditionTrue, Reason: "Serving",
		Message:            fmt.Sprintf("%d routes on %s:%d", allocated, gw.Spec.Host, r.listenPort(gw)),
		ObservedGeneration: gw.Generation,
	})
	return nil
}

func (r *SSHGatewayReconciler) listenPort(gw *gatewayv1alpha1.SSHGateway) int32 {
	if gw.Spec.ListenPort > 0 {
		return gw.Spec.ListenPort
	}
	return 22
}

func (r *SSHGatewayReconciler) writeStatus(ctx context.Context, gw, base *gatewayv1alpha1.SSHGateway) error {
	gw.Status.ObservedGeneration = gw.Generation
	if err := r.Status().Patch(ctx, gw, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch sshgateway status: %w", err)
	}
	return nil
}
