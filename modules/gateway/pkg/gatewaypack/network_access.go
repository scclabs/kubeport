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
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

const (
	// WorkspaceEgressNetworkPolicyName is the single compiled egress NetworkPolicy
	// materialized per workspace namespace from all active NetworkAccessPolicy CRs.
	WorkspaceEgressNetworkPolicyName = "kp-ws-netacl-egress"
	// WorkspaceIngressNetworkPolicyName is the single compiled ingress NetworkPolicy
	// materialized per workspace namespace from all active NetworkAccessPolicy CRs.
	WorkspaceIngressNetworkPolicyName = "kp-ws-netacl-ingress"
	// LabelManagedByNetACL marks NetworkPolicy objects owned by the workspace
	// network access allowlist/blocklist reconciler.
	LabelManagedByNetACL = "gateway.scclabs.dev/network-access-policy"
	// PhaseDisabled is reported when spec.disabled is true.
	PhaseDisabled = "Disabled"
)

var domainLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// NormalizedPolicy holds validated, canonicalized fields of one NetworkAccessPolicy.
type NormalizedPolicy struct {
	Mode      string
	Direction string
	Protocol  string
	CIDRs     []netip.Prefix
	Domains   []string
	Ports     []int32
}

// NormalizeCIDR parses a single IP address or CIDR block and returns its
// canonical masked prefix (plain IPv4 -> /32, plain IPv6 -> /128).
func NormalizeCIDR(raw string) (netip.Prefix, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Prefix{}, fmt.Errorf("empty CIDR entry")
	}
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("invalid CIDR %q: %w", raw, err)
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("invalid IP address %q: %w", raw, err)
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()).Masked(), nil
}

// ValidateDomain validates and normalizes a domain name or single leading
// wildcard pattern (e.g. "*.huggingface.co").
func ValidateDomain(raw string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" {
		return "", fmt.Errorf("empty domain entry")
	}
	if len(d) > 253 {
		return "", fmt.Errorf("domain %q exceeds 253 characters", raw)
	}
	if strings.Contains(d, "://") || strings.ContainsAny(d, "/: \t\r\n") {
		return "", fmt.Errorf("domain %q must be a hostname or *.wildcard without scheme, path, port, or spaces", raw)
	}
	if strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") {
		return "", fmt.Errorf("domain %q must not start or end with '.'", raw)
	}
	host := strings.TrimPrefix(d, "*.")
	if host == "" || strings.Contains(host, "*") {
		return "", fmt.Errorf("domain %q has invalid wildcard syntax", raw)
	}
	labels := strings.Split(host, ".")
	for _, lbl := range labels {
		if !domainLabelRe.MatchString(lbl) {
			return "", fmt.Errorf("domain %q contains invalid label %q", raw, lbl)
		}
	}
	return d, nil
}

// ValidateNetworkAccessPolicy validates spec fields and returns normalized lists.
func ValidateNetworkAccessPolicy(p *gatewayv1alpha1.NetworkAccessPolicy) (*NormalizedPolicy, error) {
	if p == nil {
		return nil, fmt.Errorf("policy is nil")
	}
	ws := strings.TrimSpace(p.Spec.Workspace)
	if ws == "" {
		return nil, fmt.Errorf("spec.workspace is required")
	}
	wsNS := wellknown.WorkspaceNamespace(ws)
	if p.Namespace != "" && p.Namespace != wsNS {
		return nil, fmt.Errorf("spec.workspace %q does not match namespace %q", p.Spec.Workspace, p.Namespace)
	}

	mode := p.Spec.Mode
	switch mode {
	case "Allowlist", "Blocklist":
	default:
		return nil, fmt.Errorf("spec.mode %q must be Allowlist or Blocklist", p.Spec.Mode)
	}

	dir := p.Spec.Direction
	if dir == "" {
		dir = "Egress"
	}
	switch dir {
	case "Egress", "Ingress", "Both":
	default:
		return nil, fmt.Errorf("spec.direction %q must be Egress, Ingress, or Both", p.Spec.Direction)
	}

	proto := p.Spec.Protocol
	if proto == "" {
		proto = "TCP"
	}
	switch proto {
	case "TCP", "UDP", "All":
	default:
		return nil, fmt.Errorf("spec.protocol %q must be TCP, UDP, or All", p.Spec.Protocol)
	}

	if mode == "Blocklist" && len(p.Spec.Ports) > 0 {
		return nil, fmt.Errorf("spec.ports is only supported in Allowlist mode (Kubernetes NetworkPolicy IPBlock.Except blocks all ports for blocked CIDRs)")
	}

	portSeen := make(map[int32]bool, len(p.Spec.Ports))
	ports := make([]int32, 0, len(p.Spec.Ports))
	for _, port := range p.Spec.Ports {
		if port < 1 || port > 65535 {
			return nil, fmt.Errorf("port %d out of valid range 1-65535", port)
		}
		if !portSeen[port] {
			portSeen[port] = true
			ports = append(ports, port)
		}
	}
	slices.Sort(ports)

	cidrSeen := make(map[string]bool, len(p.Spec.CIDRs))
	cidrs := make([]netip.Prefix, 0, len(p.Spec.CIDRs))
	for _, raw := range p.Spec.CIDRs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		pfx, err := NormalizeCIDR(raw)
		if err != nil {
			return nil, err
		}
		key := pfx.String()
		if !cidrSeen[key] {
			cidrSeen[key] = true
			cidrs = append(cidrs, pfx)
		}
	}
	sortPrefixes(cidrs)

	domSeen := make(map[string]bool, len(p.Spec.Domains))
	domains := make([]string, 0, len(p.Spec.Domains))
	for _, raw := range p.Spec.Domains {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		d, err := ValidateDomain(raw)
		if err != nil {
			return nil, err
		}
		if !domSeen[d] {
			domSeen[d] = true
			domains = append(domains, d)
		}
	}
	sort.Strings(domains)

	if len(cidrs)+len(domains) == 0 {
		return nil, fmt.Errorf("at least one CIDR or domain entry is required")
	}

	return &NormalizedPolicy{
		Mode:      mode,
		Direction: dir,
		Protocol:  proto,
		CIDRs:     cidrs,
		Domains:   domains,
		Ports:     ports,
	}, nil
}

type activeRule struct {
	name string
	norm *NormalizedPolicy
}

// CompileWorkspaceNetworkPolicies compiles all valid, enabled NetworkAccessPolicy
// objects in a workspace into up to two deterministic Kubernetes NetworkPolicy
// objects (egress and ingress) with deny-overrides-allow semantics.
//
// Aggregating all workspace rules into a single policy per direction avoids
// Kubernetes's additive-union pitfall where a separate allowlist NetworkPolicy
// would defeat a blocklist NetworkPolicy.
func CompileWorkspaceNetworkPolicies(workspace, namespace string, policies []gatewayv1alpha1.NetworkAccessPolicy) (egressNP, ingressNP *networkingv1.NetworkPolicy) {
	if namespace == "" && workspace != "" {
		namespace = wellknown.WorkspaceNamespace(workspace)
	}
	if workspace == "" {
		workspace = namespace
	}

	ordered := make([]gatewayv1alpha1.NetworkAccessPolicy, len(policies))
	copy(ordered, policies)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Namespace != ordered[j].Namespace {
			return ordered[i].Namespace < ordered[j].Namespace
		}
		return ordered[i].Name < ordered[j].Name
	})

	var active []activeRule
	for i := range ordered {
		p := &ordered[i]
		if p.DeletionTimestamp != nil || p.Spec.Disabled {
			continue
		}
		norm, err := ValidateNetworkAccessPolicy(p)
		if err != nil || len(norm.CIDRs) == 0 {
			continue
		}
		active = append(active, activeRule{name: p.Name, norm: norm})
	}

	egressRules := compileDirectionRules(active, "Egress")
	if egressRules != nil {
		egressNP = buildEgressNetworkPolicy(workspace, namespace, egressRules)
	}

	ingressRules := compileDirectionRules(active, "Ingress")
	if ingressRules != nil {
		ingressNP = buildIngressNetworkPolicy(workspace, namespace, ingressRules)
	}

	return egressNP, ingressNP
}

type compiledRule struct {
	peers []networkingv1.NetworkPolicyPeer
	ports []networkingv1.NetworkPolicyPort
}

func compileDirectionRules(active []activeRule, dir string) []compiledRule {
	var allowRules []activeRule
	var blockedV4, blockedV6 []netip.Prefix

	for _, r := range active {
		if r.norm.Direction != dir && r.norm.Direction != "Both" {
			continue
		}
		if r.norm.Mode == "Allowlist" {
			allowRules = append(allowRules, r)
			continue
		}
		for _, p := range r.norm.CIDRs {
			if p.Addr().Is6() {
				blockedV6 = append(blockedV6, p)
			} else {
				blockedV4 = append(blockedV4, p)
			}
		}
	}

	if len(allowRules) == 0 && len(blockedV4) == 0 && len(blockedV6) == 0 {
		return nil
	}

	blockedV4 = collapsePrefixes(blockedV4)
	blockedV6 = collapsePrefixes(blockedV6)

	if len(allowRules) == 0 {
		var peers []networkingv1.NetworkPolicyPeer
		if !hasDefaultRoute(blockedV4) {
			peers = append(peers, networkingv1.NetworkPolicyPeer{
				IPBlock: &networkingv1.IPBlock{
					CIDR:   "0.0.0.0/0",
					Except: prefixStrings(blockedV4),
				},
			})
		}
		if !hasDefaultRoute(blockedV6) {
			peers = append(peers, networkingv1.NetworkPolicyPeer{
				IPBlock: &networkingv1.IPBlock{
					CIDR:   "::/0",
					Except: prefixStrings(blockedV6),
				},
			})
		}
		if len(peers) == 0 {
			return []compiledRule{}
		}
		return []compiledRule{{peers: peers}}
	}

	out := make([]compiledRule, 0, len(allowRules))
	for _, ar := range allowRules {
		collapsed := collapsePrefixes(ar.norm.CIDRs)
		peers := subtractBlocked(collapsed, blockedV4, blockedV6)
		if len(peers) == 0 {
			continue
		}
		out = append(out, compiledRule{
			peers: peers,
			ports: buildNetpolPorts(ar.norm.Ports, ar.norm.Protocol),
		})
	}
	return out
}

func subtractBlocked(allowed, blockedV4, blockedV6 []netip.Prefix) []networkingv1.NetworkPolicyPeer {
	peers := make([]networkingv1.NetworkPolicyPeer, 0, len(allowed))
	for _, a := range allowed {
		blocked := blockedV4
		if a.Addr().Is6() {
			blocked = blockedV6
		}
		if isCoveredByAny(a, blocked) {
			continue
		}
		var except []string
		for _, b := range blocked {
			if b.Bits() > a.Bits() && a.Contains(b.Addr()) {
				except = append(except, b.String())
			}
		}
		peers = append(peers, networkingv1.NetworkPolicyPeer{
			IPBlock: &networkingv1.IPBlock{
				CIDR:   a.String(),
				Except: except,
			},
		})
	}
	return peers
}

func isCoveredByAny(p netip.Prefix, set []netip.Prefix) bool {
	for _, q := range set {
		if q.Bits() <= p.Bits() && q.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

func hasDefaultRoute(set []netip.Prefix) bool {
	for _, p := range set {
		if p.Bits() == 0 {
			return true
		}
	}
	return false
}

func collapsePrefixes(in []netip.Prefix) []netip.Prefix {
	if len(in) == 0 {
		return nil
	}
	sorted := make([]netip.Prefix, len(in))
	copy(sorted, in)
	sortPrefixes(sorted)
	out := make([]netip.Prefix, 0, len(sorted))
	for _, p := range sorted {
		if isCoveredByAny(p, out) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func sortPrefixes(pfxs []netip.Prefix) {
	sort.Slice(pfxs, func(i, j int) bool {
		a, b := pfxs[i], pfxs[j]
		if a.Addr().Is6() != b.Addr().Is6() {
			return !a.Addr().Is6()
		}
		if a.Bits() != b.Bits() {
			return a.Bits() < b.Bits()
		}
		if cmp := a.Addr().Compare(b.Addr()); cmp != 0 {
			return cmp < 0
		}
		return a.String() < b.String()
	})
}

func prefixStrings(pfxs []netip.Prefix) []string {
	if len(pfxs) == 0 {
		return nil
	}
	out := make([]string, len(pfxs))
	for i, p := range pfxs {
		out[i] = p.String()
	}
	return out
}

func buildNetpolPorts(ports []int32, proto string) []networkingv1.NetworkPolicyPort {
	if len(ports) == 0 {
		return nil
	}
	out := make([]networkingv1.NetworkPolicyPort, 0, len(ports)*2)
	for _, port := range ports {
		pVal := intstr.FromInt32(port)
		switch proto {
		case "UDP":
			out = append(out, networkingv1.NetworkPolicyPort{Protocol: netpolPtr(corev1.ProtocolUDP), Port: &pVal})
		case "All":
			out = append(out,
				networkingv1.NetworkPolicyPort{Protocol: netpolPtr(corev1.ProtocolTCP), Port: &pVal},
				networkingv1.NetworkPolicyPort{Protocol: netpolPtr(corev1.ProtocolUDP), Port: &pVal},
			)
		default:
			out = append(out, networkingv1.NetworkPolicyPort{Protocol: netpolPtr(corev1.ProtocolTCP), Port: &pVal})
		}
	}
	return out
}

func netaclLabels(workspace string) map[string]string {
	return map[string]string{
		wellknown.LabelWorkspace:       workspace,
		"app.kubernetes.io/managed-by": "kubeport",
		"app.kubernetes.io/part-of":    "kubeport",
		LabelManagedByNetACL:           "true",
	}
}

func buildEgressNetworkPolicy(workspace, namespace string, compiled []compiledRule) *networkingv1.NetworkPolicy {
	rules := []networkingv1.NetworkPolicyEgressRule{
		// Baseline: preserve intra-workspace pod-to-pod traffic (e.g. distributed training).
		{
			To: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{}}},
		},
		// Baseline: preserve cluster CoreDNS resolution.
		{
			To: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: netpolPtr(corev1.ProtocolUDP), Port: netpolPtr(intstr.FromInt32(53))},
				{Protocol: netpolPtr(corev1.ProtocolTCP), Port: netpolPtr(intstr.FromInt32(53))},
			},
		},
	}
	for _, r := range compiled {
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{
			To:    r.peers,
			Ports: r.ports,
		})
	}
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      WorkspaceEgressNetworkPolicyName,
			Namespace: namespace,
			Labels:    netaclLabels(workspace),
		},
		Spec: networkingv1.NetworkPolicySpec{
			// Exclude sandbox pods so a workspace blocklist never relaxes SandboxPool isolation.
			PodSelector: metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{{
					Key:      wellknown.LabelWorkloadKind,
					Operator: metav1.LabelSelectorOpNotIn,
					Values:   []string{wellknown.WorkloadSandbox},
				}},
			},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress:      rules,
		},
	}
}

func buildIngressNetworkPolicy(workspace, namespace string, compiled []compiledRule) *networkingv1.NetworkPolicy {
	rules := []networkingv1.NetworkPolicyIngressRule{
		// Baseline: preserve intra-workspace pod-to-pod traffic.
		{
			From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{}}},
		},
		// Baseline: preserve control-plane / SSH gateway traffic from kubeport-system.
		{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": wellknown.SystemNamespace}},
			}},
		},
	}
	for _, r := range compiled {
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			From:  r.peers,
			Ports: r.ports,
		})
	}
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      WorkspaceIngressNetworkPolicyName,
			Namespace: namespace,
			Labels:    netaclLabels(workspace),
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:     rules,
		},
	}
}

func netpolPtr[T any](v T) *T { return &v }
