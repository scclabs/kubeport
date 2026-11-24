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
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

func TestValidateHTTPGateway(t *testing.T) {
	if err := ValidateHTTPGateway(&gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{Driver: DriverIngress, IngressClassName: "nginx", BaseDomain: "apps.example.com"},
	}); err != nil {
		t.Fatalf("valid Ingress gateway failed: %v", err)
	}

	if err := ValidateHTTPGateway(&gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "gw"},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{Driver: DriverGatewayAPI, GatewayClassName: "cilium"},
	}); err != nil {
		t.Fatalf("valid GatewayAPI gateway failed: %v", err)
	}

	bad := []*gatewayv1alpha1.HTTPGateway{
		nil,
		{Spec: gatewayv1alpha1.HTTPGatewaySpec{Driver: "Other"}},
		{Spec: gatewayv1alpha1.HTTPGatewaySpec{Driver: DriverGatewayAPI}},
		{Spec: gatewayv1alpha1.HTTPGatewaySpec{Driver: DriverIngress, HTTPPort: 70000}},
		{Spec: gatewayv1alpha1.HTTPGatewaySpec{Driver: DriverIngress, BaseDomain: "*.example.com"}},
	}
	for i, gw := range bad {
		if err := ValidateHTTPGateway(gw); err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
}

func TestResolveIngressRouteAndBuilders(t *testing.T) {
	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			Driver:             DriverGatewayAPI,
			GatewayClassName:   "cilium",
			IngressClassName:   "nginx",
			BaseDomain:         "apps.cluster.local",
			TLSSecretRef:       "cluster-tls",
			AllowedWorkspaces:  []string{"team-a"},
			DefaultAnnotations: map[string]string{"nginx.ingress.kubernetes.io/proxy-read-timeout": "600", "override": "gw"},
		},
	}

	route := &gatewayv1alpha1.IngressRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: "team-a"},
		Spec: gatewayv1alpha1.IngressRouteSpec{
			Workspace:   "team-a",
			TargetKind:  "infer",
			TargetName:  "qwen-svc",
			TLSEnabled:  true,
			AuthMode:    "sts-jwt",
			Annotations: map[string]string{"override": "route"},
		},
	}

	res, err := ResolveIngressRoute(route, gw)
	if err != nil {
		t.Fatalf("ResolveIngressRoute failed: %v", err)
	}
	if res.Driver != DriverGatewayAPI {
		t.Fatalf("driver = %q, want GatewayAPI", res.Driver)
	}
	if res.Host != "qwen-team-a.apps.cluster.local" {
		t.Fatalf("host = %q", res.Host)
	}
	if res.URL != "https://qwen-team-a.apps.cluster.local" {
		t.Fatalf("url = %q", res.URL)
	}
	if res.TargetPort != 8000 || res.TLSSecretName != "cluster-tls" || res.GatewayNamespace != wellknown.SystemNamespace {
		t.Fatalf("unexpected resolved fields: %+v", res)
	}
	if res.Annotations["override"] != "route" || res.Annotations[AnnotationAuthMode] != "sts-jwt" {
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

	// HTTPRoute builder (Exact path)
	res.Path = "/v1"
	res.PathType = "Exact"
	hr := BuildGatewayHTTPRoute(route, res)
	if hr.GetName() != "kp-route-qwen" || hr.GetNamespace() != "team-a" {
		t.Fatalf("unexpected httproute identity %s/%s", hr.GetNamespace(), hr.GetName())
	}
	rules, _, _ := unstructured.NestedSlice(hr.Object, "spec", "rules")
	matches := rules[0].(map[string]any)["matches"].([]any)
	pathMatch := matches[0].(map[string]any)["path"].(map[string]any)
	if pathMatch["type"] != "Exact" || pathMatch["value"] != "/v1" {
		t.Fatalf("unexpected path match: %+v", pathMatch)
	}

	// Ingress builder
	ing := BuildKubernetesIngress(route, res)
	if ing.Name != "kp-route-qwen" || *ing.Spec.IngressClassName != "nginx" {
		t.Fatalf("unexpected ingress: %+v", ing)
	}
	if len(ing.Spec.TLS) != 1 || ing.Spec.TLS[0].SecretName != "cluster-tls" {
		t.Fatalf("unexpected ingress TLS: %+v", ing.Spec.TLS)
	}
	if *ing.Spec.Rules[0].HTTP.Paths[0].PathType != networkingv1.PathTypeExact {
		t.Fatalf("unexpected ingress pathType: %v", *ing.Spec.Rules[0].HTTP.Paths[0].PathType)
	}

	// Workspace restriction
	blockedRoute := route.DeepCopy()
	blockedRoute.Namespace = "team-b"
	blockedRoute.Spec.Workspace = "team-b"
	if _, err := ResolveIngressRoute(blockedRoute, gw); err == nil {
		t.Fatal("expected workspace allowlist error")
	}

	// Missing host without BaseDomain
	if _, err := ResolveIngressRoute(&gatewayv1alpha1.IngressRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "r", Namespace: "team-a"},
		Spec:       gatewayv1alpha1.IngressRouteSpec{Workspace: "team-a", TargetName: "svc"},
	}, nil); err == nil {
		t.Fatal("expected missing host error when no BaseDomain")
	}
}
