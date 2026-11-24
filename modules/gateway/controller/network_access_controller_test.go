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
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func networkAccessTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{corev1.AddToScheme, networkingv1.AddToScheme, gatewayv1alpha1.AddToScheme, workspacev1alpha1.AddToScheme} {
		if err := fn(s); err != nil {
			t.Fatalf("AddToScheme: %v", err)
		}
	}
	return s
}

func ciliumMapper(installed bool) meta.RESTMapper {
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{
		{Group: "cilium.io", Version: "v2"},
	})
	if installed {
		mapper.Add(gatewaypack.CiliumNetworkPolicyGVK, meta.RESTScopeNamespace)
	}
	return mapper
}

func TestNetworkAccessPolicyReconcilerNetworkPolicyFallback(t *testing.T) {
	s := networkAccessTestScheme(t)
	ctx := context.Background()

	httpGW := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			GatewayClassName:     "eg",
			DataPlaneNamespace:   "envoy-gateway-system",
			DataPlanePodSelector: map[string]string{"app": "envoy"},
		},
	}
	allow := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "allow-corp", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Allowlist",
			Direction: "Both",
			CIDRs:     []string{"10.0.0.0/8"},
			Ports:     []int32{443},
			Protocol:  "TCP",
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&gatewayv1alpha1.NetworkAccessPolicy{}).
		WithObjects(httpGW, allow).
		Build()
	rec := &NetworkAccessPolicyReconciler{Client: c, RESTMapper: ciliumMapper(false)}

	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(allow)}); err != nil {
		t.Fatalf("Reconcile allow: %v", err)
	}

	var egressNP, ingressNP networkingv1.NetworkPolicy
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: gatewaypack.WorkspaceEgressNetworkPolicyName}, &egressNP); err != nil {
		t.Fatalf("expected compiled egress NetworkPolicy: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: gatewaypack.WorkspaceIngressNetworkPolicyName}, &ingressNP); err != nil {
		t.Fatalf("expected compiled ingress NetworkPolicy: %v", err)
	}
	// Ingress NetworkPolicy must preserve the registered HTTPGateway data-plane namespace!
	foundEnvoyPeer := false
	for _, rule := range ingressNP.Spec.Ingress {
		for _, peer := range rule.From {
			if peer.NamespaceSelector != nil && peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] == "envoy-gateway-system" {
				foundEnvoyPeer = true
			}
		}
	}
	if !foundEnvoyPeer {
		t.Fatalf("expected envoy-gateway-system data-plane peer in ingress baseline: %+v", ingressNP.Spec.Ingress)
	}

	var gotAllow gatewayv1alpha1.NetworkAccessPolicy
	if err := c.Get(ctx, client.ObjectKeyFromObject(allow), &gotAllow); err != nil {
		t.Fatal(err)
	}
	if gotAllow.Status.Phase != wellknown.PhaseRunning ||
		gotAllow.Status.Engine != gatewaypack.EngineNetworkPolicy ||
		!slices.Equal(gotAllow.Status.EnforcedTargets, []string{"networkpolicy", "http-gateway", "ssh-gateway"}) {
		t.Fatalf("unexpected allow status: %+v", gotAllow.Status)
	}

	// Port-scoped Blocklist flags PortBlocklistRequiresCilium on standard NetworkPolicy.
	portDeny := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "port-deny", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Blocklist",
			CIDRs:     []string{"1.2.3.4"},
			Ports:     []int32{80},
		},
	}
	if err := c.Create(ctx, portDeny); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(portDeny)}); err != nil {
		t.Fatal(err)
	}
	var gotPortDeny gatewayv1alpha1.NetworkAccessPolicy
	if err := c.Get(ctx, client.ObjectKeyFromObject(portDeny), &gotPortDeny); err != nil {
		t.Fatal(err)
	}
	if kubeutil.IsConditionTrue(gotPortDeny.Status.Conditions, condEnforced) {
		t.Fatalf("expected Enforced=False for port-scoped Blocklist without Cilium: %+v", gotPortDeny.Status)
	}

	// Domain-only policy reports Enforced=False (DomainsRequireCilium) without Cilium.
	dom := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "allow-domain", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Allowlist",
			Domains:   []string{"pypi.org"},
		},
	}
	if err := c.Create(ctx, dom); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dom)}); err != nil {
		t.Fatal(err)
	}
	var gotDom gatewayv1alpha1.NetworkAccessPolicy
	if err := c.Get(ctx, client.ObjectKeyFromObject(dom), &gotDom); err != nil {
		t.Fatal(err)
	}
	if gotDom.Status.UnenforcedDomainCount != 1 || kubeutil.IsConditionTrue(gotDom.Status.Conditions, condEnforced) {
		t.Fatalf("unexpected domain-only status without Cilium: %+v", gotDom.Status)
	}
}

func TestNetworkAccessPolicyReconcilerCiliumEngine(t *testing.T) {
	s := networkAccessTestScheme(t)
	ctx := context.Background()

	dom := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "allow-hf", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Allowlist",
			Direction: "Egress",
			Domains:   []string{"pypi.org", "*.huggingface.co"},
			Ports:     []int32{443},
		},
	}
	portDeny := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "deny-ssh", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Blocklist",
			Direction: "Egress",
			CIDRs:     []string{"198.51.100.0/24"},
			Ports:     []int32{22},
		},
	}
	// Pre-existing legacy NetworkPolicy should be deleted when switching to Cilium engine.
	legacyNP := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: gatewaypack.WorkspaceEgressNetworkPolicyName, Namespace: "acme"},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&gatewayv1alpha1.NetworkAccessPolicy{}).
		WithObjects(dom, portDeny, legacyNP).
		Build()
	rec := &NetworkAccessPolicyReconciler{Client: c, RESTMapper: ciliumMapper(true)}

	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dom)}); err != nil {
		t.Fatalf("Reconcile cilium: %v", err)
	}

	var egCNP unstructured.Unstructured
	egCNP.SetGroupVersionKind(gatewaypack.CiliumNetworkPolicyGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: gatewaypack.WorkspaceEgressNetworkPolicyName}, &egCNP); err != nil {
		t.Fatalf("expected materialized CiliumNetworkPolicy: %v", err)
	}

	var checkLegacy networkingv1.NetworkPolicy
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: gatewaypack.WorkspaceEgressNetworkPolicyName}, &checkLegacy); !apierrors.IsNotFound(err) {
		t.Fatalf("expected legacy NetworkPolicy cleaned up on Cilium engine, got err=%v", err)
	}

	var gotDom, gotPortDeny gatewayv1alpha1.NetworkAccessPolicy
	if err := c.Get(ctx, client.ObjectKeyFromObject(dom), &gotDom); err != nil {
		t.Fatal(err)
	}
	if gotDom.Status.Engine != gatewaypack.EngineCilium ||
		gotDom.Status.EffectiveDomainCount != 2 ||
		gotDom.Status.UnenforcedDomainCount != 0 ||
		!kubeutil.IsConditionTrue(gotDom.Status.Conditions, condEnforced) ||
		!slices.Equal(gotDom.Status.CiliumPolicies, []string{gatewaypack.WorkspaceEgressNetworkPolicyName}) {
		t.Fatalf("unexpected Cilium domain policy status: %+v", gotDom.Status)
	}

	if err := c.Get(ctx, client.ObjectKeyFromObject(portDeny), &gotPortDeny); err != nil {
		t.Fatal(err)
	}
	if !kubeutil.IsConditionTrue(gotPortDeny.Status.Conditions, condEnforced) || gotPortDeny.Status.EffectiveCIDRCount != 1 {
		t.Fatalf("expected port-scoped Blocklist enforced on Cilium, got %+v", gotPortDeny.Status)
	}
}

func TestNetworkAccessReconcilerWorkspaceSpecNetworkAndCiliumBaseline(t *testing.T) {
	ctx := context.Background()
	s := networkAccessTestScheme(t)
	mapper := ciliumMapper(true)

	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "default-open"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Default Open",
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithRESTMapper(mapper).WithObjects(ws).Build()
	rec := &NetworkAccessPolicyReconciler{Client: c, RESTMapper: mapper}

	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Namespace: "default-open", Name: "__workspace__"}}); err != nil {
		t.Fatalf("reconcile workspace baseline: %v", err)
	}
	var cnp unstructured.Unstructured
	cnp.SetGroupVersionKind(gatewaypack.CiliumNetworkPolicyGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "default-open", Name: gatewaypack.WorkspaceEgressNetworkPolicyName}, &cnp); err != nil {
		t.Fatalf("expected Cilium default egress baseline for workspace with no NetworkAccessPolicy CRs: %v", err)
	}
	egDeny, _, _ := unstructured.NestedSlice(cnp.Object, "spec", "egressDeny")
	if len(egDeny) != 2 {
		t.Fatalf("expected cloud metadata + cross-workspace egressDeny baseline, got %+v", egDeny)
	}
}

func TestNetworkAccessPolicySyncsBuildNamespace(t *testing.T) {
	ctx := context.Background()
	s := networkAccessTestScheme(t)
	mapper := ciliumMapper(true)

	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Acme",
			Network: &workspacev1alpha1.WorkspaceNetworkSpec{
				EgressMode: "DenyAll",
			},
		},
	}
	wsNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: wellknown.WorkspaceNamespace("acme")}}
	buildNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: wellknown.BuildNamespace("acme")}}

	c := fake.NewClientBuilder().WithScheme(s).WithRESTMapper(mapper).WithObjects(ws, wsNS, buildNS).Build()
	rec := &NetworkAccessPolicyReconciler{Client: c, RESTMapper: mapper}

	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Namespace: wsNS.Name, Name: "__workspace__"}}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	var buildEgress unstructured.Unstructured
	buildEgress.SetGroupVersionKind(gatewaypack.CiliumNetworkPolicyGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: buildNS.Name, Name: gatewaypack.WorkspaceEgressNetworkPolicyName}, &buildEgress); err != nil {
		t.Fatalf("expected egress CiliumNetworkPolicy mirrored into %s: %v", buildNS.Name, err)
	}
}
