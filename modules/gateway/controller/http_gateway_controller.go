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
	"time"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

const (
	condProgrammed        = "Programmed"
	condAIGatewayReady    = "AIGatewayReady"
	finalizerHTTPGateway  = "gateway.scclabs.dev/httpgateway-cleanup"
	finalizerGatewayRoute = "gateway.scclabs.dev/gatewayroute-cleanup"
)

// HTTPGatewayReconciler manages cluster-wide L7 Kubernetes Gateway API entry points.
type HTTPGatewayReconciler struct {
	client.Client
	RESTMapper meta.RESTMapper
}

// SetupWithManager registers the HTTPGateway controller.
func (r *HTTPGatewayReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RESTMapper == nil {
		r.RESTMapper = mgr.GetRESTMapper()
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.HTTPGateway{}).
		Watches(&gatewayv1alpha1.GatewayRoute{}, handler.EnqueueRequestsFromMapFunc(r.gatewaysForRoute)).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.gatewaysForRoute)).
		Watches(&gatewayv1alpha1.NetworkAccessPolicy{}, handler.EnqueueRequestsFromMapFunc(r.gatewaysForRoute)).
		Named("httpgateway").
		Complete(r)
}

func (r *HTTPGatewayReconciler) gatewaysForRoute(ctx context.Context, _ client.Object) []reconcile.Request {
	var list gatewayv1alpha1.HTTPGatewayList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

// Reconcile drives an HTTPGateway to its declared Kubernetes Gateway API state.
func (r *HTTPGatewayReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var gw gatewayv1alpha1.HTTPGateway
	if err := r.Get(ctx, req.NamespacedName, &gw); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !gw.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.cleanup(ctx, &gw)
	}

	base := gw.DeepCopy()
	if err := gatewaypack.ValidateHTTPGateway(&gw); err != nil {
		if dErr := r.deleteMaterialized(ctx, &gw); dErr != nil {
			return ctrl.Result{}, dErr
		}
		gw.Status.Phase = phaseInvalid
		gw.Status.MaterializedObject = ""
		gw.Status.ClientTrafficPolicyObject = ""
		gw.Status.EffectiveSourceRanges = nil
		kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: gw.Generation,
		})
		kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
			Type: condProgrammed, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: gw.Generation,
		})
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &gw, base)
	}

	var effectiveSourceRanges []string
	if gatewaypack.IsDedicatedHTTPGateway(&gw) {
		wsName := strings.TrimSpace(gw.Spec.Workspace)
		var wsObj workspacev1alpha1.Workspace
		var wsPtr *workspacev1alpha1.Workspace
		if err := r.Get(ctx, client.ObjectKey{Name: wsName}, &wsObj); err == nil {
			wsPtr = &wsObj
			if limit := wsObj.Spec.Quota.MaxDedicatedGateways; limit != 0 {
				if limit < 0 {
					if dErr := r.deleteMaterialized(ctx, &gw); dErr != nil {
						return ctrl.Result{}, dErr
					}
					gw.Status.Phase = phaseInvalid
					gw.Status.MaterializedObject = ""
					gw.Status.ClientTrafficPolicyObject = ""
					gw.Status.EffectiveSourceRanges = nil
					msg := fmt.Sprintf("workspace %q disables dedicated gateways (maxDedicatedGateways=%d)", wsName, limit)
					kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
						Type: condValid, Status: metav1.ConditionFalse, Reason: "QuotaDisabled",
						Message: msg, ObservedGeneration: gw.Generation,
					})
					kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
						Type: condProgrammed, Status: metav1.ConditionFalse, Reason: "QuotaDisabled",
						Message: msg, ObservedGeneration: gw.Generation,
					})
					return ctrl.Result{}, r.writeStatusIfChanged(ctx, &gw, base)
				}
				exceeded, count, qErr := checkDedicatedGatewayQuota(ctx, r.Client, wsName, "HTTPGateway", gw.Name, limit)
				if qErr != nil {
					return ctrl.Result{}, qErr
				}
				if exceeded {
					if dErr := r.deleteMaterialized(ctx, &gw); dErr != nil {
						return ctrl.Result{}, dErr
					}
					gw.Status.Phase = phaseInvalid
					gw.Status.MaterializedObject = ""
					gw.Status.ClientTrafficPolicyObject = ""
					gw.Status.EffectiveSourceRanges = nil
					msg := fmt.Sprintf("workspace %q dedicated gateway quota exceeded (%d > maxDedicatedGateways %d)", wsName, count, limit)
					kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
						Type: condValid, Status: metav1.ConditionFalse, Reason: "QuotaExceeded",
						Message: msg, ObservedGeneration: gw.Generation,
					})
					kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
						Type: condProgrammed, Status: metav1.ConditionFalse, Reason: "QuotaExceeded",
						Message: msg, ObservedGeneration: gw.Generation,
					})
					return ctrl.Result{}, r.writeStatusIfChanged(ctx, &gw, base)
				}
			}
		} else if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get workspace %s: %w", wsName, err)
		}

		var wsPolicies gatewayv1alpha1.NetworkAccessPolicyList
		if err := r.List(ctx, &wsPolicies, client.InNamespace(wellknown.WorkspaceNamespace(wsName))); err != nil {
			return ctrl.Result{}, fmt.Errorf("list networkaccesspolicies in %s: %w", wsName, err)
		}
		if cip, err := gatewaypack.CompileWorkspaceClientIPPolicy(wsPtr, wsPolicies.Items, nil, nil); err == nil && cip != nil {
			if cip.DenyAll {
				effectiveSourceRanges = []string{"0.0.0.0/32"}
			} else {
				effectiveSourceRanges = cip.AllowCIDRs
			}
		}
	}
	attached, err := r.countAttachedRoutes(ctx, &gw)
	if err != nil {
		return ctrl.Result{}, err
	}

	applyBaseStatus := func() {
		gw.Status.EffectiveSourceRanges = effectiveSourceRanges
		gw.Status.AttachedRoutes = attached
		kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
			Message: "gateway spec is valid", ObservedGeneration: gw.Generation,
		})
	}

	if !crdInstalled(r.RESTMapper, gatewaypack.GatewayAPIGatewayGVK) {
		applyBaseStatus()
		gw.Status.Phase = wellknown.PhasePending
		gw.Status.MaterializedObject = ""
		gw.Status.ClientTrafficPolicyObject = ""
		kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
			Type: condProgrammed, Status: metav1.ConditionFalse, Reason: "GatewayAPINotInstalled",
			Message:            "gateway.networking.k8s.io/v1 Gateway CRD is not served by this cluster",
			ObservedGeneration: gw.Generation,
		})
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &gw, base)
	}

	if kubeutil.AddFinalizer(&gw, finalizerHTTPGateway) {
		if err := r.Patch(ctx, &gw, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add httpgateway finalizer: %w", err)
		}
		base = gw.DeepCopy()
	}
	applyBaseStatus()

	desired := gatewaypack.BuildGatewayObject(&gw)
	if err := applyUnstructured(ctx, r.Client, desired); err != nil {
		if apierrors.IsNotFound(err) {
			gw.Status.Phase = wellknown.PhasePending
			gw.Status.MaterializedObject = ""
			gw.Status.ClientTrafficPolicyObject = ""
			kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
				Type: condProgrammed, Status: metav1.ConditionFalse, Reason: "NamespaceNotFound",
				Message:            fmt.Sprintf("target namespace %q does not exist yet", desired.GetNamespace()),
				ObservedGeneration: gw.Generation,
			})
			if statusErr := r.writeStatusIfChanged(ctx, &gw, base); statusErr != nil {
				return ctrl.Result{}, statusErr
			}
			return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
		}
		return ctrl.Result{}, err
	}

	ctpName, err := r.syncClientTrafficPolicy(ctx, &gw)
	if err != nil {
		return ctrl.Result{}, err
	}

	gw.Status.Phase = wellknown.PhaseRunning
	gw.Status.MaterializedObject = fmt.Sprintf("Gateway/%s/%s", desired.GetNamespace(), desired.GetName())
	gw.Status.ClientTrafficPolicyObject = ctpName
	kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
		Type: condProgrammed, Status: metav1.ConditionTrue, Reason: "Programmed",
		Message:            fmt.Sprintf("Gateway %s/%s synced (%d attached routes)", desired.GetNamespace(), desired.GetName(), attached),
		ObservedGeneration: gw.Generation,
	})
	return ctrl.Result{}, r.writeStatusIfChanged(ctx, &gw, base)
}

func (r *HTTPGatewayReconciler) syncClientTrafficPolicy(ctx context.Context, gw *gatewayv1alpha1.HTTPGateway) (string, error) {
	if !crdInstalled(r.RESTMapper, gatewaypack.EnvoyClientTrafficPolicyGVK) {
		return "", nil
	}
	dialect := gw.Spec.PolicyDialect
	if dialect == "" {
		dialect = gatewaypack.DialectAuto
	}
	if dialect != gatewaypack.DialectAuto && dialect != gatewaypack.DialectEnvoyGateway {
		if err := r.deleteClientTrafficPolicyIfExists(ctx, gw); err != nil {
			return "", err
		}
		return "", nil
	}
	desired := gatewaypack.BuildEnvoyClientTrafficPolicy(gw)
	if desired == nil {
		if err := r.deleteClientTrafficPolicyIfExists(ctx, gw); err != nil {
			return "", err
		}
		return "", nil
	}
	if err := applyUnstructured(ctx, r.Client, desired); err != nil {
		return "", err
	}
	return fmt.Sprintf("ClientTrafficPolicy/%s/%s", desired.GetNamespace(), desired.GetName()), nil
}

func (r *HTTPGatewayReconciler) deleteClientTrafficPolicyIfExists(ctx context.Context, gw *gatewayv1alpha1.HTTPGateway) error {
	if !crdInstalled(r.RESTMapper, gatewaypack.EnvoyClientTrafficPolicyGVK) {
		return nil
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gatewaypack.EnvoyClientTrafficPolicyGVK)
	obj.SetNamespace(gatewaypack.HTTPGatewayNamespace(gw))
	obj.SetName(gatewaypack.ClientTrafficPolicyObjectName(gw))
	return kubeutil.DeleteIfExists(ctx, r.Client, obj)
}

func (r *HTTPGatewayReconciler) countAttachedRoutes(ctx context.Context, gw *gatewayv1alpha1.HTTPGateway) (int32, error) {
	var routes gatewayv1alpha1.GatewayRouteList
	if err := r.List(ctx, &routes); err != nil {
		return 0, fmt.Errorf("list gatewayroutes: %w", err)
	}
	var count int32
	for i := range routes.Items {
		rt := &routes.Items[i]
		if !rt.DeletionTimestamp.IsZero() {
			continue
		}
		ref := strings.TrimSpace(rt.Spec.GatewayRef)
		if ref == gw.Name {
			count++
			continue
		}
		if ref == "" {
			if gatewaypack.IsDedicatedHTTPGateway(gw) && strings.TrimSpace(gw.Spec.Workspace) == rt.Spec.Workspace {
				count++
			} else if !gatewaypack.IsDedicatedHTTPGateway(gw) && gw.Name == gatewaypack.DefaultHTTPGatewayName {
				count++
			}
		}
	}
	return count, nil
}

func (r *HTTPGatewayReconciler) deleteMaterialized(ctx context.Context, gw *gatewayv1alpha1.HTTPGateway) error {
	if err := r.deleteClientTrafficPolicyIfExists(ctx, gw); err != nil {
		return err
	}
	if crdInstalled(r.RESTMapper, gatewaypack.GatewayAPIGatewayGVK) {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(gatewaypack.GatewayAPIGatewayGVK)
		obj.SetNamespace(gatewaypack.HTTPGatewayNamespace(gw))
		obj.SetName(gw.Name)
		if err := kubeutil.DeleteIfExists(ctx, r.Client, obj); err != nil {
			return err
		}
	}
	return nil
}

func (r *HTTPGatewayReconciler) cleanup(ctx context.Context, gw *gatewayv1alpha1.HTTPGateway) error {
	if err := r.deleteMaterialized(ctx, gw); err != nil {
		return err
	}
	if kubeutil.HasFinalizer(gw, finalizerHTTPGateway) {
		base := gw.DeepCopy()
		kubeutil.RemoveFinalizer(gw, finalizerHTTPGateway)
		if err := r.Patch(ctx, gw, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("remove httpgateway finalizer: %w", err)
		}
	}
	return nil
}

func (r *HTTPGatewayReconciler) writeStatusIfChanged(ctx context.Context, gw, base *gatewayv1alpha1.HTTPGateway) error {
	gw.Status.ObservedGeneration = gw.Generation
	if apiequality.Semantic.DeepEqual(base.Status, gw.Status) {
		return nil
	}
	if err := r.Status().Patch(ctx, gw, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch httpgateway status: %w", err)
	}
	return nil
}

// GatewayRouteReconciler compiles workspace GatewayRoutes exclusively into
// Kubernetes Gateway API HTTPRoute objects (plus optional Envoy Gateway
// SecurityPolicy objects for client-IP ACLs and edge authentication).
type GatewayRouteReconciler struct {
	client.Client
	RESTMapper meta.RESTMapper
}

// SetupWithManager registers the GatewayRoute controller.
func (r *GatewayRouteReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RESTMapper == nil {
		r.RESTMapper = mgr.GetRESTMapper()
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.GatewayRoute{}).
		Watches(&gatewayv1alpha1.HTTPGateway{}, handler.EnqueueRequestsFromMapFunc(r.routesForHTTPGateway)).
		Watches(&gatewayv1alpha1.NetworkAccessPolicy{}, handler.EnqueueRequestsFromMapFunc(r.routesForNamespace)).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.routesForWorkspace)).
		Watches(&inferv1alpha1.InferService{}, handler.EnqueueRequestsFromMapFunc(r.routesForInferService)).
		Named("gatewayroute").
		Complete(r)
}

func (r *GatewayRouteReconciler) routesForInferService(ctx context.Context, obj client.Object) []reconcile.Request {
	ns := obj.GetNamespace()
	if ns == "" {
		return nil
	}
	var list gatewayv1alpha1.GatewayRouteList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		rt := &list.Items[i]
		kind := rt.Spec.TargetKind
		if (kind == "" || kind == "infer") && rt.Spec.TargetName == obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(rt)})
		}
	}
	return reqs
}

func (r *GatewayRouteReconciler) routesForWorkspace(ctx context.Context, obj client.Object) []reconcile.Request {
	ns := wellknown.WorkspaceNamespace(obj.GetName())
	var list gatewayv1alpha1.GatewayRouteList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

func (r *GatewayRouteReconciler) routesForHTTPGateway(ctx context.Context, _ client.Object) []reconcile.Request {
	var list gatewayv1alpha1.GatewayRouteList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

func (r *GatewayRouteReconciler) routesForNamespace(ctx context.Context, obj client.Object) []reconcile.Request {
	ns := obj.GetNamespace()
	if ns == "" {
		return nil
	}
	var list gatewayv1alpha1.GatewayRouteList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

// Reconcile projects a GatewayRoute onto a Gateway API HTTPRoute and optional edge SecurityPolicy.
func (r *GatewayRouteReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var route gatewayv1alpha1.GatewayRoute
	if err := r.Get(ctx, req.NamespacedName, &route); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !route.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.cleanup(ctx, &route)
	}

	base := route.DeepCopy()
	if kubeutil.AddFinalizer(&route, finalizerGatewayRoute) {
		if err := r.Patch(ctx, &route, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add gatewayroute finalizer: %w", err)
		}
		base = route.DeepCopy()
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

	gw, gwErr := r.resolveGateway(ctx, &route)
	if gwErr != nil {
		if err := r.deleteMaterialized(ctx, &route); err != nil {
			return ctrl.Result{}, err
		}
		r.setInvalid(&route, "GatewayNotFound", gwErr.Error())
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
	}
	if gw == nil {
		if err := r.deleteMaterialized(ctx, &route); err != nil {
			return ctrl.Result{}, err
		}
		if wsPtr != nil && wsPtr.Spec.Network != nil && wsPtr.Spec.Network.GatewayAccessMode == gatewayv1alpha1.TenancyModeDedicated {
			r.setInvalid(&route, "DedicatedGatewayRequired", fmt.Sprintf("workspace %q requires a Dedicated HTTPGateway (gatewayAccessMode=Dedicated)", wsPtr.Name))
			return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
		}
		route.Status.Phase = wellknown.PhasePending
		route.Status.ResolvedHost = ""
		route.Status.URL = ""
		route.Status.MaterializedObject = ""
		route.Status.SecurityPolicyObject = ""
		route.Status.TrafficPolicyObject = ""
		route.Status.AIGatewayRouteObject = ""
		route.Status.AIGatewayMode = ""
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
			Message: "route spec is valid", ObservedGeneration: route.Generation,
		})
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condProgrammed, Status: metav1.ConditionFalse, Reason: "GatewayPending",
			Message: "no active HTTPGateway found yet", ObservedGeneration: route.Generation,
		})
		if err := r.writeStatusIfChanged(ctx, &route, base); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}

	var wsPolicies gatewayv1alpha1.NetworkAccessPolicyList
	if err := r.List(ctx, &wsPolicies, client.InNamespace(route.Namespace)); err != nil {
		return ctrl.Result{}, fmt.Errorf("list networkaccesspolicies in %s: %w", route.Namespace, err)
	}

	inferTarget, err := r.resolveInferRouteTarget(ctx, &route)
	if err != nil {
		return ctrl.Result{}, err
	}

	res, err := gatewaypack.ResolveGatewayRouteWithInfer(&route, gw, wsPtr, wsPolicies.Items, inferTarget)
	if err != nil {
		if delErr := r.deleteMaterialized(ctx, &route); delErr != nil {
			return ctrl.Result{}, delErr
		}
		r.setInvalid(&route, "InvalidSpec", err.Error())
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
	}

	route.Status.EffectiveClientAllowCIDRs = nil
	route.Status.EffectiveClientDenyCIDRs = nil
	if res.ClientIPPolicy != nil {
		route.Status.EffectiveClientAllowCIDRs = res.ClientIPPolicy.AllowCIDRs
		route.Status.EffectiveClientDenyCIDRs = res.ClientIPPolicy.DenyCIDRs
	}

	if route.Spec.Disabled {
		if err := r.deleteMaterialized(ctx, &route); err != nil {
			return ctrl.Result{}, err
		}
		route.Status.Phase = gatewaypack.PhaseDisabled
		route.Status.ResolvedHost = res.Host
		route.Status.URL = res.URL
		route.Status.MaterializedObject = ""
		route.Status.SecurityPolicyObject = ""
		route.Status.TrafficPolicyObject = ""
		route.Status.AIGatewayRouteObject = ""
		route.Status.AIGatewayMode = ""
		route.Status.ActiveBackends = nil
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
			Message: "route spec is valid", ObservedGeneration: route.Generation,
		})
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condProgrammed, Status: metav1.ConditionFalse, Reason: "Disabled",
			Message: "route is disabled", ObservedGeneration: route.Generation,
		})
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
	}

	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
		Message: "route spec is valid", ObservedGeneration: route.Generation,
	})

	if !crdInstalled(r.RESTMapper, gatewaypack.GatewayAPIHTTPRouteGVK) {
		route.Status.Phase = wellknown.PhasePending
		route.Status.ResolvedHost = res.Host
		route.Status.URL = res.URL
		route.Status.MaterializedObject = ""
		route.Status.SecurityPolicyObject = ""
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condProgrammed, Status: metav1.ConditionFalse, Reason: "GatewayAPINotInstalled",
			Message:            "gateway.networking.k8s.io/v1 HTTPRoute CRD is not served by this cluster",
			ObservedGeneration: route.Generation,
		})
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
	}

	desired := gatewaypack.BuildGatewayHTTPRoute(&route, res)
	if err := controllerutil.SetControllerReference(&route, desired, r.Scheme()); err != nil {
		return ctrl.Result{}, fmt.Errorf("own httproute: %w", err)
	}
	if err := applyUnstructured(ctx, r.Client, desired); err != nil {
		return ctrl.Result{}, err
	}

	secPolicyName, err := r.syncEdgeSecurityPolicy(ctx, &route, gw, res)
	if err != nil {
		return ctrl.Result{}, err
	}
	trafficPolicyName, err := r.syncBackendTrafficPolicy(ctx, &route, gw, res)
	if err != nil {
		return ctrl.Result{}, err
	}
	aiRouteName, aiMode, err := r.syncAIGateway(ctx, &route, gw, res)
	if err != nil {
		return ctrl.Result{}, err
	}

	route.Status.Phase = wellknown.PhaseRunning
	route.Status.ResolvedHost = res.Host
	route.Status.URL = res.URL
	route.Status.MaterializedObject = "HTTPRoute/" + desired.GetName()
	route.Status.SecurityPolicyObject = secPolicyName
	route.Status.TrafficPolicyObject = trafficPolicyName
	route.Status.AIGatewayRouteObject = aiRouteName
	route.Status.AIGatewayMode = aiMode
	route.Status.ActiveBackends = res.ActiveBackends
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condProgrammed, Status: metav1.ConditionTrue, Reason: "Programmed",
		Message:            fmt.Sprintf("%s -> %s via HTTPRoute/%s", res.URL, strings.Join(res.ActiveBackends, ","), desired.GetName()),
		ObservedGeneration: route.Generation,
	})
	return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
}

func (r *GatewayRouteReconciler) resolveInferRouteTarget(ctx context.Context, route *gatewayv1alpha1.GatewayRoute) (*gatewaypack.InferRouteTarget, error) {
	if route == nil || len(route.Spec.Backends) > 0 {
		return nil, nil
	}
	tk := route.Spec.TargetKind
	if tk != "" && tk != "infer" {
		return nil, nil
	}
	var isvc inferv1alpha1.InferService
	err := r.Get(ctx, client.ObjectKey{Namespace: route.Namespace, Name: route.Spec.TargetName}, &isvc)
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get target inferservice %s: %w", route.Spec.TargetName, err)
	}
	target := &gatewaypack.InferRouteTarget{}
	if isvc.Status.RolloutState == "Canary" && isvc.Status.StableService != "" && isvc.Status.CanaryService != "" {
		target.CanaryActive = true
		target.StableService = isvc.Status.StableService
		target.CanaryService = isvc.Status.CanaryService
		target.CanaryWeight = isvc.Status.CanaryTrafficPercent
		return target, nil
	}
	if isvc.Status.InferencePoolName != "" {
		switch {
		case crdInstalled(r.RESTMapper, gatewaypack.GAIEInferencePoolV1GVK):
			target.InferencePoolName = isvc.Status.InferencePoolName
			target.InferencePoolGroup = gatewaypack.GAIEInferencePoolV1GVK.Group
		case crdInstalled(r.RESTMapper, gatewaypack.GAIEInferencePoolV1Alpha2GVK):
			target.InferencePoolName = isvc.Status.InferencePoolName
			target.InferencePoolGroup = gatewaypack.GAIEInferencePoolV1Alpha2GVK.Group
		}
	}
	return target, nil
}

func (r *GatewayRouteReconciler) syncBackendTrafficPolicy(
	ctx context.Context,
	route *gatewayv1alpha1.GatewayRoute,
	gw *gatewayv1alpha1.HTTPGateway,
	res *gatewaypack.ResolvedGatewayRoute,
) (string, error) {
	if !crdInstalled(r.RESTMapper, gatewaypack.EnvoyBackendTrafficPolicyGVK) {
		return "", nil
	}
	dialect := gatewaypack.DialectAuto
	if gw != nil && gw.Spec.PolicyDialect != "" {
		dialect = gw.Spec.PolicyDialect
	}
	if dialect != gatewaypack.DialectAuto && dialect != gatewaypack.DialectEnvoyGateway {
		if err := r.deleteBackendTrafficPolicyIfExists(ctx, route); err != nil {
			return "", err
		}
		return "", nil
	}
	desired := gatewaypack.BuildEnvoyBackendTrafficPolicy(route, gw, res)
	if desired == nil {
		if err := r.deleteBackendTrafficPolicyIfExists(ctx, route); err != nil {
			return "", err
		}
		return "", nil
	}
	if err := controllerutil.SetControllerReference(route, desired, r.Scheme()); err != nil {
		return "", fmt.Errorf("own backendtrafficpolicy: %w", err)
	}
	if err := applyUnstructured(ctx, r.Client, desired); err != nil {
		return "", err
	}
	return "BackendTrafficPolicy/" + desired.GetName(), nil
}

func (r *GatewayRouteReconciler) syncEdgeSecurityPolicy(
	ctx context.Context,
	route *gatewayv1alpha1.GatewayRoute,
	gw *gatewayv1alpha1.HTTPGateway,
	res *gatewaypack.ResolvedGatewayRoute,
) (string, error) {
	if !crdInstalled(r.RESTMapper, gatewaypack.EnvoySecurityPolicyGVK) {
		return "", nil
	}
	dialect := gatewaypack.DialectAuto
	if gw != nil && gw.Spec.PolicyDialect != "" {
		dialect = gw.Spec.PolicyDialect
	}
	if dialect != gatewaypack.DialectAuto && dialect != gatewaypack.DialectEnvoyGateway {
		if err := r.deleteSecurityPolicyIfExists(ctx, route); err != nil {
			return "", err
		}
		return "", nil
	}
	desired := gatewaypack.BuildEnvoySecurityPolicy(route, gw, res)
	if desired == nil {
		if err := r.deleteSecurityPolicyIfExists(ctx, route); err != nil {
			return "", err
		}
		return "", nil
	}
	if err := controllerutil.SetControllerReference(route, desired, r.Scheme()); err != nil {
		return "", fmt.Errorf("own securitypolicy: %w", err)
	}
	if err := applyUnstructured(ctx, r.Client, desired); err != nil {
		return "", err
	}
	if crdInstalled(r.RESTMapper, gatewaypack.GatewayAPIReferenceGrantGVK) {
		if rg := gatewaypack.BuildEnvoyExtAuthReferenceGrant(route, gw, res); rg != nil {
			if err := applyUnstructured(ctx, r.Client, rg); err != nil {
				return "", err
			}
		}
	}
	return "SecurityPolicy/" + desired.GetName(), nil
}

func (r *GatewayRouteReconciler) resolveGateway(ctx context.Context, route *gatewayv1alpha1.GatewayRoute) (*gatewayv1alpha1.HTTPGateway, error) {
	ref := strings.TrimSpace(route.Spec.GatewayRef)
	var gw gatewayv1alpha1.HTTPGateway
	if ref != "" {
		if err := r.Get(ctx, client.ObjectKey{Name: ref}, &gw); err != nil {
			return nil, fmt.Errorf("httpgateway %q: %w", ref, err)
		}
		return &gw, nil
	}
	// When gatewayRef is omitted, prefer an active Dedicated HTTPGateway owned by this workspace.
	var list gatewayv1alpha1.HTTPGatewayList
	if err := r.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list httpgateways: %w", err)
	}
	sort.Slice(list.Items, func(i, j int) bool { return list.Items[i].Name < list.Items[j].Name })
	wsName := strings.TrimSpace(route.Spec.Workspace)
	for i := range list.Items {
		cand := &list.Items[i]
		if !cand.DeletionTimestamp.IsZero() {
			continue
		}
		if gatewaypack.IsDedicatedHTTPGateway(cand) && strings.TrimSpace(cand.Spec.Workspace) == wsName {
			return cand, nil
		}
	}
	for i := range list.Items {
		cand := &list.Items[i]
		if !cand.DeletionTimestamp.IsZero() && cand.Name == gatewaypack.DefaultHTTPGatewayName {
			continue
		}
		if cand.Name == gatewaypack.DefaultHTTPGatewayName {
			return cand, nil
		}
	}
	return nil, nil
}

// checkDedicatedGatewayQuota counts all active Dedicated HTTP and SSH gateways for a workspace
// in deterministic (CreationTimestamp, Kind, Name) order and reports whether this gateway exceeds limit.
func checkDedicatedGatewayQuota(ctx context.Context, c client.Client, workspace, kind, name string, limit int32) (exceeded bool, total int32, err error) {
	type entry struct {
		ts   int64
		kind string
		name string
	}
	var entries []entry
	var httpList gatewayv1alpha1.HTTPGatewayList
	if err := c.List(ctx, &httpList); err != nil {
		return false, 0, fmt.Errorf("list httpgateways for quota: %w", err)
	}
	for i := range httpList.Items {
		g := &httpList.Items[i]
		if g.DeletionTimestamp.IsZero() && gatewaypack.IsDedicatedHTTPGateway(g) && strings.TrimSpace(g.Spec.Workspace) == workspace {
			entries = append(entries, entry{ts: g.CreationTimestamp.UnixNano(), kind: "HTTPGateway", name: g.Name})
		}
	}
	var sshList gatewayv1alpha1.SSHGatewayList
	if err := c.List(ctx, &sshList); err != nil {
		return false, 0, fmt.Errorf("list sshgateways for quota: %w", err)
	}
	for i := range sshList.Items {
		g := &sshList.Items[i]
		if g.DeletionTimestamp.IsZero() && gatewaypack.IsDedicatedSSHGateway(g) && strings.TrimSpace(g.Spec.Workspace) == workspace {
			entries = append(entries, entry{ts: g.CreationTimestamp.UnixNano(), kind: "SSHGateway", name: g.Name})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ts != entries[j].ts {
			return entries[i].ts < entries[j].ts
		}
		if entries[i].kind != entries[j].kind {
			return entries[i].kind < entries[j].kind
		}
		return entries[i].name < entries[j].name
	})
	for idx, e := range entries {
		if e.kind == kind && e.name == name {
			return int32(idx+1) > limit, int32(len(entries)), nil
		}
	}
	return int32(len(entries)) > limit, int32(len(entries)), nil
}

func (r *GatewayRouteReconciler) deleteHTTPRouteIfExists(ctx context.Context, route *gatewayv1alpha1.GatewayRoute) error {
	if !crdInstalled(r.RESTMapper, gatewaypack.GatewayAPIHTTPRouteGVK) {
		return nil
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gatewaypack.GatewayAPIHTTPRouteGVK)
	obj.SetNamespace(route.Namespace)
	obj.SetName(gatewaypack.GatewayRouteObjectName(route))
	return kubeutil.DeleteIfExists(ctx, r.Client, obj)
}

func (r *GatewayRouteReconciler) deleteSecurityPolicyIfExists(ctx context.Context, route *gatewayv1alpha1.GatewayRoute) error {
	if !crdInstalled(r.RESTMapper, gatewaypack.EnvoySecurityPolicyGVK) {
		return nil
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gatewaypack.EnvoySecurityPolicyGVK)
	obj.SetNamespace(route.Namespace)
	obj.SetName(gatewaypack.GatewayRouteObjectName(route))
	return kubeutil.DeleteIfExists(ctx, r.Client, obj)
}

func (r *GatewayRouteReconciler) deleteBackendTrafficPolicyIfExists(ctx context.Context, route *gatewayv1alpha1.GatewayRoute) error {
	if !crdInstalled(r.RESTMapper, gatewaypack.EnvoyBackendTrafficPolicyGVK) {
		return nil
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gatewaypack.EnvoyBackendTrafficPolicyGVK)
	obj.SetNamespace(route.Namespace)
	obj.SetName(gatewaypack.GatewayRouteObjectName(route))
	return kubeutil.DeleteIfExists(ctx, r.Client, obj)
}

func (r *GatewayRouteReconciler) syncAIGateway(
	ctx context.Context,
	route *gatewayv1alpha1.GatewayRoute,
	gw *gatewayv1alpha1.HTTPGateway,
	res *gatewaypack.ResolvedGatewayRoute,
) (routeObj, mode string, err error) {
	if !gatewaypack.AIGatewayEnabled(route) {
		if err := r.deleteAIGatewayResourcesIfExists(ctx, route); err != nil {
			return "", "", err
		}
		meta.RemoveStatusCondition(&route.Status.Conditions, condAIGatewayReady)
		return "", "", nil
	}
	if !crdInstalled(r.RESTMapper, gatewaypack.EnvoyAIGatewayRouteGVK) || !crdInstalled(r.RESTMapper, gatewaypack.EnvoyAIServiceBackendGVK) {
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type:               condAIGatewayReady,
			Status:             metav1.ConditionFalse,
			Reason:             "EnvoyAIGatewayNotInstalled",
			Message:            "aigateway.envoyproxy.io CRDs not installed; serving via standard HTTPRoute fallback",
			ObservedGeneration: route.Generation,
		})
		return "", gatewaypack.AIGatewayModeFallback, nil
	}

	backends := gatewaypack.BuildEnvoyAIServiceBackends(route, gw, res)
	keepBackends := make(map[string]struct{}, len(backends))
	for _, b := range backends {
		keepBackends[b.GetName()] = struct{}{}
		if err := controllerutil.SetControllerReference(route, b, r.Scheme()); err != nil {
			return "", "", fmt.Errorf("own aiservicebackend: %w", err)
		}
		if err := applyUnstructured(ctx, r.Client, b); err != nil {
			return "", "", err
		}
	}
	if err := r.pruneAIServiceBackends(ctx, route, keepBackends); err != nil {
		return "", "", err
	}

	aiRoute := gatewaypack.BuildEnvoyAIGatewayRoute(route, gw, res)
	if err := controllerutil.SetControllerReference(route, aiRoute, r.Scheme()); err != nil {
		return "", "", fmt.Errorf("own aigatewayroute: %w", err)
	}
	if err := applyUnstructured(ctx, r.Client, aiRoute); err != nil {
		return "", "", err
	}

	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type:               condAIGatewayReady,
		Status:             metav1.ConditionTrue,
		Reason:             "Programmed",
		Message:            fmt.Sprintf("AIGatewayRoute/%s programmed with %d backends", aiRoute.GetName(), len(backends)),
		ObservedGeneration: route.Generation,
	})
	return "AIGatewayRoute/" + aiRoute.GetName(), gatewaypack.AIGatewayModeEnvoy, nil
}

func (r *GatewayRouteReconciler) pruneAIServiceBackends(ctx context.Context, route *gatewayv1alpha1.GatewayRoute, keep map[string]struct{}) error {
	if !crdInstalled(r.RESTMapper, gatewaypack.EnvoyAIServiceBackendGVK) {
		return nil
	}
	var list unstructured.UnstructuredList
	list.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   gatewaypack.EnvoyAIServiceBackendGVK.Group,
		Version: gatewaypack.EnvoyAIServiceBackendGVK.Version,
		Kind:    "AIServiceBackendList",
	})
	if err := r.List(ctx, &list, client.InNamespace(route.Namespace), client.MatchingLabels{gatewaypack.LabelAIServiceBackend: route.Name}); err != nil {
		return err
	}
	for i := range list.Items {
		item := &list.Items[i]
		if _, ok := keep[item.GetName()]; ok {
			continue
		}
		if err := kubeutil.DeleteIfExists(ctx, r.Client, item); err != nil {
			return err
		}
	}
	return nil
}

func (r *GatewayRouteReconciler) deleteAIGatewayResourcesIfExists(ctx context.Context, route *gatewayv1alpha1.GatewayRoute) error {
	if crdInstalled(r.RESTMapper, gatewaypack.EnvoyAIGatewayRouteGVK) {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(gatewaypack.EnvoyAIGatewayRouteGVK)
		obj.SetNamespace(route.Namespace)
		obj.SetName(gatewaypack.AIGatewayRouteObjectName(route))
		if err := kubeutil.DeleteIfExists(ctx, r.Client, obj); err != nil {
			return err
		}
	}
	return r.pruneAIServiceBackends(ctx, route, nil)
}

func (r *GatewayRouteReconciler) deleteMaterialized(ctx context.Context, route *gatewayv1alpha1.GatewayRoute) error {
	if err := r.deleteAIGatewayResourcesIfExists(ctx, route); err != nil {
		return err
	}
	if err := r.deleteSecurityPolicyIfExists(ctx, route); err != nil {
		return err
	}
	if err := r.deleteBackendTrafficPolicyIfExists(ctx, route); err != nil {
		return err
	}
	return r.deleteHTTPRouteIfExists(ctx, route)
}

func (r *GatewayRouteReconciler) cleanup(ctx context.Context, route *gatewayv1alpha1.GatewayRoute) error {
	if err := r.deleteMaterialized(ctx, route); err != nil {
		return err
	}
	if kubeutil.HasFinalizer(route, finalizerGatewayRoute) {
		base := route.DeepCopy()
		kubeutil.RemoveFinalizer(route, finalizerGatewayRoute)
		if err := r.Patch(ctx, route, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("remove gatewayroute finalizer: %w", err)
		}
	}
	return nil
}

func (r *GatewayRouteReconciler) setInvalid(route *gatewayv1alpha1.GatewayRoute, reason, msg string) {
	route.Status.Phase = phaseInvalid
	route.Status.ResolvedHost = ""
	route.Status.URL = ""
	route.Status.MaterializedObject = ""
	route.Status.SecurityPolicyObject = ""
	route.Status.TrafficPolicyObject = ""
	route.Status.AIGatewayRouteObject = ""
	route.Status.AIGatewayMode = ""
	route.Status.ActiveBackends = nil
	route.Status.EffectiveClientAllowCIDRs = nil
	route.Status.EffectiveClientDenyCIDRs = nil
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionFalse, Reason: reason,
		Message: msg, ObservedGeneration: route.Generation,
	})
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condProgrammed, Status: metav1.ConditionFalse, Reason: reason,
		Message: msg, ObservedGeneration: route.Generation,
	})
}

func (r *GatewayRouteReconciler) writeStatusIfChanged(ctx context.Context, route, base *gatewayv1alpha1.GatewayRoute) error {
	route.Status.ObservedGeneration = route.Generation
	if apiequality.Semantic.DeepEqual(base.Status, route.Status) {
		return nil
	}
	if err := r.Status().Patch(ctx, route, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch gatewayroute status: %w", err)
	}
	return nil
}

func crdInstalled(mapper meta.RESTMapper, gvk schema.GroupVersionKind) bool {
	if mapper == nil {
		return false
	}
	_, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	return err == nil
}

func applyUnstructured(ctx context.Context, c client.Client, obj *unstructured.Unstructured) error {
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(obj.GroupVersionKind())
	err := c.Get(ctx, client.ObjectKeyFromObject(obj), &cur)
	if apierrors.IsNotFound(err) {
		if err := c.Create(ctx, obj); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
	}
	wantSpec, _, _ := unstructured.NestedMap(obj.Object, "spec")
	curSpec, _, _ := unstructured.NestedMap(cur.Object, "spec")
	if apiequality.Semantic.DeepEqual(curSpec, wantSpec) &&
		maps.Equal(cur.GetLabels(), obj.GetLabels()) &&
		maps.Equal(cur.GetAnnotations(), obj.GetAnnotations()) &&
		apiequality.Semantic.DeepEqual(cur.GetOwnerReferences(), obj.GetOwnerReferences()) {
		return nil
	}
	cur.Object["spec"] = wantSpec
	cur.SetLabels(obj.GetLabels())
	cur.SetAnnotations(obj.GetAnnotations())
	if refs := obj.GetOwnerReferences(); len(refs) > 0 {
		cur.SetOwnerReferences(refs)
	}
	if err := c.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
	}
	return nil
}
