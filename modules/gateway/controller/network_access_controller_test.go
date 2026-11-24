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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func networkAccessTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{corev1.AddToScheme, networkingv1.AddToScheme, gatewayv1alpha1.AddToScheme} {
		if err := fn(s); err != nil {
			t.Fatalf("AddToScheme: %v", err)
		}
	}
	return s
}

func TestNetworkAccessPolicyReconcilerLifecycle(t *testing.T) {
	s := networkAccessTestScheme(t)
	ctx := context.Background()

	allow := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "allow-corp", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Allowlist",
			Direction: "Egress",
			CIDRs:     []string{"10.0.0.0/8"},
			Ports:     []int32{443},
			Protocol:  "TCP",
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&gatewayv1alpha1.NetworkAccessPolicy{}).
		WithObjects(allow).
		Build()
	rec := &NetworkAccessPolicyReconciler{Client: c}

	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(allow)}); err != nil {
		t.Fatalf("Reconcile allow: %v", err)
	}

	var egressNP networkingv1.NetworkPolicy
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: gatewaypack.WorkspaceEgressNetworkPolicyName}, &egressNP); err != nil {
		t.Fatalf("expected compiled egress NetworkPolicy: %v", err)
	}
	if len(egressNP.Spec.Egress) != 3 {
		t.Fatalf("egress rules = %d, want 3", len(egressNP.Spec.Egress))
	}

	var gotAllow gatewayv1alpha1.NetworkAccessPolicy
	if err := c.Get(ctx, client.ObjectKeyFromObject(allow), &gotAllow); err != nil {
		t.Fatalf("get allow: %v", err)
	}
	if gotAllow.Status.Phase != wellknown.PhaseRunning || gotAllow.Status.EffectiveCIDRCount != 1 {
		t.Fatalf("unexpected allow status: %+v", gotAllow.Status)
	}
	if !slices.Equal(gotAllow.Status.NetworkPolicies, []string{gatewaypack.WorkspaceEgressNetworkPolicyName}) {
		t.Fatalf("networkPolicies = %v", gotAllow.Status.NetworkPolicies)
	}

	// Add blocklist and an invalid policy; blocklist overrides allowlist and invalid sibling stays isolated.
	deny := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "deny-sub", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Blocklist",
			Direction: "Egress",
			CIDRs:     []string{"10.9.0.0/16"},
		},
	}
	invalid := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-rule", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Blocklist",
			CIDRs:     []string{"1.2.3.4"},
			Ports:     []int32{80},
		},
	}
	if err := c.Create(ctx, deny); err != nil {
		t.Fatalf("create deny: %v", err)
	}
	if err := c.Create(ctx, invalid); err != nil {
		t.Fatalf("create invalid: %v", err)
	}

	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(deny)}); err != nil {
		t.Fatalf("Reconcile deny: %v", err)
	}

	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: gatewaypack.WorkspaceEgressNetworkPolicyName}, &egressNP); err != nil {
		t.Fatalf("get updated egress NetworkPolicy: %v", err)
	}
	if !slices.Equal(egressNP.Spec.Egress[2].To[0].IPBlock.Except, []string{"10.9.0.0/16"}) {
		t.Fatalf("expected blocklist Except on allowlist peer, got %+v", egressNP.Spec.Egress[2].To[0].IPBlock)
	}

	var gotInvalid gatewayv1alpha1.NetworkAccessPolicy
	if err := c.Get(ctx, client.ObjectKeyFromObject(invalid), &gotInvalid); err != nil {
		t.Fatalf("get invalid: %v", err)
	}
	if gotInvalid.Status.Phase != phaseInvalid || kubeutil.IsConditionTrue(gotInvalid.Status.Conditions, condValid) {
		t.Fatalf("expected invalid status, got %+v", gotInvalid.Status)
	}

	// Domain-only policy stays Running with Enforced=False (DomainsRequireL7CNI).
	dom := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "allow-domain", Namespace: "acme", Generation: 1},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Allowlist",
			Domains:   []string{"pypi.org"},
		},
	}
	if err := c.Create(ctx, dom); err != nil {
		t.Fatalf("create dom: %v", err)
	}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dom)}); err != nil {
		t.Fatalf("Reconcile dom: %v", err)
	}
	var gotDom gatewayv1alpha1.NetworkAccessPolicy
	if err := c.Get(ctx, client.ObjectKeyFromObject(dom), &gotDom); err != nil {
		t.Fatalf("get dom: %v", err)
	}
	if gotDom.Status.Phase != wellknown.PhaseRunning || gotDom.Status.UnenforcedDomainCount != 1 || kubeutil.IsConditionTrue(gotDom.Status.Conditions, condEnforced) {
		t.Fatalf("unexpected domain-only status: %+v", gotDom.Status)
	}

	// Disabling active CIDR policies removes the materialized NetworkPolicy.
	if err := c.Get(ctx, client.ObjectKeyFromObject(allow), &gotAllow); err != nil {
		t.Fatal(err)
	}
	gotAllow.Spec.Disabled = true
	if err := c.Update(ctx, &gotAllow); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, deny); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(allow)}); err != nil {
		t.Fatalf("Reconcile disable: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: gatewaypack.WorkspaceEgressNetworkPolicyName}, &egressNP); !apierrors.IsNotFound(err) {
		t.Fatalf("expected egress NetworkPolicy deleted when disabled/removed, got err=%v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(allow), &gotAllow); err != nil {
		t.Fatal(err)
	}
	if gotAllow.Status.Phase != gatewaypack.PhaseDisabled {
		t.Fatalf("expected Disabled phase, got %+v", gotAllow.Status)
	}
}
