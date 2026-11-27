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
	"sort"
	"strings"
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
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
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

type sshPortKey struct {
	gateway string
	port    int32
}

// SSHRouteReconciler allocates an external port for one workload and computes
// its effective client-IP ACL from Workspace.spec.network, workspace NetworkAccessPolicies,
// and route overrides.
type SSHRouteReconciler struct {
	client.Client
	allocMu  sync.Mutex
	reserved map[sshPortKey]types.NamespacedName
}

// SetupWithManager registers the route controller.
func (r *SSHRouteReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.SSHRoute{}).
		Watches(&gatewayv1alpha1.SSHGateway{}, handler.EnqueueRequestsFromMapFunc(r.routesForGateway)).
		Watches(&gatewayv1alpha1.NetworkAccessPolicy{}, handler.EnqueueRequestsFromMapFunc(r.routesForNamespace)).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.routesForWorkspace)).
		Named("sshroute").
		Complete(r)
}

func (r *SSHRouteReconciler) routesForWorkspace(ctx context.Context, obj client.Object) []reconcile.Request {
	ns := wellknown.WorkspaceNamespace(obj.GetName())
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

	var wsObj workspacev1alpha1.Workspace
	var wsPtr *workspacev1alpha1.Workspace
	if wsName := strings.TrimSpace(route.Spec.Workspace); wsName != "" {
		if err := r.Get(ctx, client.ObjectKey{Name: wsName}, &wsObj); err == nil {
			wsPtr = &wsObj
		} else if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get workspace %s: %w", wsName, err)
		}
	}

	var wsPolicies gatewayv1alpha1.NetworkAccessPolicyList
	if err := r.List(ctx, &wsPolicies, client.InNamespace(route.Namespace)); err != nil {
		return ctrl.Result{}, fmt.Errorf("list networkaccesspolicies in %s: %w", route.Namespace, err)
	}
	clientIP, err := gatewaypack.CompileWorkspaceClientIPPolicy(wsPtr, wsPolicies.Items, route.Spec.AllowedCIDRs, route.Spec.DeniedCIDRs)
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

	gw, gwErr := r.resolveGateway(ctx, &route, wsPtr)
	if gwErr != nil {
		r.allocMu.Lock()
		r.releaseReservationLocked(req.NamespacedName)
		r.allocMu.Unlock()
		route.Status.Phase = phaseInvalid
		route.Status.GatewayName = ""
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "GatewayUnavailable",
			Message: gwErr.Error(), ObservedGeneration: route.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &route, base)
	}
	if gw == nil {
		r.allocMu.Lock()
		r.releaseReservationLocked(req.NamespacedName)
		r.allocMu.Unlock()
		route.Status.Phase = wellknown.PhasePending
		route.Status.GatewayName = ""
		route.Status.Host = ""
		route.Status.Port = 0
		route.Status.URL = ""
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
			Message: "route spec is valid", ObservedGeneration: route.Generation,
		})
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condGateway, Status: metav1.ConditionFalse, Reason: "GatewayPending",
			Message: "no active SSHGateway found yet", ObservedGeneration: route.Generation,
		})
		if err := r.writeStatus(ctx, &route, base); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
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
		r.reserved = map[sshPortKey]types.NamespacedName{}
	}

	port := route.Status.Port
	if port == 0 || (route.Status.GatewayName != "" && route.Status.GatewayName != gw.Name) {
		r.releaseReservationLocked(req.NamespacedName)
		taken, err := r.takenPorts(ctx, req.NamespacedName, gw.Name)
		if err != nil {
			return ctrl.Result{}, err
		}
		for pk, owner := range r.reserved {
			if pk.gateway == gw.Name && owner != req.NamespacedName {
				taken[pk.port] = true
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
	r.reserved[sshPortKey{gateway: gw.Name, port: port}] = req.NamespacedName

	host := gw.Spec.Host
	if host == "" {
		host = gatewaypack.SSHGatewayServiceName(gw) + "." + gatewaypack.SSHGatewayNamespace(gw) + ".svc"
	}
	if (route.Spec.Protocol == "http" || route.Spec.Protocol == "https") && route.Spec.Hostname != "" {
		host = route.Spec.Hostname
	}

	route.Status.GatewayName = gw.Name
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

func (r *SSHRouteReconciler) resolveGateway(
	ctx context.Context,
	route *gatewayv1alpha1.SSHRoute,
	wsObj *workspacev1alpha1.Workspace,
) (*gatewayv1alpha1.SSHGateway, error) {
	wsName := strings.TrimSpace(route.Spec.Workspace)
	dedicatedOnly := wsObj != nil && wsObj.Spec.Network != nil && wsObj.Spec.Network.GatewayAccessMode == gatewayv1alpha1.TenancyModeDedicated

	if ref := strings.TrimSpace(route.Spec.GatewayRef); ref != "" {
		var gw gatewayv1alpha1.SSHGateway
		if err := r.Get(ctx, client.ObjectKey{Name: ref}, &gw); err != nil {
			return nil, fmt.Errorf("sshgateway %q: %w", ref, err)
		}
		if gatewaypack.IsDedicatedSSHGateway(&gw) {
			if strings.TrimSpace(gw.Spec.Workspace) != wsName {
				return nil, fmt.Errorf("dedicated SSHGateway %q belongs to workspace %q, not %q", gw.Name, gw.Spec.Workspace, wsName)
			}
			return &gw, nil
		}
		if dedicatedOnly {
			return nil, fmt.Errorf("workspace %q requires a Dedicated SSHGateway (gatewayAccessMode=Dedicated); shared gateway %q is forbidden", wsName, gw.Name)
		}
		return &gw, nil
	}

	var list gatewayv1alpha1.SSHGatewayList
	if err := r.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list sshgateways: %w", err)
	}
	sort.Slice(list.Items, func(i, j int) bool { return list.Items[i].Name < list.Items[j].Name })

	// Prefer a Dedicated SSHGateway belonging to this workspace.
	for i := range list.Items {
		gw := &list.Items[i]
		if gw.DeletionTimestamp.IsZero() && gatewaypack.IsDedicatedSSHGateway(gw) && strings.TrimSpace(gw.Spec.Workspace) == wsName {
			return gw, nil
		}
	}
	if dedicatedOnly {
		return nil, fmt.Errorf("workspace %q requires a Dedicated SSHGateway (gatewayAccessMode=Dedicated) and none is provisioned", wsName)
	}
	// Fall back to a Shared SSHGateway.
	for i := range list.Items {
		gw := &list.Items[i]
		if gw.DeletionTimestamp.IsZero() && !gatewaypack.IsDedicatedSSHGateway(gw) {
			return gw, nil
		}
	}
	return nil, nil
}

func (r *SSHRouteReconciler) takenPorts(ctx context.Context, self types.NamespacedName, gwName string) (map[int32]bool, error) {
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
		if gwName != "" && rt.Status.GatewayName != "" && rt.Status.GatewayName != gwName {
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
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.gatewaysForAny)).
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

const finalizerSSHGateway = "gateway.scclabs.dev/sshgateway-cleanup"

// Reconcile validates the SSHGateway, enforces dedicated-gateway quota, ensures its entry Service
// (pushing workspace ingress allowlists into LoadBalancerSourceRanges on Dedicated gateways) and
// hot-reloaded client-IP ACL ConfigMap exist, and reports allocation status.
func (r *SSHGatewayReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var gw gatewayv1alpha1.SSHGateway
	if err := r.Get(ctx, req.NamespacedName, &gw); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !gw.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.cleanup(ctx, &gw)
	}
	base := gw.DeepCopy()

	if err := gatewaypack.ValidateSSHGateway(&gw); err != nil {
		if dErr := r.deleteMaterialized(ctx, &gw); dErr != nil {
			return ctrl.Result{}, dErr
		}
		gw.Status.Phase = phaseInvalid
		gw.Status.ServiceName = ""
		gw.Status.ACLConfigMap = ""
		gw.Status.AllocatedPorts = 0
		gw.Status.EffectiveSourceRanges = nil
		kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: gw.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &gw, base)
	}

	var workspacesList workspacev1alpha1.WorkspaceList
	if err := r.List(ctx, &workspacesList); err != nil {
		return ctrl.Result{}, fmt.Errorf("list workspaces: %w", err)
	}
	workspacesMap := make(map[string]*workspacev1alpha1.Workspace, len(workspacesList.Items))
	for i := range workspacesList.Items {
		ws := workspacesList.Items[i]
		workspacesMap[ws.Name] = &ws
	}

	if gatewaypack.IsDedicatedSSHGateway(&gw) {
		wsName := strings.TrimSpace(gw.Spec.Workspace)
		if wsObj := workspacesMap[wsName]; wsObj != nil && wsObj.Spec.Quota.MaxDedicatedGateways != 0 {
			limit := wsObj.Spec.Quota.MaxDedicatedGateways
			if limit < 0 {
				if dErr := r.deleteMaterialized(ctx, &gw); dErr != nil {
					return ctrl.Result{}, dErr
				}
				gw.Status.Phase = phaseInvalid
				gw.Status.ServiceName = ""
				gw.Status.ACLConfigMap = ""
				gw.Status.AllocatedPorts = 0
				gw.Status.EffectiveSourceRanges = nil
				msg := fmt.Sprintf("workspace %q disables dedicated gateways (maxDedicatedGateways=%d)", wsName, limit)
				kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
					Type: condValid, Status: metav1.ConditionFalse, Reason: "QuotaDisabled",
					Message: msg, ObservedGeneration: gw.Generation,
				})
				kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
					Type: condGateway, Status: metav1.ConditionFalse, Reason: "QuotaDisabled",
					Message: msg, ObservedGeneration: gw.Generation,
				})
				return ctrl.Result{}, r.writeStatus(ctx, &gw, base)
			}
			exceeded, count, qErr := checkDedicatedGatewayQuota(ctx, r.Client, wsName, "SSHGateway", gw.Name, limit)
			if qErr != nil {
				return ctrl.Result{}, qErr
			}
			if exceeded {
				if dErr := r.deleteMaterialized(ctx, &gw); dErr != nil {
					return ctrl.Result{}, dErr
				}
				gw.Status.Phase = phaseInvalid
				gw.Status.ServiceName = ""
				gw.Status.ACLConfigMap = ""
				gw.Status.AllocatedPorts = 0
				gw.Status.EffectiveSourceRanges = nil
				msg := fmt.Sprintf("workspace %q dedicated gateway quota exceeded (%d > maxDedicatedGateways %d)", wsName, count, wsObj.Spec.Quota.MaxDedicatedGateways)
				kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
					Type: condValid, Status: metav1.ConditionFalse, Reason: "QuotaExceeded",
					Message: msg, ObservedGeneration: gw.Generation,
				})
				kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
					Type: condGateway, Status: metav1.ConditionFalse, Reason: "QuotaExceeded",
					Message: msg, ObservedGeneration: gw.Generation,
				})
				return ctrl.Result{}, r.writeStatus(ctx, &gw, base)
			}
		}
	}

	if kubeutil.AddFinalizer(&gw, finalizerSSHGateway) {
		if err := r.Patch(ctx, &gw, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add sshgateway finalizer: %w", err)
		}
		base = gw.DeepCopy()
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
		ws := strings.TrimSpace(p.Spec.Workspace)
		if ws != "" && p.Namespace != "" && wellknown.WorkspaceNamespace(ws) != p.Namespace {
			continue
		}
		if ws == "" {
			ws = p.Namespace
		}
		byWS[ws] = append(byWS[ws], p)
	}

	effectiveSourceRanges := gw.Spec.LoadBalancerSourceRanges
	if gatewaypack.IsDedicatedSSHGateway(&gw) {
		wsName := strings.TrimSpace(gw.Spec.Workspace)
		if cip, err := gatewaypack.CompileWorkspaceClientIPPolicy(workspacesMap[wsName], byWS[wsName], nil, nil); err == nil && cip != nil {
			switch {
			case cip.DenyAll:
				effectiveSourceRanges = []string{"0.0.0.0/32"}
			case len(cip.AllowCIDRs) > 0:
				if merged, mErr := gatewaypack.IntersectCIDRLists(gw.Spec.LoadBalancerSourceRanges, cip.AllowCIDRs); mErr == nil {
					if len(merged) == 0 && len(gw.Spec.LoadBalancerSourceRanges) > 0 {
						effectiveSourceRanges = []string{"0.0.0.0/32"}
					} else {
						effectiveSourceRanges = merged
					}
				}
			}
		}
	}

	svc := gatewaypack.BuildSSHGatewayServiceWithSourceRanges(&gw, effectiveSourceRanges)
	if err := r.syncService(ctx, svc); err != nil {
		if apierrors.IsNotFound(err) {
			return r.markNamespacePending(ctx, &gw, base, svc.Namespace)
		}
		return ctrl.Result{}, err
	}
	gw.Status.ServiceName = svc.Namespace + "/" + svc.Name
	gw.Status.EffectiveSourceRanges = svc.Spec.LoadBalancerSourceRanges

	aclCM := gatewaypack.BuildSSHGatewayACLConfigMapForWorkspaces(&gw, routes.Items, workspacesMap, byWS)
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
		rt := &routes.Items[i]
		if rt.Status.Port <= 0 {
			continue
		}
		if rt.Status.GatewayName != "" && gw.Name != "" && rt.Status.GatewayName != gw.Name {
			continue
		}
		if gatewaypack.IsDedicatedSSHGateway(gw) && rt.Spec.Workspace != strings.TrimSpace(gw.Spec.Workspace) {
			continue
		}
		allocated++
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

func (r *SSHGatewayReconciler) deleteMaterialized(ctx context.Context, gw *gatewayv1alpha1.SSHGateway) error {
	ns := gatewaypack.SSHGatewayNamespace(gw)
	if svcName := gatewaypack.SSHGatewayServiceName(gw); svcName != "" {
		if err := kubeutil.DeleteIfExists(ctx, r.Client, &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: svcName},
		}); err != nil {
			return err
		}
	}
	if cmName := gatewaypack.SSHGatewayACLConfigMapName(gw); cmName != "" {
		if err := kubeutil.DeleteIfExists(ctx, r.Client, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: cmName},
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *SSHGatewayReconciler) cleanup(ctx context.Context, gw *gatewayv1alpha1.SSHGateway) error {
	if err := r.deleteMaterialized(ctx, gw); err != nil {
		return err
	}
	if kubeutil.HasFinalizer(gw, finalizerSSHGateway) {
		base := gw.DeepCopy()
		kubeutil.RemoveFinalizer(gw, finalizerSSHGateway)
		if err := r.Patch(ctx, gw, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("remove sshgateway finalizer: %w", err)
		}
	}
	return nil
}

func (r *SSHGatewayReconciler) writeStatus(ctx context.Context, gw, base *gatewayv1alpha1.SSHGateway) error {
	gw.Status.ObservedGeneration = gw.Generation
	if err := r.Status().Patch(ctx, gw, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch sshgateway status: %w", err)
	}
	return nil
}
