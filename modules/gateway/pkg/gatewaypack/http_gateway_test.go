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

package gatewaypack

import (
	"slices"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func TestValidateHTTPGateway(t *testing.T) {
	if err := ValidateHTTPGateway(&gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "gw"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			GatewayClassName:   "cilium",
			DataPlaneNamespace: "kube-system",
			PolicyDialect:      DialectAuto,
			BaseDomain:         "apps.example.com",
		},
	}); err != nil {
		t.Fatalf("valid Gateway API HTTPGateway failed: %v", err)
	}

	bad := []*gatewayv1alpha1.HTTPGateway{
		nil,
		{Spec: gatewayv1alpha1.HTTPGatewaySpec{}},
		{Spec: gatewayv1alpha1.HTTPGatewaySpec{GatewayClassName: "cilium", PolicyDialect: "Unknown"}},
		{Spec: gatewayv1alpha1.HTTPGatewaySpec{GatewayClassName: "cilium", HTTPPort: 70000}},
		{Spec: gatewayv1alpha1.HTTPGatewaySpec{GatewayClassName: "cilium", BaseDomain: "*.example.com"}},
	}
	for i, gw := range bad {
		if err := ValidateHTTPGateway(gw); err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
}

func TestResolveGatewayRouteAndBuilders(t *testing.T) {
	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			GatewayClassName:     "eg",
			DataPlaneNamespace:   "envoy-gateway-system",
			DataPlanePodSelector: map[string]string{"gateway.envoyproxy.io/owning-gateway-name": "default"},
			BaseDomain:           "apps.cluster.local",
			TLSSecretRef:         "cluster-tls",
			AllowedWorkspaces:    []string{"team-a"},
			DefaultAnnotations:   map[string]string{"override": "gw"},
		},
	}

	wsPolicies := []gatewayv1alpha1.NetworkAccessPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "corp-ingress", Namespace: "team-a"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "team-a",
				Mode:      "Allowlist",
				Direction: "Ingress",
				CIDRs:     []string{"203.0.113.0/24", "198.51.100.0/24"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "block-bad-ip", Namespace: "team-a"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "team-a",
				Mode:      "Blocklist",
				Direction: "Ingress",
				CIDRs:     []string{"203.0.113.99"},
			},
		},
	}

	route := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: "team-a"},
		Spec: gatewayv1alpha1.GatewayRouteSpec{
			Workspace:    "team-a",
			TargetKind:   "infer",
			TargetName:   "qwen-svc",
			TLSEnabled:   true,
			AuthMode:     "sts-jwt",
			AllowedCIDRs: []string{"203.0.113.0/25"},
			Annotations:  map[string]string{"override": "route"},
		},
	}

	res, err := ResolveGatewayRoute(route, gw, wsPolicies)
	if err != nil {
		t.Fatalf("ResolveGatewayRoute failed: %v", err)
	}
	if res.Host != "qwen-team-a.apps.cluster.local" {
		t.Fatalf("host = %q", res.Host)
	}
	if res.URL != "https://qwen-team-a.apps.cluster.local" {
		t.Fatalf("url = %q", res.URL)
	}
	if res.SectionName != "https" || res.TargetPort != 8000 || res.GatewayNamespace != wellknown.SystemNamespace {
		t.Fatalf("unexpected resolved fields: %+v", res)
	}
	// Route allowedCIDRs (203.0.113.0/25) intersects workspace allowlist -> 203.0.113.0/25; deny keeps 203.0.113.99/32.
	if !slices.Equal(res.ClientIPPolicy.AllowCIDRs, []string{"203.0.113.0/25"}) {
		t.Fatalf("unexpected allowCIDRs: %v", res.ClientIPPolicy.AllowCIDRs)
	}
	if !slices.Equal(res.ClientIPPolicy.DenyCIDRs, []string{"203.0.113.99/32"}) {
		t.Fatalf("unexpected denyCIDRs: %v", res.ClientIPPolicy.DenyCIDRs)
	}
	if res.Annotations["override"] != "route" ||
		res.Annotations[AnnotationAuthMode] != "sts-jwt" ||
		res.Annotations[AnnotationAllowCIDRs] != "203.0.113.0/25" ||
		res.Annotations[AnnotationDenyCIDRs] != "203.0.113.99/32" {
		t.Fatalf("unexpected annotations: %+v", res.Annotations)
	}

	// Gateway object builder
	gwObj := BuildGatewayObject(gw)
	if gwObj.GetNamespace() != wellknown.SystemNamespace || gwObj.GetName() != "default" {
		t.Fatalf("unexpected gateway identity: %s/%s", gwObj.GetNamespace(), gwObj.GetName())
	}
	listeners, _, _ := unstructured.NestedSlice(gwObj.Object, "spec", "listeners")
	if len(listeners) != 2 {
		t.Fatalf("expected HTTP + HTTPS listeners, got %d", len(listeners))
	}

	// HTTPRoute builder (Exact path + sectionName)
	res.Path = "/v1"
	res.PathType = "Exact"
	hr := BuildGatewayHTTPRoute(route, res)
	if hr.GetName() != "kp-route-qwen" || hr.GetNamespace() != "team-a" {
		t.Fatalf("unexpected httproute identity %s/%s", hr.GetNamespace(), hr.GetName())
	}
	parentRefs, _, _ := unstructured.NestedSlice(hr.Object, "spec", "parentRefs")
	if parentRefs[0].(map[string]any)["sectionName"] != "https" {
		t.Fatalf("expected sectionName=https on parentRef, got %+v", parentRefs[0])
	}
	rules, _, _ := unstructured.NestedSlice(hr.Object, "spec", "rules")
	matches := rules[0].(map[string]any)["matches"].([]any)
	pathMatch := matches[0].(map[string]any)["path"].(map[string]any)
	if pathMatch["type"] != "Exact" || pathMatch["value"] != "/v1" {
		t.Fatalf("unexpected path match: %+v", pathMatch)
	}

	// Envoy Gateway SecurityPolicy builder (client-IP authorization + JWT)
	sp := BuildEnvoySecurityPolicy(route, gw, res)
	if sp == nil || sp.GetName() != "kp-route-qwen" {
		t.Fatalf("expected SecurityPolicy, got %+v", sp)
	}
	defAct, _, _ := unstructured.NestedString(sp.Object, "spec", "authorization", "defaultAction")
	if defAct != "Deny" {
		t.Fatalf("defaultAction = %q, want Deny for allowlist", defAct)
	}
	authRules, _, _ := unstructured.NestedSlice(sp.Object, "spec", "authorization", "rules")
	if len(authRules) != 2 || authRules[0].(map[string]any)["action"] != "Deny" || authRules[1].(map[string]any)["action"] != "Allow" {
		t.Fatalf("expected Deny before Allow in SecurityPolicy authorization rules: %+v", authRules)
	}
	if _, found, _ := unstructured.NestedMap(sp.Object, "spec", "jwt"); !found {
		t.Fatalf("expected jwt block for sts-jwt authMode")
	}

	// api-key mode emits extAuth pointing at /v1/auth/verify?workspace=team-a
	res.AuthMode = "api-key"
	spAPIKey := BuildEnvoySecurityPolicy(route, gw, res)
	extPath, _, _ := unstructured.NestedString(spAPIKey.Object, "spec", "extAuth", "http", "path")
	if extPath != "/v1/auth/verify?workspace=team-a" {
		t.Fatalf("extAuth path = %q", extPath)
	}

	// Workspace restriction
	blockedRoute := route.DeepCopy()
	blockedRoute.Namespace = "team-b"
	blockedRoute.Spec.Workspace = "team-b"
	if _, err := ResolveGatewayRoute(blockedRoute, gw, nil); err == nil {
		t.Fatal("expected workspace allowlist error")
	}

	// Missing host without BaseDomain
	if _, err := ResolveGatewayRoute(&gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "r", Namespace: "team-a"},
		Spec:       gatewayv1alpha1.GatewayRouteSpec{Workspace: "team-a", TargetName: "svc"},
	}, nil, nil); err == nil {
		t.Fatal("expected missing host error when no BaseDomain")
	}
}

func TestDedicatedHTTPGatewayAndClientTrafficPolicy(t *testing.T) {
	// Dedicated requires workspace; Shared forbids workspace.
	if err := ValidateHTTPGateway(&gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-ded"},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{TenancyMode: gatewayv1alpha1.TenancyModeDedicated, GatewayClassName: "eg"},
	}); err == nil {
		t.Fatal("expected error when Dedicated HTTPGateway omits spec.workspace")
	}
	if err := ValidateHTTPGateway(&gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-shared"},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{TenancyMode: gatewayv1alpha1.TenancyModeShared, Workspace: "team-a", GatewayClassName: "eg"},
	}); err == nil {
		t.Fatal("expected error when Shared HTTPGateway sets spec.workspace")
	}

	dedGW := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a-gw"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			TenancyMode:      gatewayv1alpha1.TenancyModeDedicated,
			Workspace:        "team-a",
			Tier:             "dedicated-http-pro",
			GatewayClassName: "eg",
			BaseDomain:       "team-a.example.com",
			TrustedProxyHops: 2,
			ProxyProtocol:    true,
		},
	}
	if err := ValidateHTTPGateway(dedGW); err != nil {
		t.Fatalf("ValidateHTTPGateway dedicated: %v", err)
	}
	gwObj := BuildGatewayObject(dedGW)
	if gwObj.GetNamespace() != "team-a" {
		t.Fatalf("dedicated Gateway namespace = %q, want team-a", gwObj.GetNamespace())
	}
	if gwObj.GetLabels()[wellknown.LabelGatewayTenancy] != wellknown.GatewayTenancyDedicated ||
		gwObj.GetLabels()[wellknown.LabelGatewayWorkspace] != "team-a" {
		t.Fatalf("unexpected dedicated Gateway labels: %+v", gwObj.GetLabels())
	}
	listeners, _, _ := unstructured.NestedSlice(gwObj.Object, "spec", "listeners")
	from, _, _ := unstructured.NestedString(listeners[0].(map[string]any), "allowedRoutes", "namespaces", "from")
	if from != "Same" {
		t.Fatalf("dedicated Gateway listener allowedRoutes.namespaces.from = %q, want Same", from)
	}

	ctp := BuildEnvoyClientTrafficPolicy(dedGW)
	if ctp == nil || ctp.GroupVersionKind() != EnvoyClientTrafficPolicyGVK {
		t.Fatalf("expected Envoy ClientTrafficPolicy, got %+v", ctp)
	}
	hops, _, _ := unstructured.NestedInt64(ctp.Object, "spec", "clientIPDetection", "xForwardedFor", "numTrustedHops")
	pp, _, _ := unstructured.NestedBool(ctp.Object, "spec", "enableProxyProtocol")
	if hops != 2 || !pp {
		t.Fatalf("unexpected ClientTrafficPolicy spec: hops=%d pp=%v", hops, pp)
	}

	// Workspace requiring Dedicated rejects a Shared gateway.
	wsDed := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			Network: &workspacev1alpha1.WorkspaceNetworkSpec{
				GatewayAccessMode: gatewayv1alpha1.TenancyModeDedicated,
				IngressAllowCIDRs: []string{"10.20.0.0/16"},
			},
		},
	}
	sharedGW := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{GatewayClassName: "eg", BaseDomain: "shared.example.com"},
	}
	route := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "team-a"},
		Spec:       gatewayv1alpha1.GatewayRouteSpec{Workspace: "team-a", TargetName: "svc"},
	}
	if _, err := ResolveGatewayRouteForWorkspace(route, sharedGW, wsDed, nil); err == nil {
		t.Fatal("expected Dedicated-only workspace to reject Shared HTTPGateway")
	}
	res, err := ResolveGatewayRouteForWorkspace(route, dedGW, wsDed, nil)
	if err != nil {
		t.Fatalf("ResolveGatewayRouteForWorkspace dedicated: %v", err)
	}
	if !slices.Equal(res.ClientIPPolicy.AllowCIDRs, []string{"10.20.0.0/16"}) {
		t.Fatalf("expected Workspace.spec.network ingress allowlist merged into route, got %+v", res.ClientIPPolicy)
	}
}

func TestHTTPGatewayHardening(t *testing.T) {
	t.Setenv("KP_APISERVER_URL", "http://custom-release-kp-apiserver.kubeport-prod.svc:8080")

	sharedGW := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "shared-gw"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			GatewayClassName:  "eg",
			BaseDomain:        "apps.example.com",
			AllowedWorkspaces: []string{"team-a", "team-c"},
		},
	}

	// Listener selector must enforce AllowedWorkspaces on Shared HTTPGateway.
	gwObj := BuildGatewayObject(sharedGW)
	listeners, _, _ := unstructured.NestedSlice(gwObj.Object, "spec", "listeners")
	allowedNS, _, _ := unstructured.NestedMap(listeners[0].(map[string]any), "allowedRoutes", "namespaces")
	if allowedNS["from"] != "Selector" {
		t.Fatalf("expected Shared HTTPGateway with AllowedWorkspaces to use Selector, got %+v", allowedNS)
	}

	// Resolved GatewayRoute ignores attacker-controlled spec.gatewayNamespace when gw is present.
	route := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "team-a"},
		Spec: gatewayv1alpha1.GatewayRouteSpec{
			Workspace:        "team-a",
			GatewayRef:       "shared-gw",
			GatewayNamespace: "kube-system",
			TargetName:       "svc",
			AuthMode:         "sts-jwt",
		},
	}
	res, err := ResolveGatewayRoute(route, sharedGW, nil)
	if err != nil {
		t.Fatalf("ResolveGatewayRoute: %v", err)
	}
	if res.GatewayNamespace != wellknown.SystemNamespace {
		t.Fatalf("expected GatewayNamespace %q ignoring spoofed override, got %q", wellknown.SystemNamespace, res.GatewayNamespace)
	}

	// sts-jwt without IP ACL still generates workspace claim authorization + honors KP_APISERVER_URL.
	sp := BuildEnvoySecurityPolicy(route, sharedGW, res)
	if sp == nil {
		t.Fatal("expected SecurityPolicy for sts-jwt route")
	}
	defAct, _, _ := unstructured.NestedString(sp.Object, "spec", "authorization", "defaultAction")
	if defAct != "Deny" {
		t.Fatalf("expected defaultAction=Deny for sts-jwt workspace binding, got %q", defAct)
	}
	providers, _, _ := unstructured.NestedSlice(sp.Object, "spec", "jwt", "providers")
	jwksURI, _, _ := unstructured.NestedString(providers[0].(map[string]any), "remoteJWKS", "uri")
	if jwksURI != "http://custom-release-kp-apiserver.kubeport-prod.svc:8080/.well-known/jwks.json" {
		t.Fatalf("unexpected jwksURI: %q", jwksURI)
	}

	// api-key mode builds ReferenceGrant in custom kp-apiserver namespace.
	res.AuthMode = "api-key"
	rg := BuildEnvoyExtAuthReferenceGrant(route, sharedGW, res)
	if rg == nil || rg.GetNamespace() != "kubeport-prod" {
		t.Fatalf("expected ReferenceGrant in kubeport-prod, got %+v", rg)
	}

	// Disjoint DenyAll ClientIPPolicy fails closed with no Allow rule.
	res.AuthMode = "sts-jwt"
	res.ClientIPPolicy = &ClientIPPolicy{DenyAll: true, DenyCIDRs: []string{"0.0.0.0/0", "::/0"}}
	spDeny := BuildEnvoySecurityPolicy(route, sharedGW, res)
	authRules, _, _ := unstructured.NestedSlice(spDeny.Object, "spec", "authorization", "rules")
	for _, r := range authRules {
		if r.(map[string]any)["action"] == "Allow" {
			t.Fatalf("DenyAll policy must emit no Allow rule, got %+v", authRules)
		}
	}
}

func TestHTTPRouteTrafficSplitHeaderMirrorGAIEAndBackendTrafficPolicy(t *testing.T) {
	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{GatewayClassName: "eg", BaseDomain: "apps.example.com"},
	}

	// 1. Auto Canary dual-Service split.
	canaryRoute := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "llm", Namespace: "team-a"},
		Spec:       gatewayv1alpha1.GatewayRouteSpec{Workspace: "team-a", TargetKind: "infer", TargetName: "llm"},
	}
	resCanary, err := ResolveGatewayRouteWithInfer(canaryRoute, gw, nil, nil, &InferRouteTarget{
		CanaryActive:  true,
		StableService: "llm-stable",
		CanaryService: "llm-canary",
		CanaryWeight:  25,
	})
	if err != nil {
		t.Fatalf("Resolve canary: %v", err)
	}
	hrCanary := BuildGatewayHTTPRoute(canaryRoute, resCanary)
	rules, _, _ := unstructured.NestedSlice(hrCanary.Object, "spec", "rules")
	refs := rules[0].(map[string]any)["backendRefs"].([]any)
	if len(refs) != 2 ||
		refs[0].(map[string]any)["name"] != "llm-stable" || refs[0].(map[string]any)["weight"] != int64(75) ||
		refs[1].(map[string]any)["name"] != "llm-canary" || refs[1].(map[string]any)["weight"] != int64(25) {
		t.Fatalf("unexpected canary backendRefs: %+v", refs)
	}

	// 2. GAIE InferencePool backendRef.
	resPool, err := ResolveGatewayRouteWithInfer(canaryRoute, gw, nil, nil, &InferRouteTarget{
		InferencePoolName:  "llm-pool",
		InferencePoolGroup: GAIEInferencePoolV1GVK.Group,
	})
	if err != nil {
		t.Fatalf("Resolve GAIE: %v", err)
	}
	hrPool := BuildGatewayHTTPRoute(canaryRoute, resPool)
	rulesPool, _, _ := unstructured.NestedSlice(hrPool.Object, "spec", "rules")
	refPool := rulesPool[0].(map[string]any)["backendRefs"].([]any)[0].(map[string]any)
	if refPool["kind"] != "InferencePool" || refPool["name"] != "llm-pool" {
		t.Fatalf("unexpected InferencePool backendRef: %+v", refPool)
	}

	// 3. Explicit multi-backend + A/B header match + RequestMirror + BackendTrafficPolicy + SSE DisableTimeout.
	w90, w10 := int32(90), int32(10)
	govRoute := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "ab", Namespace: "team-a"},
		Spec: gatewayv1alpha1.GatewayRouteSpec{
			Workspace:  "team-a",
			TargetKind: "infer",
			TargetName: "llm",
			Backends: []gatewayv1alpha1.GatewayRouteBackend{
				{Name: "llm-b", Port: 8000, Headers: []gatewayv1alpha1.GatewayHeaderMatch{{Name: "X-Cohort", Value: "beta"}}},
				{Name: "llm-a", Port: 8000, Weight: &w90},
				{Name: "llm-b", Port: 8000, Weight: &w10},
			},
			Mirror: &gatewayv1alpha1.GatewayRouteMirrorSpec{TargetName: "llm-shadow", TargetPort: 8000, FractionPercent: 10},
			TrafficPolicy: &gatewayv1alpha1.GatewayTrafficPolicySpec{
				RateLimit:      &gatewayv1alpha1.GatewayRateLimitSpec{Requests: 100, Unit: "Minute", PerClientIP: true},
				CircuitBreaker: &gatewayv1alpha1.GatewayCircuitBreakerSpec{MaxConnections: 2048},
				Retry:          &gatewayv1alpha1.GatewayRetrySpec{NumRetries: 2, RetryOn: []string{"5xx"}, PerRetryTimeoutSeconds: 5},
				LoadBalancer:   "LeastRequest",
				DisableTimeout: true,
			},
		},
	}
	resGov, err := ResolveGatewayRouteWithInfer(govRoute, gw, nil, nil, nil)
	if err != nil {
		t.Fatalf("Resolve governed route: %v", err)
	}
	hrGov := BuildGatewayHTTPRoute(govRoute, resGov)
	govRules, _, _ := unstructured.NestedSlice(hrGov.Object, "spec", "rules")
	if len(govRules) != 2 {
		t.Fatalf("expected header rule + default rule, got %d", len(govRules))
	}
	headerRule := govRules[0].(map[string]any)
	if headerRule["timeouts"].(map[string]any)["request"] != "0s" {
		t.Fatalf("expected SSE 0s request timeout: %+v", headerRule["timeouts"])
	}
	if len(headerRule["filters"].([]any)) != 1 || headerRule["filters"].([]any)[0].(map[string]any)["type"] != "RequestMirror" {
		t.Fatalf("expected RequestMirror filter: %+v", headerRule["filters"])
	}

	btp := BuildEnvoyBackendTrafficPolicy(govRoute, gw, resGov)
	if btp == nil || btp.GroupVersionKind() != EnvoyBackendTrafficPolicyGVK {
		t.Fatalf("expected BackendTrafficPolicy, got %+v", btp)
	}
	lbType, _, _ := unstructured.NestedString(btp.Object, "spec", "loadBalancer", "type")
	reqTimeout, _, _ := unstructured.NestedString(btp.Object, "spec", "timeout", "http", "requestTimeout")
	if lbType != "LeastRequest" || reqTimeout != "0s" {
		t.Fatalf("unexpected BackendTrafficPolicy lb=%q timeout=%q", lbType, reqTimeout)
	}
}
