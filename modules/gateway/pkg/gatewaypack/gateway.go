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

// Package gatewaypack is the gateway module's pure layer: port allocation,
// route targets and the gateway workload shape. It holds no client.
package gatewaypack

import (
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

// DefaultPortLow / DefaultPortHigh bound the route port range.
const (
	DefaultPortLow  int32 = 30000
	DefaultPortHigh int32 = 40000
)

// DefaultTargetPort is the SSH port inside a devbox.
const DefaultTargetPort int32 = 22

// GatewayServiceName is the fixed service name of the SSH gateway itself.
const GatewayServiceName = "kp-ssh-gateway"

// GatewayPodName is the fixed pod name of the SSH gateway.
const GatewayPodName = "kp-ssh-gateway"

// GatewayACLConfigMapName is the ConfigMap holding per-workspace/per-route SSH client-IP ACLs.
const GatewayACLConfigMapName = "kp-ssh-gateway-acl"

// DefaultSSHGatewayPodSelector matches the SSH gateway pods when spec.podSelector is omitted.
func DefaultSSHGatewayPodSelector() map[string]string {
	return map[string]string{"app.kubernetes.io/component": "ssh-gateway"}
}

// SSHGatewayNamespace returns the namespace hosting the SSH gateway Service and ACL ConfigMap.
func SSHGatewayNamespace(gw *gatewayv1alpha1.SSHGateway) string {
	if gw != nil {
		if ns := strings.TrimSpace(gw.Spec.Namespace); ns != "" {
			return ns
		}
	}
	return wellknown.SystemNamespace
}

// SSHGatewayPeer returns the trusted GatewayPeer for workspace ingress NetworkPolicy allowlisting.
func SSHGatewayPeer(gw *gatewayv1alpha1.SSHGateway) GatewayPeer {
	sel := DefaultSSHGatewayPodSelector()
	if gw != nil && len(gw.Spec.PodSelector) > 0 {
		sel = maps.Clone(gw.Spec.PodSelector)
	}
	return GatewayPeer{
		Namespace:   SSHGatewayNamespace(gw),
		PodSelector: sel,
	}
}

// ParsePortRange reads a "low-high" range.
func ParsePortRange(r string) (low, high int32, err error) {
	if r == "" {
		return DefaultPortLow, DefaultPortHigh, nil
	}
	a, b, ok := strings.Cut(r, "-")
	if !ok {
		return 0, 0, fmt.Errorf("port range %q must be low-high, e.g. 30000-40000", r)
	}
	l, err := strconv.Atoi(strings.TrimSpace(a))
	if err != nil {
		return 0, 0, fmt.Errorf("port range low %q: %w", a, err)
	}
	h, err := strconv.Atoi(strings.TrimSpace(b))
	if err != nil {
		return 0, 0, fmt.Errorf("port range high %q: %w", b, err)
	}
	if l <= 0 || h <= l || h > 65535 {
		return 0, 0, fmt.Errorf("port range %q is not a valid interval", r)
	}
	return int32(l), int32(h), nil
}

// ValidateSSHGateway validates an SSHGateway spec including source-IP preservation fields.
func ValidateSSHGateway(gw *gatewayv1alpha1.SSHGateway) error {
	if gw == nil {
		return fmt.Errorf("sshgateway is nil")
	}
	if strings.TrimSpace(gw.Spec.Host) == "" {
		return fmt.Errorf("spec.host is required")
	}
	if _, _, err := ParsePortRange(gw.Spec.PortRange); err != nil {
		return err
	}
	switch gw.Spec.ServiceType {
	case "", "LoadBalancer", "NodePort", "ClusterIP":
	default:
		return fmt.Errorf("spec.serviceType %q must be LoadBalancer, NodePort, or ClusterIP", gw.Spec.ServiceType)
	}
	switch gw.Spec.ExternalTrafficPolicy {
	case "", "Local", "Cluster":
	default:
		return fmt.Errorf("spec.externalTrafficPolicy %q must be Local or Cluster", gw.Spec.ExternalTrafficPolicy)
	}
	if _, err := NormalizeCIDRList(gw.Spec.LoadBalancerSourceRanges); err != nil {
		return fmt.Errorf("spec.loadBalancerSourceRanges: %w", err)
	}
	return nil
}

// BuildSSHGatewayService renders the SSH gateway entry Service with client source-IP
// preservation (ExternalTrafficPolicy: Local by default) and optional LoadBalancerSourceRanges.
func BuildSSHGatewayService(gw *gatewayv1alpha1.SSHGateway) *corev1.Service {
	svcType := corev1.ServiceTypeLoadBalancer
	switch gw.Spec.ServiceType {
	case "NodePort":
		svcType = corev1.ServiceTypeNodePort
	case "ClusterIP":
		svcType = corev1.ServiceTypeClusterIP
	}
	listenPort := gw.Spec.ListenPort
	if listenPort <= 0 {
		listenPort = 22
	}
	selector := DefaultSSHGatewayPodSelector()
	if len(gw.Spec.PodSelector) > 0 {
		selector = maps.Clone(gw.Spec.PodSelector)
	}

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      GatewayServiceName,
			Namespace: SSHGatewayNamespace(gw),
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "kubeport",
				"app.kubernetes.io/part-of":    "kubeport",
				"app.kubernetes.io/component":  "ssh-gateway",
			},
		},
		Spec: corev1.ServiceSpec{
			Type:     svcType,
			Selector: selector,
			Ports: []corev1.ServicePort{{
				Name:       "ssh",
				Protocol:   corev1.ProtocolTCP,
				Port:       listenPort,
				TargetPort: intstr.FromInt32(2222),
			}},
		},
	}
	if svcType == corev1.ServiceTypeLoadBalancer || svcType == corev1.ServiceTypeNodePort {
		etp := corev1.ServiceExternalTrafficPolicyLocal
		if gw.Spec.ExternalTrafficPolicy == "Cluster" {
			etp = corev1.ServiceExternalTrafficPolicyCluster
		}
		svc.Spec.ExternalTrafficPolicy = etp
	}
	if svcType == corev1.ServiceTypeLoadBalancer && len(gw.Spec.LoadBalancerSourceRanges) > 0 {
		if pfxs, err := NormalizeCIDRList(gw.Spec.LoadBalancerSourceRanges); err == nil {
			svc.Spec.LoadBalancerSourceRanges = prefixStrings(pfxs)
		}
	}
	return svc
}

// SSHGatewayACLDocument is serialized into the kp-ssh-gateway-acl ConfigMap for
// hot-reloaded client-IP enforcement on incoming SSH connections.
type SSHGatewayACLDocument struct {
	ProxyProtocol bool                       `json:"proxyProtocol"`
	Workspaces    map[string]*ClientIPPolicy `json:"workspaces,omitempty"`
	Routes        map[string]*ClientIPPolicy `json:"routes,omitempty"`
}

// BuildSSHGatewayACLConfigMap compiles workspace and per-route Ingress client-IP ACLs
// into a deterministic ConfigMap consumed by the SSH gateway data plane.
func BuildSSHGatewayACLConfigMap(
	gw *gatewayv1alpha1.SSHGateway,
	routes []gatewayv1alpha1.SSHRoute,
	policiesByWorkspace map[string][]gatewayv1alpha1.NetworkAccessPolicy,
) *corev1.ConfigMap {
	doc := SSHGatewayACLDocument{
		ProxyProtocol: gw.Spec.ProxyProtocol,
		Workspaces:    map[string]*ClientIPPolicy{},
		Routes:        map[string]*ClientIPPolicy{},
	}

	wsNames := make([]string, 0, len(policiesByWorkspace))
	for ws := range policiesByWorkspace {
		wsNames = append(wsNames, ws)
	}
	sort.Strings(wsNames)
	for _, ws := range wsNames {
		if pol, err := CompileGatewayClientIPPolicy(policiesByWorkspace[ws], nil, nil); err == nil && pol.HasRestriction() {
			doc.Workspaces[ws] = pol
		}
	}

	orderedRoutes := make([]gatewayv1alpha1.SSHRoute, len(routes))
	copy(orderedRoutes, routes)
	sort.Slice(orderedRoutes, func(i, j int) bool {
		if orderedRoutes[i].Namespace != orderedRoutes[j].Namespace {
			return orderedRoutes[i].Namespace < orderedRoutes[j].Namespace
		}
		return orderedRoutes[i].Name < orderedRoutes[j].Name
	})
	for i := range orderedRoutes {
		rt := &orderedRoutes[i]
		if !rt.DeletionTimestamp.IsZero() {
			continue
		}
		pol, err := CompileGatewayClientIPPolicy(policiesByWorkspace[rt.Spec.Workspace], rt.Spec.AllowedCIDRs, rt.Spec.DeniedCIDRs)
		if err == nil && pol.HasRestriction() {
			doc.Routes[rt.Namespace+"/"+rt.Name] = pol
		}
	}

	raw, _ := json.MarshalIndent(doc, "", "  ")
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      GatewayACLConfigMapName,
			Namespace: SSHGatewayNamespace(gw),
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "kubeport",
				"app.kubernetes.io/part-of":    "kubeport",
				"app.kubernetes.io/component":  "ssh-gateway",
			},
		},
		Data: map[string]string{
			"acl.json": string(raw),
		},
	}
}

// TargetPort is the effective container port of a route.
func TargetPort(r *gatewayv1alpha1.SSHRoute) int32 {
	if r.Spec.TargetPort > 0 {
		return r.Spec.TargetPort
	}
	return DefaultTargetPort
}

// TargetNamespace resolves the namespace a route points at.
func TargetNamespace(r *gatewayv1alpha1.SSHRoute) string {
	if r.Spec.TargetNamespace != "" {
		return r.Spec.TargetNamespace
	}
	return wellknown.WorkspaceNamespace(r.Spec.Workspace)
}

// TargetService is the Kubernetes service a route forwards to.
func TargetService(r *gatewayv1alpha1.SSHRoute) string {
	switch r.Spec.TargetKind {
	case "pod":
		return r.Spec.TargetName
	default:
		return r.Spec.TargetName
	}
}

// AllocatePort picks the first free port in the range.
func AllocatePort(taken map[int32]bool, low, high, requested int32) (int32, error) {
	if requested > 0 {
		if requested < low || requested > high {
			return 0, fmt.Errorf("requested port %d is outside the range %d-%d", requested, low, high)
		}
		if taken[requested] {
			return 0, fmt.Errorf("requested port %d is already allocated", requested)
		}
		return requested, nil
	}
	for p := low; p <= high; p++ {
		if !taken[p] {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no free port in %d-%d", low, high)
}

// URL is the connection string reported in status.
func URL(host string, port int32, protocol string) string {
	switch protocol {
	case "http":
		return fmt.Sprintf("http://%s:%d", host, port)
	case "https":
		return fmt.Sprintf("https://%s:%d", host, port)
	default:
		return fmt.Sprintf("ssh://%s:%d", host, port)
	}
}

// ValidateRoute checks the route contract.
func ValidateRoute(r *gatewayv1alpha1.SSHRoute) error {
	if r.Spec.Workspace == "" {
		return fmt.Errorf("spec.workspace is required")
	}
	wsNS := wellknown.WorkspaceNamespace(r.Spec.Workspace)
	if r.Namespace != "" && r.Namespace != wsNS {
		return fmt.Errorf("spec.workspace %q does not match namespace %q", r.Spec.Workspace, r.Namespace)
	}
	if r.Spec.TargetNamespace != "" &&
		r.Spec.TargetNamespace != wsNS &&
		r.Spec.TargetNamespace != wellknown.BuildNamespace(r.Spec.Workspace) {
		return fmt.Errorf("spec.targetNamespace %q is outside workspace %q", r.Spec.TargetNamespace, r.Spec.Workspace)
	}
	if r.Spec.TargetName == "" {
		return fmt.Errorf("spec.targetName is required")
	}
	switch r.Spec.TargetKind {
	case "devbox", "infer", "train", "pod", "service":
	default:
		return fmt.Errorf("spec.targetKind %q is not routable", r.Spec.TargetKind)
	}
	switch r.Spec.AuthMode {
	case "", "public-key", "token", "none":
	default:
		return fmt.Errorf("spec.authMode %q is not supported", r.Spec.AuthMode)
	}
	if (r.Spec.Protocol == "http" || r.Spec.Protocol == "https") && r.Spec.Hostname == "" {
		return fmt.Errorf("an HTTP route needs spec.hostname")
	}
	if _, err := NormalizeCIDRList(r.Spec.AllowedCIDRs); err != nil {
		return fmt.Errorf("spec.allowedCIDRs: %w", err)
	}
	if _, err := NormalizeCIDRList(r.Spec.DeniedCIDRs); err != nil {
		return fmt.Errorf("spec.deniedCIDRs: %w", err)
	}
	return nil
}

// HostKeySecretName returns the Secret storing an upstream workload's pinned
// SSH host public key for sshpiperd verification (avoiding ignore_hostkey MITM).
func HostKeySecretName(r *gatewayv1alpha1.SSHRoute) string {
	return TargetService(r) + "-hostkey"
}

// SSHPiperUpstream describes one sshpiperd pipe entry with pinned known_hosts
// and optional per-route client-IP allowlist/blocklist rules.
type SSHPiperUpstream struct {
	Username       string
	Host           string
	AuthorizedKeys []string
	KnownHostsData string
	IgnoreHostKey  bool
	AllowedCIDRs   []string
	DeniedCIDRs    []string
}

var allowedSSHKeyTypes = map[string]bool{
	"ssh-ed25519":                        true,
	"ssh-rsa":                            true,
	"ecdsa-sha2-nistp256":                true,
	"ecdsa-sha2-nistp384":                true,
	"ecdsa-sha2-nistp521":                true,
	"sk-ssh-ed25519@openssh.com":         true,
	"sk-ecdsa-sha2-nistp256@openssh.com": true,
}

// sanitizeSSHKeyLine accepts a single-line OpenSSH public key without leading
// authorized_keys options (e.g. command="...") or embedded newlines.
func sanitizeSSHKeyLine(raw string) (string, bool) {
	if strings.ContainsAny(raw, "\r\n\x00") {
		return "", false
	}
	trimmed := strings.TrimSpace(raw)
	fields := strings.Fields(trimmed)
	if len(fields) < 2 || !allowedSSHKeyTypes[fields[0]] {
		return "", false
	}
	return fields[0] + " " + fields[1], true
}

// BuildSSHPiperUpstream constructs a secure sshpiperd upstream config.
// When hostPublicKey is provided, KnownHostsData is populated and IgnoreHostKey
// is false, closing the internal MITM window.
func BuildSSHPiperUpstream(r *gatewayv1alpha1.SSHRoute, username string, authorizedKeys []string, hostPublicKey string) SSHPiperUpstream {
	host := fmt.Sprintf("%s.%s.svc:%d", TargetService(r), TargetNamespace(r), TargetPort(r))
	cleanKeys := make([]string, 0, len(authorizedKeys))
	for _, k := range authorizedKeys {
		if clean, ok := sanitizeSSHKeyLine(k); ok {
			cleanKeys = append(cleanKeys, clean)
		}
	}
	up := SSHPiperUpstream{
		Username:       username,
		Host:           host,
		AuthorizedKeys: cleanKeys,
	}
	if cleanHostKey, ok := sanitizeSSHKeyLine(hostPublicKey); ok {
		up.KnownHostsData = fmt.Sprintf("%s %s\n", TargetService(r)+"."+TargetNamespace(r)+".svc", cleanHostKey)
		up.IgnoreHostKey = false
	}
	if pol, err := CompileGatewayClientIPPolicy(nil, r.Spec.AllowedCIDRs, r.Spec.DeniedCIDRs); err == nil && pol != nil {
		up.AllowedCIDRs = pol.AllowCIDRs
		up.DeniedCIDRs = pol.DenyCIDRs
	}
	return up
}

// DetectUsernameConflicts returns the set of route keys ("ns/name") that lose
// a username collision under deterministic earliest-CreationTimestamp ordering.
func DetectUsernameConflicts(routes []gatewayv1alpha1.SSHRoute, usernameFn func(*gatewayv1alpha1.SSHRoute) string) map[string]string {
	type winner struct {
		key string
		ts  int64
	}
	owners := make(map[string]winner, len(routes))
	conflicts := map[string]string{}
	for i := range routes {
		r := &routes[i]
		if r.DeletionTimestamp != nil {
			continue
		}
		user := usernameFn(r)
		if user == "" {
			continue
		}
		key := r.Namespace + "/" + r.Name
		ts := r.CreationTimestamp.UnixNano()
		if cur, exists := owners[user]; exists {
			if ts < cur.ts || (ts == cur.ts && key < cur.key) {
				conflicts[cur.key] = fmt.Sprintf("username %q claimed by earlier route %s", user, key)
				owners[user] = winner{key: key, ts: ts}
			} else {
				conflicts[key] = fmt.Sprintf("username %q claimed by earlier route %s", user, cur.key)
			}
		} else {
			owners[user] = winner{key: key, ts: ts}
		}
	}
	return conflicts
}
