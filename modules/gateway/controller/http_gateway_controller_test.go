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
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func httpGatewayTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{corev1.AddToScheme, networkingv1.AddToScheme, gatewayv1alpha1.AddToScheme} {
		if err := fn(s); err != nil {
			t.Fatalf("AddToScheme: %v", err)
		}
	}
	return s
}

func gatewayAPIMapper(installed bool) meta.RESTMapper {
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{
		{Group: "gateway.networking.k8s.io", Version: "v1"},
	})
	if installed {
		mapper.Add(gatewaypack.GatewayAPIGatewayGVK, meta.RESTScopeNamespace)
		mapper.Add(gatewaypack.GatewayAPIHTTPRouteGVK, meta.RESTScopeNamespace)
	}
	return mapper
}

func TestIngressDriverLifecycleAndDisableDelete(t *testing.T) {
	s := httpGatewayTestScheme(t)
	ctx := context.Background()

	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: 1},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			Driver:           gatewaypack.DriverIngress,
			IngressClassName: "nginx",
			BaseDomain:       "apps.cluster.local",
			TLSSecretRef:     "wildcard-tls",
		},
	}
	route := &gatewayv1alpha1.IngressRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.IngressRouteSpec{
			Workspace:  "acme",
			TargetKind: "infer",
			TargetName: "qwen-svc",
			TLSEnabled: true,
			AuthMode:   "sts-jwt",
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&gatewayv1alpha1.HTTPGateway{}, &gatewayv1alpha1.IngressRoute{}).
		WithObjects(gw, route).
		Build()

	mapper := gatewayAPIMapper(false)
	gwRec := &HTTPGatewayReconciler{Client: c, RESTMapper: mapper}
	rtRec := &IngressRouteReconciler{Client: c, RESTMapper: mapper}

	if _, err := gwRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gw)}); err != nil {
		t.Fatalf("Reconcile gw: %v", err)
	}
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(route)}); err != nil {
		t.Fatalf("Reconcile route: %v", err)
	}

	var gotGW gatewayv1alpha1.HTTPGateway
	if err := c.Get(ctx, client.ObjectKeyFromObject(gw), &gotGW); err != nil {
		t.Fatal(err)
	}
	if gotGW.Status.Phase != wellknown.PhaseRunning || gotGW.Status.AttachedRoutes != 1 || gotGW.Status.MaterializedObject != "IngressClass/nginx" {
		t.Fatalf("unexpected gw status: %+v", gotGW.Status)
	}

	var ing networkingv1.Ingress
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "kp-route-qwen"}, &ing); err != nil {
		t.Fatalf("expected materialized Ingress: %v", err)
	}
	if ing.Spec.IngressClassName == nil || *ing.Spec.IngressClassName != "nginx" {
		t.Fatalf("unexpected ingressClassName: %v", ing.Spec.IngressClassName)
	}
	if ing.Spec.Rules[0].Host != "qwen-acme.apps.cluster.local" {
		t.Fatalf("unexpected ingress host: %s", ing.Spec.Rules[0].Host)
	}

	var gotRt gatewayv1alpha1.IngressRoute
	if err := c.Get(ctx, client.ObjectKeyFromObject(route), &gotRt); err != nil {
		t.Fatal(err)
	}
	if gotRt.Status.Phase != wellknown.PhaseRunning || gotRt.Status.URL != "https://qwen-acme.apps.cluster.local" {
		t.Fatalf("unexpected route status: %+v", gotRt.Status)
	}

	// Disable deletes the materialized Ingress without deleting the CR.
	gotRt.Spec.Disabled = true
	if err := c.Update(ctx, &gotRt); err != nil {
		t.Fatal(err)
	}
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(route)}); err != nil {
		t.Fatalf("Reconcile disable: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "kp-route-qwen"}, &ing); !apierrors.IsNotFound(err) {
		t.Fatalf("expected Ingress deleted on disable, got err=%v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(route), &gotRt); err != nil {
		t.Fatal(err)
	}
	if gotRt.Status.Phase != gatewaypack.PhaseDisabled {
		t.Fatalf("expected Disabled phase, got %+v", gotRt.Status)
	}

	// Delete removes finalizer cleanly.
	if err := c.Delete(ctx, &gotRt); err != nil {
		t.Fatal(err)
	}
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(route)}); err != nil {
		t.Fatalf("Reconcile delete: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(route), &gotRt); !apierrors.IsNotFound(err) {
		t.Fatalf("expected IngressRoute deleted after finalizer cleanup, got err=%v", err)
	}
}

func TestGatewayAPIDriverMissingCRDAndProjectionAndAllowlist(t *testing.T) {
	s := httpGatewayTestScheme(t)
	ctx := context.Background()

	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "edge-gw", Generation: 1},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			Driver:            gatewaypack.DriverGatewayAPI,
			GatewayClassName:  "cilium",
			BaseDomain:        "gw.example.com",
			AllowedWorkspaces: []string{"team-a"},
		},
	}
	allowedRoute := &gatewayv1alpha1.IngressRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "team-a", Generation: 1},
		Spec: gatewayv1alpha1.IngressRouteSpec{
			Workspace:  "team-a",
			GatewayRef: "edge-gw",
			TargetKind: "service",
			TargetName: "my-api",
			TargetPort: 9000,
		},
	}
	deniedRoute := &gatewayv1alpha1.IngressRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "denied", Namespace: "team-b", Generation: 1},
		Spec: gatewayv1alpha1.IngressRouteSpec{
			Workspace:  "team-b",
			GatewayRef: "edge-gw",
			TargetName: "evil-svc",
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&gatewayv1alpha1.HTTPGateway{}, &gatewayv1alpha1.IngressRoute{}).
		WithObjects(gw, allowedRoute, deniedRoute).
		Build()

	// Without Gateway API CRDs installed, both report Pending + GatewayAPINotInstalled cleanly.
	absentMapper := gatewayAPIMapper(false)
	gwRecAbsent := &HTTPGatewayReconciler{Client: c, RESTMapper: absentMapper}
	rtRecAbsent := &IngressRouteReconciler{Client: c, RESTMapper: absentMapper}

	if _, err := gwRecAbsent.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gw)}); err != nil {
		t.Fatalf("Reconcile gw absent: %v", err)
	}
	if _, err := rtRecAbsent.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(allowedRoute)}); err != nil {
		t.Fatalf("Reconcile route absent: %v", err)
	}

	var gotGW gatewayv1alpha1.HTTPGateway
	if err := c.Get(ctx, client.ObjectKeyFromObject(gw), &gotGW); err != nil {
		t.Fatal(err)
	}
	if gotGW.Status.Phase != wellknown.PhasePending || kubeutil.IsConditionTrue(gotGW.Status.Conditions, condProgrammed) {
		t.Fatalf("expected Pending/GatewayAPINotInstalled on gw, got %+v", gotGW.Status)
	}

	// With Gateway API installed, Gateway + HTTPRoute materialize and unauthorized workspace is Invalid.
	presentMapper := gatewayAPIMapper(true)
	gwRec := &HTTPGatewayReconciler{Client: c, RESTMapper: presentMapper}
	rtRec := &IngressRouteReconciler{Client: c, RESTMapper: presentMapper}

	if _, err := gwRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gw)}); err != nil {
		t.Fatalf("Reconcile gw present: %v", err)
	}
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(allowedRoute)}); err != nil {
		t.Fatalf("Reconcile allowed route: %v", err)
	}
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(deniedRoute)}); err != nil {
		t.Fatalf("Reconcile denied route: %v", err)
	}

	var gwObj unstructured.Unstructured
	gwObj.SetGroupVersionKind(gatewaypack.GatewayAPIGatewayGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: "edge-gw"}, &gwObj); err != nil {
		t.Fatalf("expected materialized Gateway object: %v", err)
	}

	var hrObj unstructured.Unstructured
	hrObj.SetGroupVersionKind(gatewaypack.GatewayAPIHTTPRouteGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "team-a", Name: "kp-route-api"}, &hrObj); err != nil {
		t.Fatalf("expected materialized HTTPRoute object: %v", err)
	}

	var gotDenied gatewayv1alpha1.IngressRoute
	if err := c.Get(ctx, client.ObjectKeyFromObject(deniedRoute), &gotDenied); err != nil {
		t.Fatal(err)
	}
	if gotDenied.Status.Phase != phaseInvalid {
		t.Fatalf("expected denied workspace route to be Invalid, got %+v", gotDenied.Status)
	}
}
