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
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

const (
	condProgrammed        = "Programmed"
	finalizerHTTPGateway  = "gateway.scclabs.dev/httpgateway-cleanup"
	finalizerIngressRoute = "gateway.scclabs.dev/ingressroute-cleanup"
)

// HTTPGatewayReconciler manages cluster-wide L7 Ingress / Gateway API entry points.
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
		Watches(&gatewayv1alpha1.IngressRoute{}, handler.EnqueueRequestsFromMapFunc(r.gatewaysForRoute)).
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

// Reconcile drives an HTTPGateway to its declared Ingress or Gateway API state.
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
		gw.Status.Phase = phaseInvalid
		gw.Status.MaterializedObject = ""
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

	attached, err := r.countAttachedRoutes(ctx, &gw)
	if err != nil {
		return ctrl.Result{}, err
	}
	gw.Status.AttachedRoutes = attached

	kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
		Message: "gateway spec is valid", ObservedGeneration: gw.Generation,
	})

	if gw.Spec.Driver == gatewaypack.DriverGatewayAPI {
		if !gatewayAPIInstalled(r.RESTMapper, gatewaypack.GatewayAPIGatewayGVK) {
			gw.Status.Phase = wellknown.PhasePending
			gw.Status.MaterializedObject = ""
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
		desired := gatewaypack.BuildGatewayObject(&gw)
		if err := applyUnstructured(ctx, r.Client, desired); err != nil {
			return ctrl.Result{}, err
		}
		gw.Status.Phase = wellknown.PhaseRunning
		gw.Status.MaterializedObject = fmt.Sprintf("Gateway/%s/%s", desired.GetNamespace(), desired.GetName())
		kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
			Type: condProgrammed, Status: metav1.ConditionTrue, Reason: "Programmed",
			Message:            fmt.Sprintf("Gateway %s/%s synced (%d attached routes)", desired.GetNamespace(), desired.GetName(), attached),
			ObservedGeneration: gw.Generation,
		})
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &gw, base)
	}

	if className := strings.TrimSpace(gw.Spec.IngressClassName); className != "" {
		gw.Status.MaterializedObject = "IngressClass/" + className
	} else {
		gw.Status.MaterializedObject = "Ingress/" + gw.Name
	}
	gw.Status.Phase = wellknown.PhaseRunning
	kubeutil.SetCondition(&gw.Status.Conditions, &metav1.Condition{
		Type: condProgrammed, Status: metav1.ConditionTrue, Reason: "Ready",
		Message:            fmt.Sprintf("Ingress driver ready (%d attached routes)", attached),
		ObservedGeneration: gw.Generation,
	})
	return ctrl.Result{}, r.writeStatusIfChanged(ctx, &gw, base)
}

func (r *HTTPGatewayReconciler) countAttachedRoutes(ctx context.Context, gw *gatewayv1alpha1.HTTPGateway) (int32, error) {
	var routes gatewayv1alpha1.IngressRouteList
	if err := r.List(ctx, &routes); err != nil {
		return 0, fmt.Errorf("list ingressroutes: %w", err)
	}
	var count int32
	for i := range routes.Items {
		rt := &routes.Items[i]
		if !rt.DeletionTimestamp.IsZero() {
			continue
		}
		ref := strings.TrimSpace(rt.Spec.GatewayRef)
		if ref == gw.Name || (ref == "" && gw.Name == gatewaypack.DefaultHTTPGatewayName) {
			count++
		}
	}
	return count, nil
}

func (r *HTTPGatewayReconciler) cleanup(ctx context.Context, gw *gatewayv1alpha1.HTTPGateway) error {
	if gatewayAPIInstalled(r.RESTMapper, gatewaypack.GatewayAPIGatewayGVK) {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(gatewaypack.GatewayAPIGatewayGVK)
		obj.SetNamespace(gatewaypack.HTTPGatewayNamespace(gw))
		obj.SetName(gw.Name)
		if err := kubeutil.DeleteIfExists(ctx, r.Client, obj); err != nil {
			return err
		}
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

// IngressRouteReconciler compiles workspace IngressRoutes into Kubernetes
// Ingress or Gateway API HTTPRoute objects.
type IngressRouteReconciler struct {
	client.Client
	RESTMapper meta.RESTMapper
}

// SetupWithManager registers the IngressRoute controller.
func (r *IngressRouteReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RESTMapper == nil {
		r.RESTMapper = mgr.GetRESTMapper()
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.IngressRoute{}).
		Owns(&networkingv1.Ingress{}).
		Watches(&gatewayv1alpha1.HTTPGateway{}, handler.EnqueueRequestsFromMapFunc(r.routesForHTTPGateway)).
		Named("ingressroute").
		Complete(r)
}

func (r *IngressRouteReconciler) routesForHTTPGateway(ctx context.Context, _ client.Object) []reconcile.Request {
	var list gatewayv1alpha1.IngressRouteList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

// Reconcile projects an IngressRoute onto Ingress or HTTPRoute.
func (r *IngressRouteReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var route gatewayv1alpha1.IngressRoute
	if err := r.Get(ctx, req.NamespacedName, &route); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !route.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.cleanup(ctx, &route)
	}

	base := route.DeepCopy()
	if kubeutil.AddFinalizer(&route, finalizerIngressRoute) {
		if err := r.Patch(ctx, &route, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add ingressroute finalizer: %w", err)
		}
		base = route.DeepCopy()
	}

	gw, gwErr := r.resolveGateway(ctx, &route)
	if gwErr != nil {
		if err := r.deleteMaterialized(ctx, &route); err != nil {
			return ctrl.Result{}, err
		}
		r.setInvalid(&route, "GatewayNotFound", gwErr.Error())
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
	}

	res, err := gatewaypack.ResolveIngressRoute(&route, gw)
	if err != nil {
		if delErr := r.deleteMaterialized(ctx, &route); delErr != nil {
			return ctrl.Result{}, delErr
		}
		r.setInvalid(&route, "InvalidSpec", err.Error())
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
	}

	if route.Spec.Disabled {
		if err := r.deleteMaterialized(ctx, &route); err != nil {
			return ctrl.Result{}, err
		}
		route.Status.Phase = gatewaypack.PhaseDisabled
		route.Status.EffectiveDriver = res.Driver
		route.Status.ResolvedHost = res.Host
		route.Status.URL = res.URL
		route.Status.MaterializedObject = ""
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

	if res.Driver == gatewaypack.DriverGatewayAPI {
		if err := r.deleteIngressIfExists(ctx, &route); err != nil {
			return ctrl.Result{}, err
		}
		if !gatewayAPIInstalled(r.RESTMapper, gatewaypack.GatewayAPIHTTPRouteGVK) {
			route.Status.Phase = wellknown.PhasePending
			route.Status.EffectiveDriver = gatewaypack.DriverGatewayAPI
			route.Status.ResolvedHost = res.Host
			route.Status.URL = res.URL
			route.Status.MaterializedObject = ""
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
		route.Status.Phase = wellknown.PhaseRunning
		route.Status.EffectiveDriver = gatewaypack.DriverGatewayAPI
		route.Status.ResolvedHost = res.Host
		route.Status.URL = res.URL
		route.Status.MaterializedObject = "HTTPRoute/" + desired.GetName()
		kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
			Type: condProgrammed, Status: metav1.ConditionTrue, Reason: "Programmed",
			Message:            fmt.Sprintf("%s -> %s:%d via HTTPRoute/%s", res.URL, res.TargetName, res.TargetPort, desired.GetName()),
			ObservedGeneration: route.Generation,
		})
		return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
	}

	if err := r.deleteHTTPRouteIfExists(ctx, &route); err != nil {
		return ctrl.Result{}, err
	}
	desired := gatewaypack.BuildKubernetesIngress(&route, res)
	if err := controllerutil.SetControllerReference(&route, desired, r.Scheme()); err != nil {
		return ctrl.Result{}, fmt.Errorf("own ingress: %w", err)
	}
	if err := r.ensureIngress(ctx, desired); err != nil {
		return ctrl.Result{}, err
	}
	route.Status.Phase = wellknown.PhaseRunning
	route.Status.EffectiveDriver = gatewaypack.DriverIngress
	route.Status.ResolvedHost = res.Host
	route.Status.URL = res.URL
	route.Status.MaterializedObject = "Ingress/" + desired.Name
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condProgrammed, Status: metav1.ConditionTrue, Reason: "Programmed",
		Message:            fmt.Sprintf("%s -> %s:%d via Ingress/%s", res.URL, res.TargetName, res.TargetPort, desired.Name),
		ObservedGeneration: route.Generation,
	})
	return ctrl.Result{}, r.writeStatusIfChanged(ctx, &route, base)
}

func (r *IngressRouteReconciler) resolveGateway(ctx context.Context, route *gatewayv1alpha1.IngressRoute) (*gatewayv1alpha1.HTTPGateway, error) {
	ref := strings.TrimSpace(route.Spec.GatewayRef)
	var gw gatewayv1alpha1.HTTPGateway
	if ref != "" {
		if err := r.Get(ctx, client.ObjectKey{Name: ref}, &gw); err != nil {
			return nil, fmt.Errorf("httpgateway %q: %w", ref, err)
		}
		return &gw, nil
	}
	err := r.Get(ctx, client.ObjectKey{Name: gatewaypack.DefaultHTTPGatewayName}, &gw)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get default httpgateway: %w", err)
	}
	return &gw, nil
}

func (r *IngressRouteReconciler) ensureIngress(ctx context.Context, desired *networkingv1.Ingress) error {
	var cur networkingv1.Ingress
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create ingress %s/%s: %w", desired.Namespace, desired.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get ingress %s/%s: %w", desired.Namespace, desired.Name, err)
	}
	if apiequality.Semantic.DeepEqual(cur.Spec, desired.Spec) &&
		maps.Equal(cur.Labels, desired.Labels) &&
		maps.Equal(cur.Annotations, desired.Annotations) {
		return nil
	}
	cur.Spec = desired.Spec
	cur.Labels = desired.Labels
	cur.Annotations = desired.Annotations
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update ingress %s/%s: %w", cur.Namespace, cur.Name, err)
	}
	return nil
}

func (r *IngressRouteReconciler) deleteIngressIfExists(ctx context.Context, route *gatewayv1alpha1.IngressRoute) error {
	return kubeutil.DeleteIfExists(ctx, r.Client, &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:      gatewaypack.IngressRouteObjectName(route),
			Namespace: route.Namespace,
		},
	})
}

func (r *IngressRouteReconciler) deleteHTTPRouteIfExists(ctx context.Context, route *gatewayv1alpha1.IngressRoute) error {
	if !gatewayAPIInstalled(r.RESTMapper, gatewaypack.GatewayAPIHTTPRouteGVK) {
		return nil
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gatewaypack.GatewayAPIHTTPRouteGVK)
	obj.SetNamespace(route.Namespace)
	obj.SetName(gatewaypack.IngressRouteObjectName(route))
	return kubeutil.DeleteIfExists(ctx, r.Client, obj)
}

func (r *IngressRouteReconciler) deleteMaterialized(ctx context.Context, route *gatewayv1alpha1.IngressRoute) error {
	if err := r.deleteIngressIfExists(ctx, route); err != nil {
		return err
	}
	return r.deleteHTTPRouteIfExists(ctx, route)
}

func (r *IngressRouteReconciler) cleanup(ctx context.Context, route *gatewayv1alpha1.IngressRoute) error {
	if err := r.deleteMaterialized(ctx, route); err != nil {
		return err
	}
	if kubeutil.HasFinalizer(route, finalizerIngressRoute) {
		base := route.DeepCopy()
		kubeutil.RemoveFinalizer(route, finalizerIngressRoute)
		if err := r.Patch(ctx, route, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("remove ingressroute finalizer: %w", err)
		}
	}
	return nil
}

func (r *IngressRouteReconciler) setInvalid(route *gatewayv1alpha1.IngressRoute, reason, msg string) {
	route.Status.Phase = phaseInvalid
	route.Status.EffectiveDriver = ""
	route.Status.ResolvedHost = ""
	route.Status.URL = ""
	route.Status.MaterializedObject = ""
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionFalse, Reason: reason,
		Message: msg, ObservedGeneration: route.Generation,
	})
	kubeutil.SetCondition(&route.Status.Conditions, &metav1.Condition{
		Type: condProgrammed, Status: metav1.ConditionFalse, Reason: reason,
		Message: msg, ObservedGeneration: route.Generation,
	})
}

func (r *IngressRouteReconciler) writeStatusIfChanged(ctx context.Context, route, base *gatewayv1alpha1.IngressRoute) error {
	route.Status.ObservedGeneration = route.Generation
	if apiequality.Semantic.DeepEqual(base.Status, route.Status) {
		return nil
	}
	if err := r.Status().Patch(ctx, route, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch ingressroute status: %w", err)
	}
	return nil
}

func gatewayAPIInstalled(mapper meta.RESTMapper, gvk schema.GroupVersionKind) bool {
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
