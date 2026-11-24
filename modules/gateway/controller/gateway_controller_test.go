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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
)

func gatewayTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{corev1.AddToScheme, gatewayv1alpha1.AddToScheme} {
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
