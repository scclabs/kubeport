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
	"encoding/json"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
)

func gatewayTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{corev1.AddToScheme, gatewayv1alpha1.AddToScheme, workspacev1alpha1.AddToScheme} {
		if err := fn(s); err != nil {
			t.Fatalf("AddToScheme: %v", err)
		}
	}
	return s
}

func TestSSHRoutePortReservationAndClientIPACL(t *testing.T) {
	s := gatewayTestScheme(t)
	gw := &gatewayv1alpha1.SSHGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec: gatewayv1alpha1.SSHGatewaySpec{
			Host:                     "gw.example.com",
			PortRange:                "30000-30005",
			LoadBalancerSourceRanges: []string{"203.0.113.0/24"},
			ProxyProtocol:            true,
		},
	}
	wsPol := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "allow-office", Namespace: "acme"},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Allowlist",
			Direction: "Ingress",
			CIDRs:     []string{"203.0.113.0/24"},
		},
	}
	r1 := &gatewayv1alpha1.SSHRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "r1", Namespace: "acme"},
		Spec: gatewayv1alpha1.SSHRouteSpec{
			Workspace:   "acme",
			TargetKind:  "devbox",
			TargetName:  "box-1",
			DeniedCIDRs: []string{"203.0.113.55"},
		},
	}
	r2 := &gatewayv1alpha1.SSHRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "r2", Namespace: "acme"},
		Spec: gatewayv1alpha1.SSHRouteSpec{
			Workspace:  "acme",
			TargetKind: "devbox",
			TargetName: "box-2",
			Protocol:   "https",
			Hostname:   "box2.apps.example.com",
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(gw, r1, r2).
		WithObjects(gw, wsPol, r1, r2).
		Build()
	rec := &SSHRouteReconciler{Client: c}
	gwRec := &SSHGatewayReconciler{Client: c}

	if _, err := rec.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(r1)}); err != nil {
		t.Fatalf("Reconcile r1: %v", err)
	}
	if _, err := rec.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(r2)}); err != nil {
		t.Fatalf("Reconcile r2: %v", err)
	}
	if _, err := gwRec.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gw)}); err != nil {
		t.Fatalf("Reconcile gw: %v", err)
	}

	var got1, got2 gatewayv1alpha1.SSHRoute
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(r1), &got1); err != nil {
		t.Fatalf("Get r1: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(r2), &got2); err != nil {
		t.Fatalf("Get r2: %v", err)
	}
	if got1.Status.Port == 0 || got2.Status.Port == 0 || got1.Status.Port == got2.Status.Port {
		t.Fatalf("ports must be distinct non-zero: r1=%d r2=%d", got1.Status.Port, got2.Status.Port)
	}
	if got2.Status.URL != "https://box2.apps.example.com:30001" {
		t.Fatalf("HTTP route URL = %q, want https://box2.apps.example.com:30001", got2.Status.URL)
	}
	if !slices.Equal(got1.Status.EffectiveClientAllowCIDRs, []string{"203.0.113.0/24"}) ||
		!slices.Equal(got1.Status.EffectiveClientDenyCIDRs, []string{"203.0.113.55/32"}) {
		t.Fatalf("unexpected SSHRoute effective ACLs: allow=%v deny=%v", got1.Status.EffectiveClientAllowCIDRs, got1.Status.EffectiveClientDenyCIDRs)
	}

	// Verify SSHGateway Service preserves client source IP (ExternalTrafficPolicy: Local) & LoadBalancerSourceRanges.
	var svc corev1.Service
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: gatewaypack.GatewayServiceName}, &svc); err != nil {
		t.Fatalf("expected kp-ssh-gateway Service: %v", err)
	}
	if svc.Spec.ExternalTrafficPolicy != corev1.ServiceExternalTrafficPolicyLocal {
		t.Fatalf("ExternalTrafficPolicy = %q, want Local", svc.Spec.ExternalTrafficPolicy)
	}
	if !slices.Equal(svc.Spec.LoadBalancerSourceRanges, []string{"203.0.113.0/24"}) {
		t.Fatalf("LoadBalancerSourceRanges = %v", svc.Spec.LoadBalancerSourceRanges)
	}

	// Verify kp-ssh-gateway-acl ConfigMap carries proxyProtocol + workspace & route ACLs.
	var cm corev1.ConfigMap
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: gatewaypack.GatewayACLConfigMapName}, &cm); err != nil {
		t.Fatalf("expected kp-ssh-gateway-acl ConfigMap: %v", err)
	}
	var doc gatewaypack.SSHGatewayACLDocument
	if err := json.Unmarshal([]byte(cm.Data["acl.json"]), &doc); err != nil {
		t.Fatalf("unmarshal acl.json: %v", err)
	}
	if !doc.ProxyProtocol || doc.Workspaces["acme"] == nil || doc.Routes["acme/r1"] == nil {
		t.Fatalf("unexpected SSH ACL document: %+v", doc)
	}
}

func TestDedicatedSSHGatewaySourceRangesAndQuota(t *testing.T) {
	s := gatewayTestScheme(t)
	ctx := context.Background()

	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "fin-team"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Finance",
			Quota:       workspacev1alpha1.WorkspaceQuota{MaxDedicatedGateways: 1},
			Network: &workspacev1alpha1.WorkspaceNetworkSpec{
				GatewayAccessMode: gatewayv1alpha1.TenancyModeDedicated,
				IngressAllowCIDRs: []string{"198.51.100.0/24"},
			},
		},
	}
	sharedGW := &gatewayv1alpha1.SSHGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec:       gatewayv1alpha1.SSHGatewaySpec{Host: "ssh.shared.example.com"},
	}
	dedGW1 := &gatewayv1alpha1.SSHGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "fin-ssh-1"},
		Spec: gatewayv1alpha1.SSHGatewaySpec{
			TenancyMode: gatewayv1alpha1.TenancyModeDedicated,
			Workspace:   "fin-team",
			Tier:        "dedicated-ssh",
			Host:        "ssh.fin.example.com",
		},
	}
	dedGW2 := &gatewayv1alpha1.SSHGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "fin-ssh-2"},
		Spec: gatewayv1alpha1.SSHGatewaySpec{
			TenancyMode: gatewayv1alpha1.TenancyModeDedicated,
			Workspace:   "fin-team",
			Host:        "ssh2.fin.example.com",
		},
	}
	rt := &gatewayv1alpha1.SSHRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "box-1", Namespace: "fin-team"},
		Spec:       gatewayv1alpha1.SSHRouteSpec{Workspace: "fin-team", TargetKind: "devbox", TargetName: "box-1"},
	}
	badSharedRt := &gatewayv1alpha1.SSHRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-shared", Namespace: "fin-team"},
		Spec:       gatewayv1alpha1.SSHRouteSpec{Workspace: "fin-team", GatewayRef: "default", TargetKind: "devbox", TargetName: "box-2"},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(ws, sharedGW, dedGW1, dedGW2, rt, badSharedRt).
		WithStatusSubresource(sharedGW, dedGW1, dedGW2, rt, badSharedRt).
		Build()

	gwRec := &SSHGatewayReconciler{Client: c}
	rtRec := &SSHRouteReconciler{Client: c}

	// Reconcile both dedicated gateways: fin-ssh-1 succeeds, fin-ssh-2 exceeds maxDedicatedGateways=1.
	if _, err := gwRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dedGW1)}); err != nil {
		t.Fatalf("reconcile dedGW1: %v", err)
	}
	if _, err := gwRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dedGW2)}); err != nil {
		t.Fatalf("reconcile dedGW2: %v", err)
	}

	var gotGW1, gotGW2 gatewayv1alpha1.SSHGateway
	if err := c.Get(ctx, client.ObjectKeyFromObject(dedGW1), &gotGW1); err != nil {
		t.Fatal(err)
	}
	if gotGW1.Status.Phase != wellknown.PhaseRunning ||
		gotGW1.Status.ServiceName != "fin-team/kp-ssh-gw-fin-ssh-1" ||
		!slices.Equal(gotGW1.Status.EffectiveSourceRanges, []string{"198.51.100.0/24"}) {
		t.Fatalf("unexpected dedicated SSHGateway status: %+v", gotGW1.Status)
	}
	// Verify dedicated Service pushed workspace allowlist to LoadBalancerSourceRanges.
	var svc corev1.Service
	if err := c.Get(ctx, client.ObjectKey{Namespace: "fin-team", Name: "kp-ssh-gw-fin-ssh-1"}, &svc); err != nil {
		t.Fatalf("expected dedicated SSH Service: %v", err)
	}
	if !slices.Equal(svc.Spec.LoadBalancerSourceRanges, []string{"198.51.100.0/24"}) {
		t.Fatalf("dedicated LoadBalancerSourceRanges = %v, want [198.51.100.0/24]", svc.Spec.LoadBalancerSourceRanges)
	}

	if err := c.Get(ctx, client.ObjectKeyFromObject(dedGW2), &gotGW2); err != nil {
		t.Fatal(err)
	}
	if gotGW2.Status.Phase != wellknown.PhaseInvalid {
		t.Fatalf("expected dedGW2 to fail QuotaExceeded, got %+v", gotGW2.Status)
	}

	// Auto-binding SSHRoute picks fin-ssh-1; explicit binding to Shared gateway is rejected.
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt)}); err != nil {
		t.Fatal(err)
	}
	if _, err := rtRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(badSharedRt)}); err != nil {
		t.Fatal(err)
	}
	var gotRt, gotBad gatewayv1alpha1.SSHRoute
	if err := c.Get(ctx, client.ObjectKeyFromObject(rt), &gotRt); err != nil {
		t.Fatal(err)
	}
	if gotRt.Status.Phase != wellknown.PhaseRunning || gotRt.Status.GatewayName != "fin-ssh-1" || gotRt.Status.Host != "ssh.fin.example.com" {
		t.Fatalf("expected SSHRoute auto-bound to fin-ssh-1, got %+v", gotRt.Status)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(badSharedRt), &gotBad); err != nil {
		t.Fatal(err)
	}
	if gotBad.Status.Phase != wellknown.PhaseInvalid {
		t.Fatalf("expected Dedicated-only workspace route to reject Shared SSHGateway, got %+v", gotBad.Status)
	}

	// MaxDedicatedGateways == -1 disables dedicated SSH gateways altogether.
	wsDisabled := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ssh-disabled"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "SSH Disabled",
			Quota:       workspacev1alpha1.WorkspaceQuota{MaxDedicatedGateways: -1},
		},
	}
	gwDisabled := &gatewayv1alpha1.SSHGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "ssh-disabled-gw"},
		Spec: gatewayv1alpha1.SSHGatewaySpec{
			TenancyMode: gatewayv1alpha1.TenancyModeDedicated,
			Workspace:   "ssh-disabled",
			Host:        "disabled.example.com",
		},
	}
	cDisabled := fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(wsDisabled, gwDisabled).
		WithStatusSubresource(gwDisabled).
		Build()
	recDisabled := &SSHGatewayReconciler{Client: cDisabled}
	if _, err := recDisabled.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gwDisabled)}); err != nil {
		t.Fatalf("reconcile gwDisabled: %v", err)
	}
	var gotDisabled gatewayv1alpha1.SSHGateway
	if err := cDisabled.Get(ctx, client.ObjectKeyFromObject(gwDisabled), &gotDisabled); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(gotDisabled.Status.Conditions, condValid)
	if gotDisabled.Status.Phase != wellknown.PhaseInvalid || cond == nil || cond.Reason != "QuotaDisabled" {
		t.Fatalf("expected QuotaDisabled Invalid when maxDedicatedGateways=-1, got phase=%s cond=%+v", gotDisabled.Status.Phase, cond)
	}
}

func TestSSHRoutePendingWithoutGatewayAndSSHGatewayTeardown(t *testing.T) {
	ctx := context.Background()
	s := gatewayTestScheme(t)

	// 1. SSHRoute with no SSHGateway CRs stays Pending instead of synthesizing a phantom gateway.
	rt := &gatewayv1alpha1.SSHRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "wait-gw", Namespace: "acme"},
		Spec:       gatewayv1alpha1.SSHRouteSpec{Workspace: "acme", TargetKind: "devbox", TargetName: "box-1"},
	}

	// 2. Spoofed cross-namespace NetworkAccessPolicy + disjoint LoadBalancerSourceRanges fail closed.
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Acme",
			Network: &workspacev1alpha1.WorkspaceNetworkSpec{
				IngressAllowCIDRs: []string{"198.51.100.0/24"},
			},
		},
	}
	spoofPol := &gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "spoof", Namespace: "evil"},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Allowlist",
			Direction: "Ingress",
			CIDRs:     []string{"0.0.0.0/0"},
		},
	}
	dedGW := &gatewayv1alpha1.SSHGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-ded"},
		Spec: gatewayv1alpha1.SSHGatewaySpec{
			TenancyMode:              gatewayv1alpha1.TenancyModeDedicated,
			Workspace:                "acme",
			Host:                     "ssh.acme.example.com",
			LoadBalancerSourceRanges: []string{"203.0.113.0/24"}, // disjoint with 198.51.100.0/24
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(rt, dedGW).
		WithObjects(rt, ws, spoofPol, dedGW).
		Build()

	rtRec := &SSHRouteReconciler{Client: c}
	gwRec := &SSHGatewayReconciler{Client: c}

	// Empty-gateway check uses a separate store without dedGW so Pending behavior is verified.
	cEmpty := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&gatewayv1alpha1.SSHRoute{}).WithObjects(rt.DeepCopy()).Build()
	rtRecEmpty := &SSHRouteReconciler{Client: cEmpty}
	if _, err := rtRecEmpty.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt)}); err != nil {
		t.Fatal(err)
	}
	var gotPending gatewayv1alpha1.SSHRoute
	if err := cEmpty.Get(ctx, client.ObjectKeyFromObject(rt), &gotPending); err != nil {
		t.Fatal(err)
	}
	if gotPending.Status.Phase != wellknown.PhasePending || gotPending.Status.Port != 0 {
		t.Fatalf("expected Pending route with port 0 when no SSHGateway exists, got %+v", gotPending.Status)
	}
	_ = rtRec

	// Reconcile dedicated SSHGateway with disjoint ranges -> fails closed to 0.0.0.0/32 and ignores spoofPol.
	if _, err := gwRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dedGW)}); err != nil {
		t.Fatal(err)
	}
	var svc corev1.Service
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "kp-ssh-gw-acme-ded"}, &svc); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(svc.Spec.LoadBalancerSourceRanges, []string{"0.0.0.0/32"}) {
		t.Fatalf("expected fail-closed LoadBalancerSourceRanges [0.0.0.0/32], got %v", svc.Spec.LoadBalancerSourceRanges)
	}

	// Delete dedicated SSHGateway -> finalizer deletes materialized Service & ACL ConfigMap.
	if err := c.Delete(ctx, dedGW); err != nil {
		t.Fatal(err)
	}
	if _, err := gwRec.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dedGW)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "kp-ssh-gw-acme-ded"}, &svc); !apierrors.IsNotFound(err) {
		t.Fatalf("expected Service deleted on SSHGateway teardown, got err=%v", err)
	}
	var cm corev1.ConfigMap
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "kp-ssh-gw-acme-ded-acl"}, &cm); !apierrors.IsNotFound(err) {
		t.Fatalf("expected ACL ConfigMap deleted on SSHGateway teardown, got err=%v", err)
	}
}
