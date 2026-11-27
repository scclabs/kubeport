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
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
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
	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func httpGatewayTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{corev1.AddToScheme, gatewayv1alpha1.AddToScheme, inferv1alpha1.AddToScheme, workspacev1alpha1.AddToScheme} {
		if err := fn(s); err != nil {
			t.Fatalf("AddToScheme: %v", err)
		}
	}
	return s
}

func gatewayAPIMapper(installed, envoySecPolicy bool) meta.RESTMapper {
	gvs := []schema.GroupVersion{
		{Group: "gateway.networking.k8s.io", Version: "v1"},
		{Group: "gateway.envoyproxy.io", Version: "v1alpha1"},
	}
	mapper := meta.NewDefaultRESTMapper(gvs)
	if installed {
		mapper.Add(gatewaypack.GatewayAPIGatewayGVK, meta.RESTScopeNamespace)
		mapper.Add(gatewaypack.GatewayAPIHTTPRouteGVK, meta.RESTScopeNamespace)
	}
	if envoySecPolicy {
		mapper.Add(gatewaypack.EnvoySecurityPolicyGVK, meta.RESTScopeNamespace)
		mapper.Add(gatewaypack.EnvoyClientTrafficPolicyGVK, meta.RESTScopeNamespace)
		mapper.Add(gatewaypack.EnvoyBackendTrafficPolicyGVK, meta.RESTScopeNamespace)
	}
	return mapper
}

func TestGatewayAPIOnlyLifecycleAndSecurityPolicyProjection(t *testing.T) {
	s := httpGatewayTestScheme(t)
	ctx := context.Background()

	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "edge-gw", Generation: 1},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			GatewayClassName:  "eg",
			BaseDomain:        "gw.example.com",
			TLSSecretRef:      "wildcard-tls",
			AllowedWorkspaces: []string{"team-a"},
		},
	}
	wsPolicy := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "corp-in", Namespace: "team-a", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "team-a",
			Mode:      "Allowlist",
			Direction: "Ingress",
			CIDRs:     []string{"203.0.113.0/24"},
		},
	}
	allowedRoute := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "team-a", Generation: 1},
		Spec: gatewayv1alpha1.GatewayRouteSpec{
			Workspace:  "team-a",
			GatewayRef: "edge-gw",
			TargetKind: "service",
			TargetName: "my-api",
			TargetPort: 9000,
			TLSEnabled: true,
			AuthMode:   "api-key",
		},
	}
	deniedRoute := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "denied", Namespace: "team-b", Generation: 1},
		Spec: gatewayv1alpha1.GatewayRouteSpec{
			Workspace:  "team-b",
			GatewayRef: "edge-gw",
			TargetName: "evil-svc",
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&gatewayv1alpha1.HTTPGateway{}, &gatewayv1alpha1.GatewayRoute{}).
		WithObjects(gw, wsPolicy, allowedRoute, deniedRoute).
		Build()

	// Without Gateway API CRDs installed, both report Pending + GatewayAPINotInstalled cleanly.
	absentMapper := gatewayAPIMapper(false, false)
	gwRecAbsent := &HTTPGatewayReconciler{Client: c, RESTMapper: absentMapper}
	rtRecAbsent := &GatewayRouteReconciler{Client: c, RESTMapper: absentMapper}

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

	// With Gateway API + Envoy Gateway SecurityPolicy CRDs installed, Gateway + HTTPRoute + SecurityPolicy materialize.
	presentMapper := gatewayAPIMapper(true, true)
	gwRec := &HTTPGatewayReconciler{Client: c, RESTMapper: presentMapper}
	rtRec := &GatewayRouteReconciler{Client: c, RESTMapper: presentMapper}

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
	if hrObj.GetAnnotations()[gatewaypack.AnnotationAllowCIDRs] != "203.0.113.0/24" {
		t.Fatalf("expected workspace ingress allow CIDRs annotated on HTTPRoute, got %+v", hrObj.GetAnnotations())
	}

	var spObj unstructured.Unstructured
	spObj.SetGroupVersionKind(gatewaypack.EnvoySecurityPolicyGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "team-a", Name: "kp-route-api"}, &spObj); err != nil {
		t.Fatalf("expected materialized SecurityPolicy object: %v", err)
	}

	var gotAllowed gatewayv1alpha1.GatewayRoute
	if err := c.Get(ctx, client.ObjectKeyFromObject(allowedRoute), &gotAllowed); err != nil {
		t.Fatal(err)
	}
	if gotAllowed.Status.Phase != wellknown.PhaseRunning ||
		gotAllowed.Status.MaterializedObject != "HTTPRoute/kp-route-api" ||
		gotAllowed.Status.SecurityPolicyObject != "SecurityPolicy/kp-route-api" ||
		!slices.Equal(gotAllowed.Status.EffectiveClientAllowCIDRs, []string{"203.0.113.0/24"}) {
		t.Fatalf("unexpected allowed route status: %+v", gotAllowed.Status)
	}

	var gotDenied gatewayv1alpha1.GatewayRoute
	if err := c.Get(ctx, client.ObjectKeyFromObject(deniedRoute), &gotDenied); err != nil {
		t.Fatal(err)
	}
	if gotDenied.Status.Phase != wellknown.PhaseInvalid {
		t.Fatalf("expected denied workspace route to be Invalid, got %+v", gotDenied.Status)
	}

	// Disable deletes both HTTPRoute and SecurityPolicy without deleting the CR.
	gotAllowed.Spec.Disabled = true
	if err := c.Update(ctx, &gotAllowed); err != nil {
		t.Fatal(err)
	}
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(allowedRoute)}); err != nil {
		t.Fatalf("Reconcile disable: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "team-a", Name: "kp-route-api"}, &hrObj); !apierrors.IsNotFound(err) {
		t.Fatalf("expected HTTPRoute deleted on disable, got err=%v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "team-a", Name: "kp-route-api"}, &spObj); !apierrors.IsNotFound(err) {
		t.Fatalf("expected SecurityPolicy deleted on disable, got err=%v", err)
	}

	// Delete cleans up finalizer.
	if err := c.Get(ctx, client.ObjectKeyFromObject(allowedRoute), &gotAllowed); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, &gotAllowed); err != nil {
		t.Fatal(err)
	}
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(allowedRoute)}); err != nil {
		t.Fatalf("Reconcile delete: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(allowedRoute), &gotAllowed); !apierrors.IsNotFound(err) {
		t.Fatalf("expected GatewayRoute deleted after finalizer cleanup, got err=%v", err)
	}
}

func TestDedicatedHTTPGatewayClientTrafficPolicyAndQuota(t *testing.T) {
	ctx := context.Background()
	s := httpGatewayTestScheme(t)
	mapper := gatewayAPIMapper(true, true)

	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Team A",
			Quota:       workspacev1alpha1.WorkspaceQuota{MaxDedicatedGateways: 1},
			Network: &workspacev1alpha1.WorkspaceNetworkSpec{
				IngressAllowCIDRs: []string{"203.0.113.0/24"},
				GatewayAccessMode: gatewayv1alpha1.TenancyModeDedicated,
			},
		},
	}
	gw1 := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a-http"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			TenancyMode:      gatewayv1alpha1.TenancyModeDedicated,
			Workspace:        "team-a",
			GatewayClassName: "eg",
			BaseDomain:       "a.example.com",
			TrustedProxyHops: 1,
		},
	}
	gw2 := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a-http-2"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			TenancyMode:      gatewayv1alpha1.TenancyModeDedicated,
			Workspace:        "team-a",
			GatewayClassName: "eg",
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithRESTMapper(mapper).
		WithObjects(ws, gw1, gw2).
		WithStatusSubresource(gw1, gw2).
		Build()

	rec := &HTTPGatewayReconciler{Client: c, RESTMapper: mapper}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gw1)}); err != nil {
		t.Fatalf("reconcile gw1: %v", err)
	}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gw2)}); err != nil {
		t.Fatalf("reconcile gw2: %v", err)
	}

	var got1, got2 gatewayv1alpha1.HTTPGateway
	if err := c.Get(ctx, client.ObjectKeyFromObject(gw1), &got1); err != nil {
		t.Fatal(err)
	}
	if got1.Status.Phase != wellknown.PhaseRunning ||
		got1.Status.ClientTrafficPolicyObject != "ClientTrafficPolicy/team-a/kp-ctp-team-a-http" ||
		!slices.Equal(got1.Status.EffectiveSourceRanges, []string{"203.0.113.0/24"}) {
		t.Fatalf("unexpected dedicated HTTPGateway status: %+v", got1.Status)
	}
	var ctp unstructured.Unstructured
	ctp.SetGroupVersionKind(gatewaypack.EnvoyClientTrafficPolicyGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "team-a", Name: "kp-ctp-team-a-http"}, &ctp); err != nil {
		t.Fatalf("expected materialized ClientTrafficPolicy: %v", err)
	}

	if err := c.Get(ctx, client.ObjectKeyFromObject(gw2), &got2); err != nil {
		t.Fatal(err)
	}
	if got2.Status.Phase != wellknown.PhaseInvalid {
		t.Fatalf("expected gw2 QuotaExceeded Invalid, got %+v", got2.Status)
	}

	// MaxDedicatedGateways == -1 disables dedicated HTTP gateways altogether.
	wsDisabled := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team-disabled"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Team Disabled",
			Quota:       workspacev1alpha1.WorkspaceQuota{MaxDedicatedGateways: -1},
		},
	}
	gwDisabled := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "team-disabled-http"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			TenancyMode:      gatewayv1alpha1.TenancyModeDedicated,
			Workspace:        "team-disabled",
			GatewayClassName: "eg",
		},
	}
	cDisabled := fake.NewClientBuilder().
		WithScheme(s).
		WithRESTMapper(mapper).
		WithObjects(wsDisabled, gwDisabled).
		WithStatusSubresource(gwDisabled).
		Build()
	recDisabled := &HTTPGatewayReconciler{Client: cDisabled, RESTMapper: mapper}
	if _, err := recDisabled.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gwDisabled)}); err != nil {
		t.Fatalf("reconcile gwDisabled: %v", err)
	}
	var gotDisabled gatewayv1alpha1.HTTPGateway
	if err := cDisabled.Get(ctx, client.ObjectKeyFromObject(gwDisabled), &gotDisabled); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(gotDisabled.Status.Conditions, condValid)
	if gotDisabled.Status.Phase != wellknown.PhaseInvalid || cond == nil || cond.Reason != "QuotaDisabled" {
		t.Fatalf("expected QuotaDisabled Invalid when maxDedicatedGateways=-1, got phase=%s cond=%+v", gotDisabled.Status.Phase, cond)
	}
}

func TestGatewayRoutePendingWithoutGatewayAndGatewayTeardown(t *testing.T) {
	ctx := context.Background()
	s := httpGatewayTestScheme(t)
	mapper := gatewayAPIMapper(true, true)

	rt := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "no-gw", Namespace: "team-a"},
		Spec:       gatewayv1alpha1.GatewayRouteSpec{Workspace: "team-a", Host: "api.example.com", TargetName: "svc"},
	}
	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "temp-gw"},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{GatewayClassName: "eg", BaseDomain: "gw.example.com"},
	}
	c := fake.NewClientBuilder().
		WithScheme(s).
		WithRESTMapper(mapper).
		WithObjects(rt, gw).
		WithStatusSubresource(rt, gw).
		Build()

	rtRec := &GatewayRouteReconciler{Client: c, RESTMapper: mapper}
	gwRec := &HTTPGatewayReconciler{Client: c, RESTMapper: mapper}

	// Delete the HTTPGateway after materializing it; confirm Gateway + CTP are torn down.
	if _, err := gwRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gw)}); err != nil {
		t.Fatal(err)
	}
	var gwObj unstructured.Unstructured
	gwObj.SetGroupVersionKind(gatewaypack.GatewayAPIGatewayGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: "temp-gw"}, &gwObj); err != nil {
		t.Fatalf("expected Gateway created: %v", err)
	}
	if err := c.Delete(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := gwRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gw)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: "temp-gw"}, &gwObj); !apierrors.IsNotFound(err) {
		t.Fatalf("expected Gateway torn down on delete, got err=%v", err)
	}

	// Route with no active HTTPGateway reports Pending instead of attaching to kubeport-system/default.
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt)}); err != nil {
		t.Fatal(err)
	}
	var gotRT gatewayv1alpha1.GatewayRoute
	if err := c.Get(ctx, client.ObjectKeyFromObject(rt), &gotRT); err != nil {
		t.Fatal(err)
	}
	if gotRT.Status.Phase != wellknown.PhasePending || gotRT.Status.MaterializedObject != "" {
		t.Fatalf("expected Pending route without gateway, got %+v", gotRT.Status)
	}
}

func TestGatewayRouteAutoCanaryGAIEAndBackendTrafficPolicy(t *testing.T) {
	ctx := context.Background()
	s := httpGatewayTestScheme(t)

	gvs := []schema.GroupVersion{
		{Group: "gateway.networking.k8s.io", Version: "v1"},
		{Group: "gateway.envoyproxy.io", Version: "v1alpha1"},
		{Group: "inference.networking.k8s.io", Version: "v1"},
	}
	mapperWithGAIE := meta.NewDefaultRESTMapper(gvs)
	mapperWithGAIE.Add(gatewaypack.GatewayAPIGatewayGVK, meta.RESTScopeNamespace)
	mapperWithGAIE.Add(gatewaypack.GatewayAPIHTTPRouteGVK, meta.RESTScopeNamespace)
	mapperWithGAIE.Add(gatewaypack.EnvoySecurityPolicyGVK, meta.RESTScopeNamespace)
	mapperWithGAIE.Add(gatewaypack.EnvoyBackendTrafficPolicyGVK, meta.RESTScopeNamespace)
	mapperWithGAIE.Add(gatewaypack.GAIEInferencePoolV1GVK, meta.RESTScopeNamespace)

	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: 1},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{GatewayClassName: "eg", BaseDomain: "apps.example.com"},
	}
	isvc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: "team-a"},
		Spec:       inferv1alpha1.InferServiceSpec{Workspace: "team-a", Image: "vllm:0.7", InstanceType: "1xh800", Replicas: 2},
		Status: inferv1alpha1.InferServiceStatus{
			RolloutState:         "Canary",
			StableService:        "qwen-stable",
			CanaryService:        "qwen-canary",
			CanaryTrafficPercent: 30,
		},
	}
	rt := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen-route", Namespace: "team-a", Generation: 1},
		Spec: gatewayv1alpha1.GatewayRouteSpec{
			Workspace:  "team-a",
			TargetKind: "infer",
			TargetName: "qwen",
			TrafficPolicy: &gatewayv1alpha1.GatewayTrafficPolicySpec{
				DisableTimeout: true,
				RateLimit:      &gatewayv1alpha1.GatewayRateLimitSpec{Requests: 60, Unit: "Minute"},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithRESTMapper(mapperWithGAIE).
		WithObjects(gw, isvc, rt).
		WithStatusSubresource(gw, isvc, rt).
		Build()

	rec := &GatewayRouteReconciler{Client: c, RESTMapper: mapperWithGAIE}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt)}); err != nil {
		t.Fatalf("Reconcile canary route: %v", err)
	}

	var gotRT gatewayv1alpha1.GatewayRoute
	_ = c.Get(ctx, client.ObjectKeyFromObject(rt), &gotRT)
	if gotRT.Status.TrafficPolicyObject != "BackendTrafficPolicy/kp-route-qwen-route" ||
		!slices.Equal(gotRT.Status.ActiveBackends, []string{"Service/qwen-stable:8000(70%)", "Service/qwen-canary:8000(30%)"}) {
		t.Fatalf("unexpected canary route status: %+v", gotRT.Status)
	}
	var btp unstructured.Unstructured
	btp.SetGroupVersionKind(gatewaypack.EnvoyBackendTrafficPolicyGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "team-a", Name: "kp-route-qwen-route"}, &btp); err != nil {
		t.Fatalf("expected BackendTrafficPolicy: %v", err)
	}

	// Switch InferService to steady state with GAIE InferencePool -> routes to InferencePool.
	_ = c.Get(ctx, client.ObjectKeyFromObject(isvc), isvc)
	isvc.Status.RolloutState = "Idle"
	isvc.Status.StableService = ""
	isvc.Status.CanaryService = ""
	isvc.Status.InferencePoolName = "qwen-pool"
	_ = c.Status().Update(ctx, isvc)

	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt)}); err != nil {
		t.Fatalf("Reconcile GAIE route: %v", err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(rt), &gotRT)
	if !slices.Equal(gotRT.Status.ActiveBackends, []string{"InferencePool/qwen-pool"}) {
		t.Fatalf("expected InferencePool activeBackend, got %v", gotRT.Status.ActiveBackends)
	}

	// Without GAIE CRD installed -> gracefully degrades to standard Service/qwen:8000.
	recNoGAIE := &GatewayRouteReconciler{Client: c, RESTMapper: gatewayAPIMapper(true, true)}
	if _, err := recNoGAIE.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt)}); err != nil {
		t.Fatalf("Reconcile degraded GAIE route: %v", err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(rt), &gotRT)
	if !slices.Equal(gotRT.Status.ActiveBackends, []string{"Service/qwen:8000"}) {
		t.Fatalf("expected graceful degradation to Service/qwen:8000, got %v", gotRT.Status.ActiveBackends)
	}
}

func TestGatewayRouteEnvoyAIGatewayProjectionFallbackAndCleanup(t *testing.T) {
	ctx := context.Background()
	s := httpGatewayTestScheme(t)

	gvs := []schema.GroupVersion{
		{Group: "gateway.networking.k8s.io", Version: "v1"},
		{Group: "gateway.envoyproxy.io", Version: "v1alpha1"},
		{Group: "inference.networking.k8s.io", Version: "v1"},
		{Group: "aigateway.envoyproxy.io", Version: "v1alpha1"},
	}
	mapperWithAI := meta.NewDefaultRESTMapper(gvs)
	mapperWithAI.Add(gatewaypack.GatewayAPIGatewayGVK, meta.RESTScopeNamespace)
	mapperWithAI.Add(gatewaypack.GatewayAPIHTTPRouteGVK, meta.RESTScopeNamespace)
	mapperWithAI.Add(gatewaypack.EnvoySecurityPolicyGVK, meta.RESTScopeNamespace)
	mapperWithAI.Add(gatewaypack.EnvoyBackendTrafficPolicyGVK, meta.RESTScopeNamespace)
	mapperWithAI.Add(gatewaypack.GAIEInferencePoolV1GVK, meta.RESTScopeNamespace)
	mapperWithAI.Add(gatewaypack.EnvoyAIGatewayRouteGVK, meta.RESTScopeNamespace)
	mapperWithAI.Add(gatewaypack.EnvoyAIServiceBackendGVK, meta.RESTScopeNamespace)

	w100 := int32(100)
	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: 1},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{GatewayClassName: "eg", BaseDomain: "apps.example.com"},
	}
	rt := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "llm-gw", Namespace: "team-a", Generation: 1},
		Spec: gatewayv1alpha1.GatewayRouteSpec{
			Workspace:  "team-a",
			TargetKind: "infer",
			TargetName: "qwen",
			AIGateway: &gatewayv1alpha1.GatewayAIRouteSpec{
				Enabled: true,
				TokenRateLimit: &gatewayv1alpha1.GatewayTokenRateLimitSpec{
					TokensPerMinute:   50000,
					RequestsPerMinute: 60,
				},
				Models: []gatewayv1alpha1.GatewayAIModelRule{
					{
						ModelName: "qwen-72b",
						Backends: []gatewayv1alpha1.GatewayAIModelBackend{
							{Name: "qwen-pool", Kind: "InferencePool", Weight: &w100, Priority: 0},
						},
					},
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithRESTMapper(mapperWithAI).
		WithObjects(gw, rt).
		WithStatusSubresource(gw, rt).
		Build()

	recAI := &GatewayRouteReconciler{Client: c, RESTMapper: mapperWithAI}
	if _, err := recAI.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt)}); err != nil {
		t.Fatalf("Reconcile Envoy AI Gateway route: %v", err)
	}

	var gotRT gatewayv1alpha1.GatewayRoute
	_ = c.Get(ctx, client.ObjectKeyFromObject(rt), &gotRT)
	if gotRT.Status.AIGatewayMode != gatewaypack.AIGatewayModeEnvoy || gotRT.Status.AIGatewayRouteObject != "AIGatewayRoute/kp-ai-llm-gw" {
		t.Fatalf("unexpected AI Gateway status: %+v", gotRT.Status)
	}
	cond := meta.FindStatusCondition(gotRT.Status.Conditions, condAIGatewayReady)
	if cond == nil || cond.Status != metav1.ConditionTrue {
		t.Fatalf("expected AIGatewayReady=True, got %+v", cond)
	}
	var aiObj, aibObj unstructured.Unstructured
	aiObj.SetGroupVersionKind(gatewaypack.EnvoyAIGatewayRouteGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "team-a", Name: "kp-ai-llm-gw"}, &aiObj); err != nil {
		t.Fatalf("expected AIGatewayRoute materialized: %v", err)
	}
	aibObj.SetGroupVersionKind(gatewaypack.EnvoyAIServiceBackendGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "team-a", Name: "kp-aib-llm-gw-0"}, &aibObj); err != nil {
		t.Fatalf("expected AIServiceBackend materialized: %v", err)
	}

	// Disable AI Gateway -> prunes AIGatewayRoute + AIServiceBackend objects.
	_ = c.Get(ctx, client.ObjectKeyFromObject(rt), rt)
	rt.Spec.AIGateway.Enabled = false
	_ = c.Update(ctx, rt)
	if _, err := recAI.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt)}); err != nil {
		t.Fatalf("Reconcile disabled AI Gateway: %v", err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(rt), &gotRT)
	if gotRT.Status.AIGatewayMode != "" || gotRT.Status.AIGatewayRouteObject != "" {
		t.Fatalf("expected AI Gateway fields cleared on disable, got %+v", gotRT.Status)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "team-a", Name: "kp-ai-llm-gw"}, &aiObj); !apierrors.IsNotFound(err) {
		t.Fatalf("expected AIGatewayRoute deleted on disable, got %v", err)
	}

	// Re-enable without Envoy AI Gateway CRDs installed -> graceful standard-fallback.
	_ = c.Get(ctx, client.ObjectKeyFromObject(rt), rt)
	rt.Spec.AIGateway.Enabled = true
	_ = c.Update(ctx, rt)
	recFallback := &GatewayRouteReconciler{Client: c, RESTMapper: gatewayAPIMapper(true, true)}
	if _, err := recFallback.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt)}); err != nil {
		t.Fatalf("Reconcile fallback AI Gateway: %v", err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(rt), &gotRT)
	if gotRT.Status.Phase != wellknown.PhaseRunning || gotRT.Status.AIGatewayMode != gatewaypack.AIGatewayModeFallback {
		t.Fatalf("expected Running with standard-fallback mode, got %+v", gotRT.Status)
	}
	condFallback := meta.FindStatusCondition(gotRT.Status.Conditions, condAIGatewayReady)
	if condFallback == nil || condFallback.Status != metav1.ConditionFalse || condFallback.Reason != "EnvoyAIGatewayNotInstalled" {
		t.Fatalf("expected AIGatewayReady=False EnvoyAIGatewayNotInstalled, got %+v", condFallback)
	}
}
