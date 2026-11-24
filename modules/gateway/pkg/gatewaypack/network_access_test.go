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

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

func TestNormalizeCIDRAndValidateDomain(t *testing.T) {
	p4, err := NormalizeCIDR(" 203.0.113.10 ")
	if err != nil || p4.String() != "203.0.113.10/32" {
		t.Fatalf("NormalizeCIDR plain IPv4 = (%v, %v), want 203.0.113.10/32", p4, err)
	}
	masked, err := NormalizeCIDR("10.20.30.40/8")
	if err != nil || masked.String() != "10.0.0.0/8" {
		t.Fatalf("NormalizeCIDR masked = (%v, %v), want 10.0.0.0/8", masked, err)
	}
	p6, err := NormalizeCIDR("2001:db8::1")
	if err != nil || p6.String() != "2001:db8::1/128" {
		t.Fatalf("NormalizeCIDR IPv6 = (%v, %v), want 2001:db8::1/128", p6, err)
	}
	mapped, err := NormalizeCIDR("::ffff:192.0.2.5")
	if err != nil || mapped.String() != "192.0.2.5/32" {
		t.Fatalf("NormalizeCIDR v4-mapped v6 = (%v, %v), want 192.0.2.5/32", mapped, err)
	}
	for _, bad := range []string{"", "not-an-ip", "10.0.0.0/99"} {
		if _, err := NormalizeCIDR(bad); err == nil {
			t.Errorf("NormalizeCIDR(%q) expected error", bad)
		}
	}

	d, err := ValidateDomain(" *.HuggingFace.CO ")
	if err != nil || d != "*.huggingface.co" {
		t.Fatalf("ValidateDomain = (%q, %v), want *.huggingface.co", d, err)
	}
	for _, bad := range []string{"", "https://pypi.org", "pypi.org/simple", "pypi.org:443", ".pypi.org", "pypi.org.", "a.*.com", "bad label.com"} {
		if _, err := ValidateDomain(bad); err == nil {
			t.Errorf("ValidateDomain(%q) expected error", bad)
		}
	}
}

func TestValidateNetworkAccessPolicyErrors(t *testing.T) {
	base := func() *gatewayv1alpha1.NetworkAccessPolicy {
		return &gatewayv1alpha1.NetworkAccessPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "team-a"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "team-a",
				Mode:      "Allowlist",
				CIDRs:     []string{"10.0.0.0/8"},
			},
		}
	}

	if _, err := ValidateNetworkAccessPolicy(base()); err != nil {
		t.Fatalf("valid policy failed: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*gatewayv1alpha1.NetworkAccessPolicy)
	}{
		{"missing workspace", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Workspace = "" }},
		{"namespace mismatch", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Namespace = "team-b" }},
		{"bad mode", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Mode = "Other" }},
		{"bad direction", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Direction = "Sideways" }},
		{"bad protocol", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Protocol = "ICMP" }},
		{"blocklist with ports", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Mode = "Blocklist"; p.Spec.Ports = []int32{443} }},
		{"invalid port", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Ports = []int32{70000} }},
		{"empty targets", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.CIDRs = nil; p.Spec.Domains = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := base()
			tc.mutate(p)
			if _, err := ValidateNetworkAccessPolicy(p); err == nil {
				t.Fatalf("%s: expected validation error", tc.name)
			}
		})
	}
}

func TestCompileAllowlistAndSandboxesExcluded(t *testing.T) {
	policies := []gatewayv1alpha1.NetworkAccessPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "allow-pypi", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Allowlist",
				Direction: "Egress",
				CIDRs:     []string{"10.0.0.0/8", "10.1.0.0/16"},
				Ports:     []int32{443, 80},
				Protocol:  "All",
			},
		},
	}

	egress, ingress := CompileWorkspaceNetworkPolicies("acme", "acme", policies)
	if ingress != nil {
		t.Fatalf("expected nil ingress policy, got %+v", ingress)
	}
	if egress == nil {
		t.Fatal("expected non-nil egress policy")
	}
	if egress.Name != WorkspaceEgressNetworkPolicyName || egress.Namespace != "acme" {
		t.Fatalf("unexpected identity %s/%s", egress.Namespace, egress.Name)
	}
	if len(egress.Spec.PodSelector.MatchExpressions) != 1 ||
		egress.Spec.PodSelector.MatchExpressions[0].Key != wellknown.LabelWorkloadKind ||
		egress.Spec.PodSelector.MatchExpressions[0].Operator != metav1.LabelSelectorOpNotIn ||
		!slices.Contains(egress.Spec.PodSelector.MatchExpressions[0].Values, wellknown.WorkloadSandbox) {
		t.Fatalf("egress PodSelector must exclude sandboxes: %+v", egress.Spec.PodSelector)
	}
	// Baseline intra-ws + CoreDNS + 1 allowlist rule = 3 rules.
	if len(egress.Spec.Egress) != 3 {
		t.Fatalf("egress rules = %d, want 3", len(egress.Spec.Egress))
	}
	rule := egress.Spec.Egress[2]
	// Collapsed 10.1.0.0/16 under 10.0.0.0/8 -> 1 peer.
	if len(rule.To) != 1 || rule.To[0].IPBlock == nil || rule.To[0].IPBlock.CIDR != "10.0.0.0/8" {
		t.Fatalf("unexpected allowlist peers: %+v", rule.To)
	}
	// 2 sorted ports * 2 protocols (TCP+UDP) = 4 port entries.
	if len(rule.Ports) != 4 ||
		rule.Ports[0].Port.IntVal != 80 || *rule.Ports[0].Protocol != corev1.ProtocolTCP ||
		rule.Ports[1].Port.IntVal != 80 || *rule.Ports[1].Protocol != corev1.ProtocolUDP ||
		rule.Ports[2].Port.IntVal != 443 {
		t.Fatalf("unexpected ports: %+v", rule.Ports)
	}
}

func TestCompileBlocklistOnlyAndDefaultRouteHandling(t *testing.T) {
	policies := []gatewayv1alpha1.NetworkAccessPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "block-bad", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Blocklist",
				Direction: "Both",
				CIDRs:     []string{"198.51.100.0/24", "198.51.100.42", "2001:db8:bad::/48"},
			},
		},
	}

	egress, ingress := CompileWorkspaceNetworkPolicies("acme", "acme", policies)
	if egress == nil || ingress == nil {
		t.Fatalf("expected both egress and ingress policies, got egress=%v ingress=%v", egress != nil, ingress != nil)
	}
	// Egress has 2 baselines + 1 blocklist rule.
	if len(egress.Spec.Egress) != 3 {
		t.Fatalf("egress rules = %d, want 3", len(egress.Spec.Egress))
	}
	peers := egress.Spec.Egress[2].To
	if len(peers) != 2 {
		t.Fatalf("expected IPv4 and IPv6 peers, got %d", len(peers))
	}
	if peers[0].IPBlock.CIDR != "0.0.0.0/0" || !slices.Equal(peers[0].IPBlock.Except, []string{"198.51.100.0/24"}) {
		t.Fatalf("unexpected IPv4 blocklist peer: %+v", peers[0].IPBlock)
	}
	if peers[1].IPBlock.CIDR != "::/0" || !slices.Equal(peers[1].IPBlock.Except, []string{"2001:db8:bad::/48"}) {
		t.Fatalf("unexpected IPv6 blocklist peer: %+v", peers[1].IPBlock)
	}

	// Blocking 0.0.0.0/0 omits IPv4 peer rather than putting 0.0.0.0/0 into Except.
	fullV4Block := []gatewayv1alpha1.NetworkAccessPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "block-all-v4", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Blocklist",
				Direction: "Egress",
				CIDRs:     []string{"0.0.0.0/0"},
			},
		},
	}
	eg2, _ := CompileWorkspaceNetworkPolicies("acme", "acme", fullV4Block)
	if eg2 == nil || len(eg2.Spec.Egress) != 3 {
		t.Fatalf("unexpected egress rules for v4 full block: %+v", eg2)
	}
	if len(eg2.Spec.Egress[2].To) != 1 || eg2.Spec.Egress[2].To[0].IPBlock.CIDR != "::/0" {
		t.Fatalf("expected only ::/0 peer when 0.0.0.0/0 blocked, got %+v", eg2.Spec.Egress[2].To)
	}

	// Blocking both 0.0.0.0/0 and ::/0 leaves only baseline rules (denies all external).
	fullBothBlock := []gatewayv1alpha1.NetworkAccessPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "block-all", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Blocklist",
				Direction: "Egress",
				CIDRs:     []string{"0.0.0.0/0", "::/0"},
			},
		},
	}
	eg3, _ := CompileWorkspaceNetworkPolicies("acme", "acme", fullBothBlock)
	if eg3 == nil || len(eg3.Spec.Egress) != 2 {
		t.Fatalf("expected 2 baseline rules when all external IPv4/IPv6 blocked, got %+v", eg3)
	}
}

func TestCompileBlocklistOverridesAllowlist(t *testing.T) {
	policies := []gatewayv1alpha1.NetworkAccessPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "allow-corp", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Allowlist",
				Direction: "Egress",
				CIDRs:     []string{"10.0.0.0/8", "192.168.10.0/24"},
				Ports:     []int32{443},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "deny-sub", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Blocklist",
				Direction: "Egress",
				CIDRs:     []string{"10.2.0.0/16", "192.168.0.0/16"},
			},
		},
	}

	egress, _ := CompileWorkspaceNetworkPolicies("acme", "acme", policies)
	if egress == nil || len(egress.Spec.Egress) != 3 {
		t.Fatalf("expected 3 egress rules, got %+v", egress)
	}
	peers := egress.Spec.Egress[2].To
	// 192.168.10.0/24 is fully covered by 192.168.0.0/16 so it is dropped; 10.0.0.0/8 gets Except 10.2.0.0/16.
	if len(peers) != 1 || peers[0].IPBlock.CIDR != "10.0.0.0/8" || !slices.Equal(peers[0].IPBlock.Except, []string{"10.2.0.0/16"}) {
		t.Fatalf("unexpected subtracted allowlist peers: %+v", peers)
	}

	// If blocklist covers the entire allowlist, still emit baseline-only policy so external stays blocked.
	policies[1].Spec.CIDRs = []string{"10.0.0.0/8", "192.168.0.0/16"}
	eg2, _ := CompileWorkspaceNetworkPolicies("acme", "acme", policies)
	if eg2 == nil || len(eg2.Spec.Egress) != 2 {
		t.Fatalf("expected baseline-only egress policy when blocklist covers full allowlist, got %+v", eg2)
	}
}

func TestCompileSkipsDisabledDeletingAndDomainOnly(t *testing.T) {
	now := metav1.Now()
	policies := []gatewayv1alpha1.NetworkAccessPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "disabled", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme", Mode: "Allowlist", CIDRs: []string{"10.0.0.0/8"}, Disabled: true,
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "deleting", Namespace: "acme", DeletionTimestamp: &now},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme", Mode: "Blocklist", CIDRs: []string{"1.2.3.4"},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "domain-only", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme", Mode: "Allowlist", Domains: []string{"pypi.org"},
			},
		},
	}

	egress, ingress := CompileWorkspaceNetworkPolicies("acme", "acme", policies)
	if egress != nil || ingress != nil {
		t.Fatalf("expected nil NetworkPolicies, got egress=%v ingress=%v", egress, ingress)
	}

	// Verify ingress baseline preserves kubeport-system.
	policies = append(policies, gatewayv1alpha1.NetworkAccessPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "ingress-allow", Namespace: "acme"},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme", Mode: "Allowlist", Direction: "Ingress", CIDRs: []string{"172.16.0.0/12"},
		},
	})
	egress, ingress = CompileWorkspaceNetworkPolicies("acme", "acme", policies)
	if egress != nil || ingress == nil {
		t.Fatalf("expected ingress policy only, got egress=%v ingress=%v", egress, ingress)
	}
	if len(ingress.Spec.Ingress) != 3 {
		t.Fatalf("ingress rules = %d, want 3", len(ingress.Spec.Ingress))
	}
	sysPeer := ingress.Spec.Ingress[1].From[0]
	if sysPeer.NamespaceSelector == nil || sysPeer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != wellknown.SystemNamespace {
		t.Fatalf("expected kubeport-system ingress baseline, got %+v", sysPeer)
	}
	var _ = networkingv1.NetworkPolicy{}
}
