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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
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

	// Blocklist with ports is valid in the API (enforced by Cilium; flagged on standard NetworkPolicy).
	pBlock := base()
	pBlock.Spec.Mode = "Blocklist"
	pBlock.Spec.Ports = []int32{443}
	norm, err := ValidateNetworkAccessPolicy(pBlock)
	if err != nil || !HasPortScopedBlocklist(norm) {
		t.Fatalf("expected valid port-scoped blocklist, got (%+v, %v)", norm, err)
	}

	cases := []struct {
		name   string
		mutate func(*gatewayv1alpha1.NetworkAccessPolicy)
	}{
		{"missing workspace", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Workspace = "" }},
		{"namespace mismatch", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Namespace = "team-b" }},
		{"bad mode", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Mode = "Other" }},
		{"bad direction", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Direction = "Sideways" }},
		{"bad scope", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Scope = "Cluster" }},
		{"bad protocol", func(p *gatewayv1alpha1.NetworkAccessPolicy) { p.Spec.Protocol = "ICMP" }},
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

	egress, ingress := CompileWorkspaceNetworkPoliciesWithOptions("acme", "acme", policies, WorkspaceCompileOptions{ProtectCloudMetadata: true})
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
	if len(egress.Spec.Egress) != 3 {
		t.Fatalf("egress rules = %d, want 3", len(egress.Spec.Egress))
	}
	rule := egress.Spec.Egress[2]
	if len(rule.To) != 1 || rule.To[0].IPBlock == nil || rule.To[0].IPBlock.CIDR != "10.0.0.0/8" {
		t.Fatalf("unexpected allowlist peers: %+v", rule.To)
	}
	if len(rule.Ports) != 4 ||
		rule.Ports[0].Port.IntVal != 80 || *rule.Ports[0].Protocol != corev1.ProtocolTCP ||
		rule.Ports[1].Port.IntVal != 80 || *rule.Ports[1].Protocol != corev1.ProtocolUDP ||
		rule.Ports[2].Port.IntVal != 443 {
		t.Fatalf("unexpected ports: %+v", rule.Ports)
	}
}

func TestCompileBlocklistIncludesMetadataGuardAndDefaultRouteHandling(t *testing.T) {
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

	egress, ingress := CompileWorkspaceNetworkPoliciesWithOptions("acme", "acme", policies, WorkspaceCompileOptions{ProtectCloudMetadata: true})
	if egress == nil || ingress == nil {
		t.Fatalf("expected both egress and ingress policies, got egress=%v ingress=%v", egress != nil, ingress != nil)
	}
	peers := egress.Spec.Egress[2].To
	if len(peers) != 2 {
		t.Fatalf("expected IPv4 and IPv6 peers, got %d", len(peers))
	}
	// Egress blocklist automatically appends cloud metadata guard 169.254.169.254/32.
	if peers[0].IPBlock.CIDR != "0.0.0.0/0" || !slices.Equal(peers[0].IPBlock.Except, []string{"198.51.100.0/24", wellknown.CloudMetadataCIDR}) {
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
	eg2, _ := CompileWorkspaceNetworkPoliciesWithOptions("acme", "acme", fullV4Block, WorkspaceCompileOptions{ProtectCloudMetadata: true})
	if eg2 == nil || len(eg2.Spec.Egress) != 3 || len(eg2.Spec.Egress[2].To) != 1 || eg2.Spec.Egress[2].To[0].IPBlock.CIDR != "::/0" {
		t.Fatalf("unexpected egress rules for v4 full block: %+v", eg2)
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
	eg3, _ := CompileWorkspaceNetworkPoliciesWithOptions("acme", "acme", fullBothBlock, WorkspaceCompileOptions{ProtectCloudMetadata: true})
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

	egress, _ := CompileWorkspaceNetworkPoliciesWithOptions("acme", "acme", policies, WorkspaceCompileOptions{ProtectCloudMetadata: true})
	if egress == nil || len(egress.Spec.Egress) != 3 {
		t.Fatalf("expected 3 egress rules, got %+v", egress)
	}
	peers := egress.Spec.Egress[2].To
	if len(peers) != 1 || peers[0].IPBlock.CIDR != "10.0.0.0/8" || !slices.Equal(peers[0].IPBlock.Except, []string{"10.2.0.0/16"}) {
		t.Fatalf("unexpected subtracted allowlist peers: %+v", peers)
	}

	policies[1].Spec.CIDRs = []string{"10.0.0.0/8", "192.168.0.0/16"}
	eg2, _ := CompileWorkspaceNetworkPoliciesWithOptions("acme", "acme", policies, WorkspaceCompileOptions{ProtectCloudMetadata: true})
	if eg2 == nil || len(eg2.Spec.Egress) != 2 {
		t.Fatalf("expected baseline-only egress policy when blocklist covers full allowlist, got %+v", eg2)
	}
}

func TestCompileIngressPreservesGatewayPeersAndHonorsScope(t *testing.T) {
	gwOnly := []gatewayv1alpha1.NetworkAccessPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "gw-only", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Allowlist",
				Direction: "Ingress",
				Scope:     ScopeGateway,
				CIDRs:     []string{"203.0.113.0/24"},
			},
		},
	}
	// Scope=Gateway does not emit a pod NetworkPolicy, but DOES apply to gateway client-IP ACLs.
	eg, ig := CompileWorkspaceNetworkPoliciesWithOptions("acme", "acme", gwOnly, WorkspaceCompileOptions{ProtectCloudMetadata: true})
	if eg != nil || ig != nil {
		t.Fatalf("Scope=Gateway should not emit pod NetworkPolicies, got eg=%v ig=%v", eg != nil, ig != nil)
	}
	cip, err := CompileGatewayClientIPPolicy(gwOnly, nil, nil)
	if err != nil || !slices.Equal(cip.AllowCIDRs, []string{"203.0.113.0/24"}) {
		t.Fatalf("expected gateway client IP allowlist, got (%+v, %v)", cip, err)
	}

	// Scope=All emits pod ingress NetworkPolicy preserving registered HTTPGateway data-plane peers.
	gwOnly[0].Spec.Scope = ScopeAll
	gwPeer := GatewayPeer{
		Namespace:   "envoy-gateway-system",
		PodSelector: map[string]string{"app.kubernetes.io/name": "envoy"},
	}
	_, ig = CompileWorkspaceNetworkPoliciesWithOptions("acme", "acme", gwOnly, WorkspaceCompileOptions{ProtectCloudMetadata: true}, gwPeer)
	if ig == nil {
		t.Fatal("expected ingress NetworkPolicy")
	}
	// 4 static baselines (intra-ws, kubeport-system, dedicated self, shared data-plane) + 1 registered gateway peer + 1 CIDR rule = 6.
	if len(ig.Spec.Ingress) != 6 {
		t.Fatalf("ingress rules = %d, want 6", len(ig.Spec.Ingress))
	}
	dpPeer := ig.Spec.Ingress[4].From[0]
	if dpPeer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "envoy-gateway-system" ||
		dpPeer.PodSelector.MatchLabels["app.kubernetes.io/name"] != "envoy" {
		t.Fatalf("expected registered gateway data-plane peer in baseline, got %+v", dpPeer)
	}
	var _ = networkingv1.NetworkPolicy{}
}

func TestCompileWorkspaceCiliumPoliciesFQDNAndPortDeny(t *testing.T) {
	policies := []gatewayv1alpha1.NetworkAccessPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "allow-hf", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Allowlist",
				Direction: "Egress",
				Domains:   []string{"pypi.org", "*.huggingface.co"},
				Ports:     []int32{443},
				Protocol:  "TCP",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "deny-ssh-out", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Blocklist",
				Direction: "Egress",
				CIDRs:     []string{"198.51.100.0/24"},
				Ports:     []int32{22},
				Protocol:  "TCP",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "allow-corp-in", Namespace: "acme"},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: "acme",
				Mode:      "Allowlist",
				Direction: "Ingress",
				CIDRs:     []string{"203.0.113.0/24"},
			},
		},
	}

	gwPeer := GatewayPeer{Namespace: "envoy-gateway-system", PodSelector: map[string]string{"gateway": "default"}}
	egCNP, igCNP := CompileWorkspaceCiliumPoliciesWithOptions("acme", "acme", policies, WorkspaceCompileOptions{ProtectCloudMetadata: true}, gwPeer)
	if egCNP == nil || igCNP == nil {
		t.Fatalf("expected both Cilium egress and ingress policies, got eg=%v ig=%v", egCNP != nil, igCNP != nil)
	}
	if egCNP.GroupVersionKind() != CiliumNetworkPolicyGVK {
		t.Fatalf("unexpected GVK: %v", egCNP.GroupVersionKind())
	}

	egRules, _, _ := unstructured.NestedSlice(egCNP.Object, "spec", "egress")
	// 2 baselines (intra-ws + DNS proxy) + 1 FQDN rule = 3.
	if len(egRules) != 3 {
		t.Fatalf("cilium egress rules = %d, want 3", len(egRules))
	}
	// Verify DNS proxy rule on CoreDNS baseline.
	dnsRule := egRules[1].(map[string]any)["toPorts"].([]any)[0].(map[string]any)
	if _, hasDNS := dnsRule["rules"]; !hasDNS {
		t.Fatalf("expected DNS proxy rules on port 53 when FQDN allowlist is active: %+v", dnsRule)
	}
	// Verify toFQDNs matchPattern and matchName.
	fqdns := egRules[2].(map[string]any)["toFQDNs"].([]any)
	if len(fqdns) != 2 || fqdns[0].(map[string]any)["matchPattern"] != "*.huggingface.co" || fqdns[1].(map[string]any)["matchName"] != "pypi.org" {
		t.Fatalf("unexpected toFQDNs: %+v", fqdns)
	}

	// Verify egressDeny carries cloud metadata guard + port-scoped blocklist (port 22).
	egDeny, _, _ := unstructured.NestedSlice(egCNP.Object, "spec", "egressDeny")
	if len(egDeny) != 2 {
		t.Fatalf("expected 2 egressDeny rules (metadata + port-scoped block), got %+v", egDeny)
	}
	metaCIDR := egDeny[0].(map[string]any)["toCIDRSet"].([]any)[0].(map[string]any)["cidr"]
	if metaCIDR != wellknown.CloudMetadataCIDR {
		t.Fatalf("expected metadata CIDR in egressDeny[0], got %v", metaCIDR)
	}
	portDeny := egDeny[1].(map[string]any)
	if _, hasPorts := portDeny["toPorts"]; !hasPorts {
		t.Fatalf("expected port-scoped egressDeny rule, got %+v", portDeny)
	}

	// Verify ingress CNP includes gateway data-plane peer (4 static baselines + 1 registered peer + 1 CIDR = 6).
	igRules, _, _ := unstructured.NestedSlice(igCNP.Object, "spec", "ingress")
	if len(igRules) != 6 {
		t.Fatalf("cilium ingress rules = %d, want 6", len(igRules))
	}
}

func TestWorkspaceNetworkModesAndGatewayPeersIsolation(t *testing.T) {
	// Default Workspace (AllowAll + IsolateCrossWorkspace=true) with zero NetworkAccessPolicy CRs
	// emits a Cilium egress baseline blocking cloud metadata + cross-workspace egress.
	wsA := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Team A",
		},
	}
	optsA := WorkspaceNetworkOptions(wsA)
	egBase, igBase := CompileWorkspaceCiliumPoliciesWithOptions("team-a", "team-a", nil, optsA)
	if egBase == nil || igBase != nil {
		t.Fatalf("expected default Cilium egress baseline only, got eg=%v ig=%v", egBase != nil, igBase != nil)
	}
	egDeny, _, _ := unstructured.NestedSlice(egBase.Object, "spec", "egressDeny")
	if len(egDeny) != 2 {
		t.Fatalf("expected 2 egressDeny rules (metadata + cross-workspace), got %+v", egDeny)
	}

	// Air-gapped DenyAll egress mode yields intra-workspace + CoreDNS only on both K8s and Cilium.
	wsAir := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "airgap"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			Network: &workspacev1alpha1.WorkspaceNetworkSpec{
				EgressMode:        "DenyAll",
				GatewayAccessMode: gatewayv1alpha1.TenancyModeDedicated,
				IngressAllowCIDRs: []string{"198.51.100.0/24"},
			},
		},
	}
	optsAir := WorkspaceNetworkOptions(wsAir)
	if !optsAir.DenyAllEgress || !optsAir.DedicatedGatewayOnly {
		t.Fatalf("unexpected airgap options: %+v", optsAir)
	}
	egAirNP, _ := CompileWorkspaceNetworkPoliciesWithOptions("airgap", "airgap", MergeWorkspacePolicies(wsAir, nil), optsAir)
	if egAirNP == nil || len(egAirNP.Spec.Egress) != 2 {
		t.Fatalf("airgap egress NetworkPolicy should allow intra-ws + CoreDNS only, got %+v", egAirNP)
	}
	cip, err := CompileWorkspaceClientIPPolicy(wsAir, nil, nil, nil)
	if err != nil || !slices.Equal(cip.AllowCIDRs, []string{"198.51.100.0/24"}) {
		t.Fatalf("expected workspace ingress allowlist projected, got (%+v, %v)", cip, err)
	}

	// GatewayPeersForWorkspace isolates Dedicated gateways strictly to their owning workspace
	// and drops Shared gateways when gatewayAccessMode == Dedicated.
	httpGWs := []gatewayv1alpha1.HTTPGateway{
		{ObjectMeta: metav1.ObjectMeta{Name: "shared"}, Spec: gatewayv1alpha1.HTTPGatewaySpec{GatewayClassName: "eg", DataPlaneNamespace: "envoy-gateway-system"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "ded-a"}, Spec: gatewayv1alpha1.HTTPGatewaySpec{TenancyMode: gatewayv1alpha1.TenancyModeDedicated, Workspace: "team-a", GatewayClassName: "eg"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "ded-b"}, Spec: gatewayv1alpha1.HTTPGatewaySpec{TenancyMode: gatewayv1alpha1.TenancyModeDedicated, Workspace: "team-b", GatewayClassName: "eg"}},
	}
	sshGWs := []gatewayv1alpha1.SSHGateway{
		{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: gatewayv1alpha1.SSHGatewaySpec{Host: "ssh.shared.example.com"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "air-ssh"}, Spec: gatewayv1alpha1.SSHGatewaySpec{TenancyMode: gatewayv1alpha1.TenancyModeDedicated, Workspace: "airgap", Host: "ssh.air.example.com"}},
	}
	peersA := GatewayPeersForWorkspace(wsA, httpGWs, sshGWs)
	for _, p := range peersA {
		if p.Namespace == "team-b" || p.Namespace == "airgap" {
			t.Fatalf("team-a must never allow another tenant's dedicated gateway peer: %+v", peersA)
		}
	}
	peersAir := GatewayPeersForWorkspace(wsAir, httpGWs, sshGWs)
	if len(peersAir) != 1 || peersAir[0].Namespace != "airgap" {
		t.Fatalf("Dedicated-only workspace airgap must allow ONLY its own dedicated gateway peer, got %+v", peersAir)
	}
}

func TestCompileGatewayClientIPPolicyFailsClosedOnDisjointAndCoveredAllowlists(t *testing.T) {
	wsPol := []gatewayv1alpha1.NetworkAccessPolicy{{
		ObjectMeta: metav1.ObjectMeta{Name: "office", Namespace: "acme"},
		Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
			Workspace: "acme",
			Mode:      "Allowlist",
			Direction: "Ingress",
			CIDRs:     []string{"203.0.113.0/24"},
		},
	}}

	// Disjoint allowlists must fail closed rather than opening 0.0.0.0/0.
	cip, err := CompileGatewayClientIPPolicy(wsPol, []string{"198.51.100.0/24"}, nil)
	if err != nil {
		t.Fatalf("CompileGatewayClientIPPolicy disjoint: %v", err)
	}
	if !cip.DenyAll || len(cip.AllowCIDRs) != 0 || !slices.Equal(cip.DenyCIDRs, []string{"0.0.0.0/0", "::/0"}) {
		t.Fatalf("expected fail-closed DenyAll for disjoint allowlists, got %+v", cip)
	}

	// Route allowlist completely covered by route/workspace denylist must fail closed.
	cipCovered, err := CompileGatewayClientIPPolicy(nil, []string{"198.51.100.0/24"}, []string{"198.51.100.0/23"})
	if err != nil {
		t.Fatalf("CompileGatewayClientIPPolicy covered: %v", err)
	}
	if !cipCovered.DenyAll || len(cipCovered.AllowCIDRs) != 0 || !slices.Equal(cipCovered.DenyCIDRs, []string{"0.0.0.0/0", "::/0"}) {
		t.Fatalf("expected fail-closed DenyAll for deny-covered allowlist, got %+v", cipCovered)
	}
}
