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
	"fmt"
	"strconv"
	"strings"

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

// TargetPort is the effective container port of a route.
func TargetPort(r *gatewayv1alpha1.SSHRoute) int32 {
	if r.Spec.TargetPort > 0 {
		return r.Spec.TargetPort
	}
	return DefaultTargetPort
}

// TargetNamespace resolves the namespace a route points at.
//
// A route may target an injected namespace (a build namespace, a system pod),
// so the default is the tenant namespace rather than the route's own.
func TargetNamespace(r *gatewayv1alpha1.SSHRoute) string {
	if r.Spec.TargetNamespace != "" {
		return r.Spec.TargetNamespace
	}
	return wellknown.WorkspaceNamespace(r.Spec.Workspace)
}

// TargetService is the Kubernetes service a route forwards to.
//
// Workload kinds map onto the service naming each module creates: a devbox's
// service is its own name, an infer service's service is the InferService
// name. Keeping the mapping here means the gateway never reads another
// module's internals, only the names those modules document.
func TargetService(r *gatewayv1alpha1.SSHRoute) string {
	switch r.Spec.TargetKind {
	case "pod":
		// A bare pod has no service; the gateway forwards to the pod IP via
		// the service it creates itself.
		return r.Spec.TargetName
	default:
		return r.Spec.TargetName
	}
}

// AllocatePort picks the first free port in the range.
//
// Allocation is deterministic on purpose: a route that is deleted and
// re-created gets a new port, but two live routes never share one, and a
// caller can recompute the answer from status without talking to the gateway.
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
	case "devbox", "aicoder", "infer", "train", "pod", "service":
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
	return nil
}

// GatewayServiceName is the fixed service name of the gateway itself.
const GatewayServiceName = "kp-ssh-gateway"

// GatewayPodName is the fixed pod name of the gateway.
const GatewayPodName = "kp-ssh-gateway"

// HostKeySecretName returns the Secret storing an upstream workload's pinned
// SSH host public key for sshpiperd verification (avoiding ignore_hostkey MITM).
func HostKeySecretName(r *gatewayv1alpha1.SSHRoute) string {
	return TargetService(r) + "-hostkey"
}

// SSHPiperUpstream describes one sshpiperd pipe entry with pinned known_hosts.
type SSHPiperUpstream struct {
	Username       string
	Host           string
	AuthorizedKeys []string
	KnownHostsData string
	IgnoreHostKey  bool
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
				conflicts[cur.key] = fmt.Sprintf("username %q claimed by older route %s", user, key)
				owners[user] = winner{key: key, ts: ts}
			} else {
				conflicts[key] = fmt.Sprintf("username %q already claimed by %s", user, cur.key)
			}
		} else {
			owners[user] = winner{key: key, ts: ts}
		}
	}
	return conflicts
}
