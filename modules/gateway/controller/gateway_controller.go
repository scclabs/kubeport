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
	"maps"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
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

// SSHRouteReconciler allocates an external port for one workload and computes
// its effective client-IP ACL from workspace NetworkAccessPolicies and route overrides.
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
		Watches(&gatewayv1alpha1.NetworkAccessPolicy{}, handler.EnqueueRequestsFromMapFunc(r.routesForNamespace)).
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

func (r *SSHRouteReconciler) routesForNamespace(ctx context.Context, obj client.Object) []reconcile.Request {
	ns := obj.GetNamespace()
	if ns == "" {
		return nil
	}
	var list gatewayv1alpha1.SSHRouteList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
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

// Reconcile allocates a stable public port and projects client-IP ACL status.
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

	var wsPolicies gatewayv1alpha1.NetworkAccessPolicyList
	if err := r.List(ctx, &wsPolicies, client.InNamespace(route.Namespace)); err != nil {
		return ctrl.Result{}, fmt.Errorf("list networkaccesspolicies in %s: %w", route.Namespace, err)
	}
	clientIP, err := gatewaypack.CompileGatewayClientIPPolicy(wsPolicies.Items, route.Spec.AllowedCIDRs, route.Spec.DeniedCIDRs)
	if err != nil {
		route.Status.Phase = phaseInvalid
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: route.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &route, base)
	}
	route.Status.EffectiveClientAllowCIDRs = clientIP.AllowCIDRs
	route.Status.EffectiveClientDenyCIDRs = clientIP.DenyCIDRs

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

	r.allocMu.Lock()
	defer r.allocMu.Unlock()
	if r.reserved == nil {
		r.reserved = map[int32]types.NamespacedName{}
	}

	port := route.Status.Port
	if port == 0 {
		taken, err := r.takenPorts(ctx, req.NamespacedName)
		if err != nil {
			return ctrl.Result{}, err
		}
		for p, owner := range r.reserved {
			if owner != req.NamespacedName {
				taken[p] = true
			}
		}
		allocated, err := gatewaypack.AllocatePort(taken, low, high, route.Spec.PublicPort)
		if err != nil {
			kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
				Type: condPort, Status: metav1.ConditionFalse, Reason: "AllocationFailed",
				Message: err.Error(), ObservedGeneration: route.Generation,
			})
			route.Status.Phase = wellknown.PhasePending
			return ctrl.Result{}, r.writeStatus(ctx, &route, base)
		}
		port = allocated
	}
	r.reserved[port] = req.NamespacedName

	host := gw.Spec.Host
	if host == "" {
		host = gatewaypack.GatewayServiceName + "." + gatewaypack.SSHGatewayNamespace(gw) + ".svc"
	}
	if (route.Spec.Protocol == "http" || route.Spec.Protocol == "https") && route.Spec.Hostname != "" {
		host = route.Spec.Hostname
	}

	route.Status.Host = host
	route.Status.Port = port
	route.Status.URL = gatewaypack.URL(host, port, route.Spec.Protocol)
	route.Status.Phase = wellknown.PhaseRunning
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
		Message: "route spec is valid", ObservedGeneration: route.Generation,
	})
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condPort, Status: metav1.ConditionTrue, Reason: "Allocated",
		Message: fmt.Sprintf("allocated %s:%d", host, port), ObservedGeneration: route.Generation,
	})
	return ctrl.Result{}, r.writeStatus(ctx, &route, base)
}

func (r *SSHRouteReconciler) gateway(ctx context.Context) (*gatewayv1alpha1.SSHGateway, error) {
	var list gatewayv1alpha1.SSHGatewayList
	if err := r.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list sshgateways: %w", err)
	}
	if len(list.Items) == 0 {
		return &gatewayv1alpha1.SSHGateway{}, nil
	}
	return &list.Items[0], nil
}

func (r *SSHRouteReconciler) takenPorts(ctx context.Context, self types.NamespacedName) (map[int32]bool, error) {
	var list gatewayv1alpha1.SSHRouteList
	if err := r.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list sshroutes: %w", err)
	}
	taken := map[int32]bool{}
	for i := range list.Items {
		rt := &list.Items[i]
		if client.ObjectKeyFromObject(rt) == self || !rt.DeletionTimestamp.IsZero() {
			continue
		}
		if rt.Status.Port > 0 {
			taken[rt.Status.Port] = true
		}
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

// SSHGatewayReconciler maintains the cluster SSH gateway Service (with source-IP
// preservation), its hot-reloaded client-IP ACL ConfigMap, and gateway status.
type SSHGatewayReconciler struct {
	client.Client
}

// SetupWithManager registers the gateway controller.
func (r *SSHGatewayReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.SSHGateway{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ConfigMap{}).
		Watches(&gatewayv1alpha1.SSHRoute{}, handler.EnqueueRequestsFromMapFunc(r.gatewaysForAny)).
		Watches(&gatewayv1alpha1.NetworkAccessPolicy{}, handler.EnqueueRequestsFromMapFunc(r.gatewaysForAny)).
		Named("sshgateway").
		Complete(r)
}

func (r *SSHGatewayReconciler) gatewaysForAny(ctx context.Context, _ client.Object) []reconcile.Request {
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

// Reconcile validates the SSHGateway, ensures its entry Service and client-IP ACL
// ConfigMap exist, and reports allocation status.
func (r *SSHGatewayReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var gw gatewayv1alpha1.SSHGateway
	if err := r.Get(ctx, req.NamespacedName, &gw); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := gw.DeepCopy()

	if err := gatewaypack.ValidateSSHGateway(&gw); err != nil {
		gw.Status.Phase = phaseInvalid
		kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: gw.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &gw, base)
	}

	if err := r.syncService(ctx, gatewaypack.BuildSSHGatewayService(&gw)); err != nil {
		if apierrors.IsNotFound(err) {
			return r.markNamespacePending(ctx, &gw, base, gatewaypack.SSHGatewayNamespace(&gw))
		}
		return ctrl.Result{}, err
	}

	var routes gatewayv1alpha1.SSHRouteList
	if err := r.List(ctx, &routes); err != nil {
		return ctrl.Result{}, fmt.Errorf("list ssh routes: %w", err)
	}
	var allPolicies gatewayv1alpha1.NetworkAccessPolicyList
	if err := r.List(ctx, &allPolicies); err != nil {
		return ctrl.Result{}, fmt.Errorf("list networkaccesspolicies: %w", err)
	}
	byWS := map[string][]gatewayv1alpha1.NetworkAccessPolicy{}
	for i := range allPolicies.Items {
		p := allPolicies.Items[i]
		ws := p.Spec.Workspace
		if ws == "" {
			ws = p.Namespace
		}
		byWS[ws] = append(byWS[ws], p)
	}
	aclCM := gatewaypack.BuildSSHGatewayACLConfigMap(&gw, routes.Items, byWS)
	if err := r.syncConfigMap(ctx, aclCM); err != nil {
		if apierrors.IsNotFound(err) {
			return r.markNamespacePending(ctx, &gw, base, aclCM.Namespace)
		}
		return ctrl.Result{}, err
	}
	gw.Status.ACLConfigMap = aclCM.Namespace + "/" + aclCM.Name

	if err := r.ComputeGatewayStatus(ctx, &gw); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, r.writeStatus(ctx, &gw, base)
}

func (r *SSHGatewayReconciler) markNamespacePending(
	ctx context.Context,
	gw, base *gatewayv1alpha1.SSHGateway,
	ns string,
) (ctrl.Result, error) {
	gw.Status.Phase = wellknown.PhasePending
	kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
		Message: "ssh gateway spec is valid", ObservedGeneration: gw.Generation,
	})
	kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
		Type: condGateway, Status: metav1.ConditionFalse, Reason: "NamespaceNotFound",
		Message:            fmt.Sprintf("target namespace %q does not exist yet", ns),
		ObservedGeneration: gw.Generation,
	})
	if err := r.writeStatus(ctx, gw, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
}

func (r *SSHGatewayReconciler) syncService(ctx context.Context, desired *corev1.Service) error {
	var cur corev1.Service
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create sshgateway service %s/%s: %w", desired.Namespace, desired.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get sshgateway service %s/%s: %w", desired.Namespace, desired.Name, err)
	}
	// Preserve cluster-assigned ClusterIP while syncing gateway exposure settings.
	desired.Spec.ClusterIP = cur.Spec.ClusterIP
	desired.Spec.ClusterIPs = cur.Spec.ClusterIPs
	if apiequality.Semantic.DeepEqual(cur.Spec, desired.Spec) && maps.Equal(cur.Labels, desired.Labels) {
		return nil
	}
	cur.Spec = desired.Spec
	cur.Labels = desired.Labels
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update sshgateway service %s/%s: %w", cur.Namespace, cur.Name, err)
	}
	return nil
}

func (r *SSHGatewayReconciler) syncConfigMap(ctx context.Context, desired *corev1.ConfigMap) error {
	var cur corev1.ConfigMap
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create sshgateway acl configmap %s/%s: %w", desired.Namespace, desired.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get sshgateway acl configmap %s/%s: %w", desired.Namespace, desired.Name, err)
	}
	if maps.Equal(cur.Data, desired.Data) && maps.Equal(cur.Labels, desired.Labels) {
		return nil
	}
	cur.Data = desired.Data
	cur.Labels = desired.Labels
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update sshgateway acl configmap %s/%s: %w", cur.Namespace, cur.Name, err)
	}
	return nil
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
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
		Message: "ssh gateway spec is valid", ObservedGeneration: gw.Generation,
	})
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
