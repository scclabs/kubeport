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
	"maps"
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
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

const (
	// WorkspaceEgressNetworkPolicyName is the single compiled egress policy
	// materialized per workspace namespace from all active NetworkAccessPolicy CRs.
	WorkspaceEgressNetworkPolicyName = "kp-ws-netacl-egress"
	// WorkspaceIngressNetworkPolicyName is the single compiled ingress policy
	// materialized per workspace namespace from all active NetworkAccessPolicy CRs.
	WorkspaceIngressNetworkPolicyName = "kp-ws-netacl-ingress"
	// LabelManagedByNetACL marks NetworkPolicy / CiliumNetworkPolicy objects
	// owned by the workspace network access allowlist/blocklist reconciler.
	LabelManagedByNetACL = "gateway.scclabs.dev/network-access-policy"
	// PhaseDisabled is reported when spec.disabled is true.
	PhaseDisabled = "Disabled"

	// ScopeAll enforces Ingress policies on both pod CNI policies and SSH/HTTP gateways.
	ScopeAll = "All"
	// ScopePod enforces Ingress policies on pod CNI policies only.
	ScopePod = "Pod"
	// ScopeGateway enforces Ingress policies on SSH/HTTP gateway client-IP ACLs only.
	ScopeGateway = "Gateway"

	// EngineCilium indicates enforcement via cilium.io/v2 CiliumNetworkPolicy.
	EngineCilium = "Cilium"
	// EngineNetworkPolicy indicates enforcement via standard networking.k8s.io/v1 NetworkPolicy.
	EngineNetworkPolicy = "NetworkPolicy"
)

var (
	domainLabelRe     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	cloudMetadataPref = netip.MustParsePrefix(wellknown.CloudMetadataCIDR)
)

// GatewayPeer identifies a trusted cluster gateway data-plane pod set so
// workspace ingress NetworkPolicies never sever legitimate gateway traffic.
type GatewayPeer struct {
	Namespace   string
	PodSelector map[string]string
}

// NormalizedPolicy holds validated, canonicalized fields of one NetworkAccessPolicy.
type NormalizedPolicy struct {
	Mode      string
	Direction string
	Scope     string
	Protocol  string
	CIDRs     []netip.Prefix
	Domains   []string
	Ports     []int32
}

// ClientIPPolicy holds the compiled client-IP allowlist and blocklist rules
// enforced at the edge by HTTPGateway (Gateway API) and SSHGateway.
type ClientIPPolicy struct {
	DenyAll    bool     `json:"denyAll,omitempty"`
	AllowCIDRs []string `json:"allowCIDRs,omitempty"`
	DenyCIDRs  []string `json:"denyCIDRs,omitempty"`
}

// HasRestriction reports whether any client-IP allowlist or blocklist applies.
func (c *ClientIPPolicy) HasRestriction() bool {
	return c != nil && (c.DenyAll || len(c.AllowCIDRs) > 0 || len(c.DenyCIDRs) > 0)
}

// WorkspaceCompileOptions controls baseline isolation and default egress posture
// derived from Workspace.spec.network.
type WorkspaceCompileOptions struct {
	// DenyAllEgress denies all external egress (intra-workspace + CoreDNS only).
	DenyAllEgress bool
	// IsolateCrossWorkspace explicitly denies egress to other KubePort workspace namespaces.
	IsolateCrossWorkspace bool
	// ProtectCloudMetadata blocks 169.254.169.254/32 egress unless explicitly allowed.
	ProtectCloudMetadata bool
	// DedicatedGatewayOnly restricts ingress gateway baselines to dedicated gateways bound to this workspace.
	DedicatedGatewayOnly bool
}

// WorkspaceNetworkOptions derives compilation options from Workspace.spec.network.
// When ws is nil, defaults to AllowAll egress, cross-workspace isolation enabled,
// cloud metadata protection enabled, and shared+dedicated gateway access.
func WorkspaceNetworkOptions(ws *workspacev1alpha1.Workspace) WorkspaceCompileOptions {
	opts := WorkspaceCompileOptions{
		IsolateCrossWorkspace: true,
		ProtectCloudMetadata:  true,
	}
	if ws == nil || ws.Spec.Network == nil {
		return opts
	}
	net := ws.Spec.Network
	if net.IsolateCrossWorkspace != nil {
		opts.IsolateCrossWorkspace = *net.IsolateCrossWorkspace
	}
	if net.GatewayAccessMode == gatewayv1alpha1.TenancyModeDedicated {
		opts.DedicatedGatewayOnly = true
	}
	switch net.EgressMode {
	case "DenyAll":
		opts.DenyAllEgress = true
	case "Allowlist":
		if len(net.EgressAllowCIDRs) == 0 && len(net.EgressAllowDomains) == 0 {
			opts.DenyAllEgress = true
		}
	}
	return opts
}

// SynthesizeWorkspaceNetworkPolicies converts Workspace.spec.network into canonical
// NetworkAccessPolicy rules that merge cleanly with explicit NetworkAccessPolicy CRs.
func SynthesizeWorkspaceNetworkPolicies(ws *workspacev1alpha1.Workspace) ([]gatewayv1alpha1.NetworkAccessPolicy, error) {
	if ws == nil || ws.Spec.Network == nil {
		return nil, nil
	}
	net := ws.Spec.Network
	switch net.EgressMode {
	case "", "AllowAll", "Allowlist", "Blocklist", "DenyAll":
	default:
		return nil, fmt.Errorf("spec.network.egressMode %q must be AllowAll, Allowlist, Blocklist, or DenyAll", net.EgressMode)
	}
	switch net.GatewayAccessMode {
	case "", gatewayv1alpha1.TenancyModeShared, gatewayv1alpha1.TenancyModeDedicated:
	default:
		return nil, fmt.Errorf("spec.network.gatewayAccessMode %q must be Shared or Dedicated", net.GatewayAccessMode)
	}

	wsNS := wellknown.WorkspaceNamespace(ws.Name)
	var out []gatewayv1alpha1.NetworkAccessPolicy

	if net.EgressMode == "Allowlist" && (len(net.EgressAllowCIDRs) > 0 || len(net.EgressAllowDomains) > 0) {
		p := gatewayv1alpha1.NetworkAccessPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "__ws-egress-allow", Namespace: wsNS},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: ws.Name,
				Mode:      "Allowlist",
				Direction: "Egress",
				CIDRs:     net.EgressAllowCIDRs,
				Domains:   net.EgressAllowDomains,
			},
		}
		if _, err := ValidateNetworkAccessPolicy(&p); err != nil {
			return nil, fmt.Errorf("spec.network.egressAllow: %w", err)
		}
		out = append(out, p)
	}
	if net.EgressMode != "DenyAll" && len(net.EgressDenyCIDRs) > 0 {
		p := gatewayv1alpha1.NetworkAccessPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "__ws-egress-deny", Namespace: wsNS},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: ws.Name,
				Mode:      "Blocklist",
				Direction: "Egress",
				CIDRs:     net.EgressDenyCIDRs,
			},
		}
		if _, err := ValidateNetworkAccessPolicy(&p); err != nil {
			return nil, fmt.Errorf("spec.network.egressDenyCIDRs: %w", err)
		}
		out = append(out, p)
	}
	if len(net.IngressAllowCIDRs) > 0 {
		p := gatewayv1alpha1.NetworkAccessPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "__ws-ingress-allow", Namespace: wsNS},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: ws.Name,
				Mode:      "Allowlist",
				Direction: "Ingress",
				Scope:     ScopeGateway,
				CIDRs:     net.IngressAllowCIDRs,
			},
		}
		if _, err := ValidateNetworkAccessPolicy(&p); err != nil {
			return nil, fmt.Errorf("spec.network.ingressAllowCIDRs: %w", err)
		}
		out = append(out, p)
	}
	if len(net.IngressDenyCIDRs) > 0 {
		p := gatewayv1alpha1.NetworkAccessPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "__ws-ingress-deny", Namespace: wsNS},
			Spec: gatewayv1alpha1.NetworkAccessPolicySpec{
				Workspace: ws.Name,
				Mode:      "Blocklist",
				Direction: "Ingress",
				Scope:     ScopeGateway,
				CIDRs:     net.IngressDenyCIDRs,
			},
		}
		if _, err := ValidateNetworkAccessPolicy(&p); err != nil {
			return nil, fmt.Errorf("spec.network.ingressDenyCIDRs: %w", err)
		}
		out = append(out, p)
	}
	return out, nil
}

// MergeWorkspacePolicies prepends synthesized Workspace.spec.network rules ahead
// of explicit NetworkAccessPolicy CRs (ignoring invalid workspace network specs).
func MergeWorkspacePolicies(ws *workspacev1alpha1.Workspace, policies []gatewayv1alpha1.NetworkAccessPolicy) []gatewayv1alpha1.NetworkAccessPolicy {
	synth, err := SynthesizeWorkspaceNetworkPolicies(ws)
	if err != nil || len(synth) == 0 {
		return policies
	}
	merged := make([]gatewayv1alpha1.NetworkAccessPolicy, 0, len(synth)+len(policies))
	merged = append(merged, synth...)
	merged = append(merged, policies...)
	return merged
}

// DefaultGatewayPeers extracts deduplicated, sorted GatewayPeer entries from
// active cluster-shared HTTPGateway and SSHGateway objects (Dedicated gateways
// are excluded when no workspace context is supplied).
func DefaultGatewayPeers(httpGateways []gatewayv1alpha1.HTTPGateway, sshGateways []gatewayv1alpha1.SSHGateway) []GatewayPeer {
	return GatewayPeersForWorkspace(nil, httpGateways, sshGateways)
}

// GatewayPeersForWorkspace extracts the exact GatewayPeer set authorized to reach
// a workspace's pods:
//   - Dedicated gateways are included ONLY for their single owning workspace.
//   - Shared gateways are included ONLY when workspace gatewayAccessMode != Dedicated
//     and (for HTTPGateway) allowedWorkspaces permits the workspace.
func GatewayPeersForWorkspace(
	ws *workspacev1alpha1.Workspace,
	httpGateways []gatewayv1alpha1.HTTPGateway,
	sshGateways []gatewayv1alpha1.SSHGateway,
) []GatewayPeer {
	wsName := ""
	dedicatedOnly := false
	if ws != nil {
		wsName = ws.Name
		if ws.Spec.Network != nil && ws.Spec.Network.GatewayAccessMode == gatewayv1alpha1.TenancyModeDedicated {
			dedicatedOnly = true
		}
	}

	var raw []GatewayPeer
	for i := range httpGateways {
		gw := &httpGateways[i]
		if !gw.DeletionTimestamp.IsZero() {
			continue
		}
		if gw.Spec.TenancyMode == gatewayv1alpha1.TenancyModeDedicated {
			if wsName != "" && strings.TrimSpace(gw.Spec.Workspace) == wsName {
				raw = append(raw, HTTPGatewayDataPlanePeer(gw))
			}
			continue
		}
		if dedicatedOnly {
			continue
		}
		if wsName != "" && len(gw.Spec.AllowedWorkspaces) > 0 && !slices.Contains(gw.Spec.AllowedWorkspaces, wsName) {
			continue
		}
		raw = append(raw, HTTPGatewayDataPlanePeer(gw))
	}
	for i := range sshGateways {
		gw := &sshGateways[i]
		if !gw.DeletionTimestamp.IsZero() {
			continue
		}
		if gw.Spec.TenancyMode == gatewayv1alpha1.TenancyModeDedicated {
			if wsName != "" && strings.TrimSpace(gw.Spec.Workspace) == wsName {
				raw = append(raw, SSHGatewayPeer(gw))
			}
			continue
		}
		if dedicatedOnly {
			continue
		}
		raw = append(raw, SSHGatewayPeer(gw))
	}
	return dedupeGatewayPeers(raw)
}

func dedupeGatewayPeers(in []GatewayPeer) []GatewayPeer {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]GatewayPeer, 0, len(in))
	for _, p := range in {
		ns := strings.TrimSpace(p.Namespace)
		if ns == "" {
			continue
		}
		key := peerCanonicalKey(ns, p.PodSelector)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, GatewayPeer{
			Namespace:   ns,
			PodSelector: maps.Clone(p.PodSelector),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return peerCanonicalKey(out[i].Namespace, out[i].PodSelector) < peerCanonicalKey(out[j].Namespace, out[j].PodSelector)
	})
	return out
}

func peerCanonicalKey(ns string, sel map[string]string) string {
	if len(sel) == 0 {
		return ns + "|"
	}
	keys := make([]string, 0, len(sel))
	for k := range sel {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(ns)
	b.WriteByte('|')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(sel[k])
	}
	return b.String()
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

// NormalizeCIDRList parses, deduplicates, and sorts a list of IP/CIDR entries.
func NormalizeCIDRList(in []string) ([]netip.Prefix, error) {
	seen := make(map[string]bool, len(in))
	out := make([]netip.Prefix, 0, len(in))
	for _, raw := range in {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		pfx, err := NormalizeCIDR(raw)
		if err != nil {
			return nil, err
		}
		key := pfx.String()
		if !seen[key] {
			seen[key] = true
			out = append(out, pfx)
		}
	}
	sortPrefixes(out)
	return out, nil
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

// HasPortScopedBlocklist reports whether a policy declares port-scoped Blocklist rules,
// which are enforced natively by Cilium egressDeny/ingressDeny but cannot be represented
// per-port in standard Kubernetes NetworkPolicy IPBlock.Except.
func HasPortScopedBlocklist(norm *NormalizedPolicy) bool {
	return norm != nil && norm.Mode == "Blocklist" && len(norm.Ports) > 0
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

	scope := p.Spec.Scope
	if scope == "" {
		scope = ScopeAll
	}
	switch scope {
	case ScopeAll, ScopePod, ScopeGateway:
	default:
		return nil, fmt.Errorf("spec.scope %q must be All, Pod, or Gateway", p.Spec.Scope)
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

	cidrs, err := NormalizeCIDRList(p.Spec.CIDRs)
	if err != nil {
		return nil, err
	}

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
		Scope:     scope,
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

func collectActiveRules(policies []gatewayv1alpha1.NetworkAccessPolicy) []activeRule {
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
		if err != nil {
			continue
		}
		active = append(active, activeRule{name: p.Name, norm: norm})
	}
	return active
}

func appliesToPodDirection(norm *NormalizedPolicy, dir string) bool {
	if norm.Direction != dir && norm.Direction != "Both" {
		return false
	}
	if dir == "Ingress" && norm.Scope == ScopeGateway {
		return false
	}
	return true
}

func appliesToGatewayIngress(norm *NormalizedPolicy) bool {
	if norm.Direction != "Ingress" && norm.Direction != "Both" {
		return false
	}
	return norm.Scope != ScopePod
}

// CompileGatewayClientIPPolicy merges workspace-level Ingress NetworkAccessPolicies
// (Scope All or Gateway) with optional route-level AllowedCIDRs and DeniedCIDRs.
//
// Semantics:
//   - Deny always overrides Allow.
//   - If both workspace and route declare an Allowlist, their CIDR intersection is used
//     so a route can narrow, never widen, workspace ingress allowlists.
func CompileGatewayClientIPPolicy(policies []gatewayv1alpha1.NetworkAccessPolicy, routeAllow, routeDeny []string) (*ClientIPPolicy, error) {
	rtAllow, err := NormalizeCIDRList(routeAllow)
	if err != nil {
		return nil, fmt.Errorf("allowedCIDRs: %w", err)
	}
	rtDeny, err := NormalizeCIDRList(routeDeny)
	if err != nil {
		return nil, fmt.Errorf("deniedCIDRs: %w", err)
	}

	var wsAllow, wsDeny []netip.Prefix
	for _, r := range collectActiveRules(policies) {
		if !appliesToGatewayIngress(r.norm) || len(r.norm.CIDRs) == 0 {
			continue
		}
		if r.norm.Mode == "Allowlist" {
			wsAllow = append(wsAllow, r.norm.CIDRs...)
		} else {
			wsDeny = append(wsDeny, r.norm.CIDRs...)
		}
	}

	wsAllow = collapsePrefixes(wsAllow)
	rtAllow = collapsePrefixes(rtAllow)

	var effectiveAllow []netip.Prefix
	switch {
	case len(wsAllow) > 0 && len(rtAllow) > 0:
		effectiveAllow = intersectPrefixes(wsAllow, rtAllow)
	case len(wsAllow) > 0:
		effectiveAllow = wsAllow
	case len(rtAllow) > 0:
		effectiveAllow = rtAllow
	}

	effectiveDeny := collapsePrefixes(append(wsDeny, rtDeny...))
	if len(effectiveAllow) > 0 && len(effectiveDeny) > 0 {
		// Drop allow entries completely covered by deny entries; keep narrower deny entries
		// in DenyCIDRs so gateways enforce deny-before-allow cleanly.
		filteredAllow := make([]netip.Prefix, 0, len(effectiveAllow))
		for _, a := range effectiveAllow {
			if !isCoveredByAny(a, effectiveDeny) {
				filteredAllow = append(filteredAllow, a)
			}
		}
		effectiveAllow = filteredAllow
	}

	// Fail closed when allowlists existed (workspace and/or route) but their
	// intersection or subtraction against deny rules leaves no allowed CIDRs.
	if (len(wsAllow) > 0 || len(rtAllow) > 0) && len(effectiveAllow) == 0 {
		return &ClientIPPolicy{
			DenyAll:   true,
			DenyCIDRs: []string{"0.0.0.0/0", "::/0"},
		}, nil
	}

	return &ClientIPPolicy{
		AllowCIDRs: prefixStrings(effectiveAllow),
		DenyCIDRs:  prefixStrings(effectiveDeny),
	}, nil
}

// intersectPrefixes computes the exact CIDR intersection of two prefix sets.
// Because any two IP prefixes are either disjoint or one contains the other,
// their intersection is simply the more-specific prefix whenever they overlap.
func intersectPrefixes(a, b []netip.Prefix) []netip.Prefix {
	var out []netip.Prefix
	for _, pa := range a {
		for _, pb := range b {
			if pa.Addr().Is6() != pb.Addr().Is6() {
				continue
			}
			if pa.Bits() <= pb.Bits() && pa.Contains(pb.Addr()) {
				out = append(out, pb)
			} else if pb.Bits() < pa.Bits() && pb.Contains(pa.Addr()) {
				out = append(out, pa)
			}
		}
	}
	return collapsePrefixes(out)
}

// CompileWorkspaceClientIPPolicy merges Workspace.spec.network ingress CIDRs,
// workspace NetworkAccessPolicies (Scope All or Gateway), and route-level CIDRs.
func CompileWorkspaceClientIPPolicy(
	ws *workspacev1alpha1.Workspace,
	policies []gatewayv1alpha1.NetworkAccessPolicy,
	routeAllow, routeDeny []string,
) (*ClientIPPolicy, error) {
	return CompileGatewayClientIPPolicy(MergeWorkspacePolicies(ws, policies), routeAllow, routeDeny)
}

// IntersectCIDRLists computes the normalized CIDR intersection of two allowlists.
// If only one list is non-empty, returns that normalized list.
func IntersectCIDRLists(a, b []string) ([]string, error) {
	pa, err := NormalizeCIDRList(a)
	if err != nil {
		return nil, err
	}
	pb, err := NormalizeCIDRList(b)
	if err != nil {
		return nil, err
	}
	pa = collapsePrefixes(pa)
	pb = collapsePrefixes(pb)
	switch {
	case len(pa) > 0 && len(pb) > 0:
		return prefixStrings(intersectPrefixes(pa, pb)), nil
	case len(pa) > 0:
		return prefixStrings(pa), nil
	case len(pb) > 0:
		return prefixStrings(pb), nil
	default:
		return nil, nil
	}
}

// CompileWorkspaceNetworkPolicies compiles all valid, enabled NetworkAccessPolicy
// objects in a workspace into up to two deterministic Kubernetes NetworkPolicy
// objects (egress and ingress) with deny-overrides-allow semantics.
//
// GatewayPeers are added to the ingress baseline so enabling workspace ingress
// allowlists never severs HTTP Gateway API or SSHGateway traffic.
func CompileWorkspaceNetworkPolicies(workspace, namespace string, policies []gatewayv1alpha1.NetworkAccessPolicy, gatewayPeers ...GatewayPeer) (egressNP, ingressNP *networkingv1.NetworkPolicy) {
	return CompileWorkspaceNetworkPoliciesWithOptions(
		workspace,
		namespace,
		policies,
		WorkspaceCompileOptions{ProtectCloudMetadata: true},
		gatewayPeers...,
	)
}

// CompileWorkspaceNetworkPoliciesWithOptions compiles workspace NetworkPolicies
// while honoring Workspace.spec.network options such as DenyAllEgress and DedicatedGatewayOnly.
func CompileWorkspaceNetworkPoliciesWithOptions(
	workspace, namespace string,
	policies []gatewayv1alpha1.NetworkAccessPolicy,
	opts WorkspaceCompileOptions,
	gatewayPeers ...GatewayPeer,
) (egressNP, ingressNP *networkingv1.NetworkPolicy) {
	if namespace == "" && workspace != "" {
		namespace = wellknown.WorkspaceNamespace(workspace)
	}
	if workspace == "" {
		workspace = namespace
	}

	var active []activeRule
	for _, r := range collectActiveRules(policies) {
		if len(r.norm.CIDRs) == 0 {
			continue
		}
		// Standard Kubernetes NetworkPolicy IPBlock.Except cannot scope to a port.
		if HasPortScopedBlocklist(r.norm) {
			continue
		}
		active = append(active, r)
	}

	if opts.DenyAllEgress {
		// Air-gapped egress: intra-workspace pods + CoreDNS only.
		egressNP = buildEgressNetworkPolicy(workspace, namespace, nil)
	} else {
		egressRules := compileDirectionRules(active, "Egress")
		if egressRules != nil {
			egressNP = buildEgressNetworkPolicy(workspace, namespace, egressRules)
		}
	}

	ingressRules := compileDirectionRules(active, "Ingress")
	if ingressRules != nil {
		ingressNP = buildIngressNetworkPolicy(workspace, namespace, ingressRules, opts.DedicatedGatewayOnly, dedupeGatewayPeers(gatewayPeers))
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
		if !appliesToPodDirection(r.norm, dir) {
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

	// Default cloud instance metadata SSRF guard on open-egress Blocklist rules.
	if dir == "Egress" && len(allowRules) == 0 {
		blockedV4 = append(blockedV4, cloudMetadataPref)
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
		if q.Addr().Is6() == p.Addr().Is6() && q.Bits() <= p.Bits() && q.Contains(p.Addr()) {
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

func buildIngressNetworkPolicy(workspace, namespace string, compiled []compiledRule, dedicatedOnly bool, gatewayPeers []GatewayPeer) *networkingv1.NetworkPolicy {
	rules := []networkingv1.NetworkPolicyIngressRule{
		// Baseline: preserve intra-workspace pod-to-pod traffic.
		{
			From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{}}},
		},
		// Baseline: preserve control-plane traffic from kubeport-system KubePort pods.
		{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": wellknown.SystemNamespace}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/part-of": "kubeport"}},
			}},
		},
	}
	if workspace != "" {
		// Baseline: permit dedicated gateway pods explicitly owned by this workspace.
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{},
				PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{wellknown.LabelGatewayWorkspace: workspace}},
			}},
		})
	}
	if !dedicatedOnly {
		// Baseline: preserve shared Gateway API / SSH data-plane namespaces while excluding
		// other workspaces' dedicated gateways.
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{wellknown.LabelGatewayDataPlane: "true"}},
				PodSelector: &metav1.LabelSelector{
					MatchExpressions: []metav1.LabelSelectorRequirement{{
						Key:      wellknown.LabelGatewayTenancy,
						Operator: metav1.LabelSelectorOpNotIn,
						Values:   []string{wellknown.GatewayTenancyDedicated},
					}},
				},
			}},
		})
	}
	// Baseline: dynamically permit every authorized HTTPGateway and SSHGateway data-plane peer
	// so enabling workspace ingress allowlists never severs gateway-routed traffic.
	for _, gp := range gatewayPeers {
		peer := networkingv1.NetworkPolicyPeer{
			NamespaceSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"kubernetes.io/metadata.name": gp.Namespace},
			},
		}
		if len(gp.PodSelector) > 0 {
			peer.PodSelector = &metav1.LabelSelector{MatchLabels: maps.Clone(gp.PodSelector)}
		}
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			From: []networkingv1.NetworkPolicyPeer{peer},
		})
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
