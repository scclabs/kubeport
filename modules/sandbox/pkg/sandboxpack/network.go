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

package sandboxpack

import (
	"net"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
)

// NetpolPorts are the local + DNS ports a sandbox may always reach.
const (
	DNSName = "dns"
	DNSPort = 53
)

// EgressPorts are the destination ports an allowlisted sandbox may open.
//
// They are the ports an agent packaging a dependency install or an HTTP API
// call actually uses. Anything else is an explicit request for a wider policy,
// not a default an over-broad rule hands out.
var EgressPorts = []int32{80, 443, 8080, 8443, 9418}

// NetworkPolicy builds the sandbox's Egress policy.
//
// Kubernetes NetworkPolicy matches peers, not DNS names, so the pool's
// `egressAllowlist` is honoured as a set of CIDR prefixes; entries that are
// DNS globs match nothing and are reported back to the pool as unenforced
// rather than silently dropped. The policy always isolates the pod, so a
// sandbox in `none` mode has no egress at all — not even DNS.
func NetworkPolicy(sbx *sandboxv1alpha1.Sandbox, pool *sandboxv1alpha1.SandboxPool, namespace string) *networkingv1.NetworkPolicy {
	mode := NetworkModeOrDefault(pool.Spec.NetworkMode)
	labels := PodLabels(sbx, pool)
	selector := map[string]string{LabelSandbox: sbx.Name}

	np := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      NetworkPolicyName(sbx),
			Namespace: namespace,
			Labels:    labels,
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: selector},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		},
	}
	_ = sbx

	switch mode {
	case "none":
		// Egress policy with no rules: every packet is dropped.
		return np
	case "egress-open":
		// Open internet egress still blocks the link-local cloud metadata endpoint
		// so untrusted sandbox code cannot steal instance IAM credentials.
		np.Spec.Egress = []networkingv1.NetworkPolicyEgressRule{openEgressRule()}
		return np
	}

	dnsPorts := []networkingv1.NetworkPolicyPort{
		{Protocol: kubeutilPtr(corev1.ProtocolUDP), Port: kubeutilPtr(intstr.FromInt32(DNSPort))},
		{Protocol: kubeutilPtr(corev1.ProtocolTCP), Port: kubeutilPtr(intstr.FromInt32(DNSPort))},
	}
	egressPorts := make([]networkingv1.NetworkPolicyPort, 0, len(EgressPorts))
	for _, p := range EgressPorts {
		egressPorts = append(egressPorts, networkingv1.NetworkPolicyPort{
			Protocol: kubeutilPtr(corev1.ProtocolTCP),
			Port:     kubeutilPtr(intstr.FromInt32(p)),
		})
	}

	rules := []networkingv1.NetworkPolicyEgressRule{{
		// DNS must reach the cluster resolver regardless of destination, or
		// the sandbox cannot even resolve a name it is allowed to contact.
		To: []networkingv1.NetworkPolicyPeer{{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}},
		}},
		Ports: dnsPorts,
	}}

	metaIP := net.ParseIP("169.254.169.254")
	peers := make([]networkingv1.NetworkPolicyPeer, 0, len(pool.Spec.EgressAllowlist))
	for _, entry := range pool.Spec.EgressAllowlist {
		block := strings.TrimSpace(entry)
		if block == "" {
			continue
		}
		if block == "*" || block == "0.0.0.0/0" || block == "::/0" {
			// An explicit wildcard is the operator asking for open egress;
			// keep the policy but still block cloud instance metadata SSRF.
			np.Spec.Egress = []networkingv1.NetworkPolicyEgressRule{openEgressRule()}
			return np
		}
		_, ipNet, err := net.ParseCIDR(block)
		if err != nil {
			// A DNS glob cannot be expressed in NetworkPolicy. Creating a rule
			// that matches nothing would read as "allowed but broken", so the
			// entry is dropped; the pool status reports the count.
			continue
		}
		ipBlock := &networkingv1.IPBlock{CIDR: block}
		if ipNet.Contains(metaIP) {
			if ones, bits := ipNet.Mask.Size(); ones == bits {
				continue
			}
			ipBlock.Except = []string{"169.254.169.254/32"}
		}
		peers = append(peers, networkingv1.NetworkPolicyPeer{IPBlock: ipBlock})
	}
	if len(peers) > 0 {
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{To: peers, Ports: egressPorts})
	}
	np.Spec.Egress = rules
	return np
}

func openEgressRule() networkingv1.NetworkPolicyEgressRule {
	return networkingv1.NetworkPolicyEgressRule{
		To: []networkingv1.NetworkPolicyPeer{
			{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: []string{"169.254.169.254/32"}}},
			{IPBlock: &networkingv1.IPBlock{CIDR: "::/0"}},
		},
	}
}

// UnenforcedAllowlist counts allowlist entries NetworkPolicy cannot express.
//
// The pool status exposes this so an operator sees "12 entries, 3 not
// enforced" instead of believing an egress restriction exists when it does not.
func UnenforcedAllowlist(entries []string) int {
	n := 0
	for _, entry := range entries {
		block := strings.TrimSpace(entry)
		if block == "" || block == "*" || block == "0.0.0.0/0" || block == "::/0" {
			continue
		}
		if _, _, err := net.ParseCIDR(block); err != nil {
			n++
		}
	}
	return n
}

func kubeutilPtr[T any](v T) *T { return &v }
