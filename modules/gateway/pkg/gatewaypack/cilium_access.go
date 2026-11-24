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
	"maps"
	"net/netip"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

// CiliumNetworkPolicyGVK is the Cilium CNI policy CRD detected via RESTMapper.
var CiliumNetworkPolicyGVK = schema.GroupVersionKind{
	Group:   "cilium.io",
	Version: "v2",
	Kind:    "CiliumNetworkPolicy",
}

// CompileWorkspaceCiliumPolicies compiles all valid, enabled NetworkAccessPolicy
// objects in a workspace into up to two cilium.io/v2 CiliumNetworkPolicy objects
// (egress and ingress).
//
// Unlike standard Kubernetes NetworkPolicy, Cilium natively enforces:
//   - Outbound FQDN allowlists (toFQDNs with DNS proxy interception on port 53)
//   - Port-scoped Blocklists via egressDeny / ingressDeny
//   - Default cloud instance metadata protection (169.254.169.254/32 in egressDeny)
func CompileWorkspaceCiliumPolicies(
	workspace, namespace string,
	policies []gatewayv1alpha1.NetworkAccessPolicy,
	gatewayPeers ...GatewayPeer,
) (egressCNP, ingressCNP *unstructured.Unstructured) {
	return CompileWorkspaceCiliumPoliciesWithOptions(
		workspace,
		namespace,
		policies,
		WorkspaceCompileOptions{ProtectCloudMetadata: true},
		gatewayPeers...,
	)
}

// CompileWorkspaceCiliumPoliciesWithOptions compiles CiliumNetworkPolicies while
// enforcing Workspace.spec.network options (AllowAll with cross-workspace & cloud
// metadata egressDeny baseline, DenyAll air-gapped egress, and Dedicated gateway isolation).
func CompileWorkspaceCiliumPoliciesWithOptions(
	workspace, namespace string,
	policies []gatewayv1alpha1.NetworkAccessPolicy,
	opts WorkspaceCompileOptions,
	gatewayPeers ...GatewayPeer,
) (egressCNP, ingressCNP *unstructured.Unstructured) {
	if namespace == "" && workspace != "" {
		namespace = wellknown.WorkspaceNamespace(workspace)
	}
	if workspace == "" {
		workspace = namespace
	}

	active := collectActiveRules(policies)
	egressCNP = buildCiliumEgressPolicy(workspace, namespace, active, opts)
	ingressCNP = buildCiliumIngressPolicy(workspace, namespace, active, opts.DedicatedGatewayOnly, dedupeGatewayPeers(gatewayPeers))
	return egressCNP, ingressCNP
}

func buildCiliumEgressPolicy(workspace, namespace string, active []activeRule, opts WorkspaceCompileOptions) *unstructured.Unstructured {
	var allowRules, denyRules []activeRule
	hasDomains := false
	explicitlyAllowsMetadata := false

	for _, r := range active {
		if !appliesToPodDirection(r.norm, "Egress") {
			continue
		}
		if r.norm.Mode == "Allowlist" {
			allowRules = append(allowRules, r)
			if len(r.norm.Domains) > 0 {
				hasDomains = true
			}
			if isCoveredByAny(cloudMetadataPref, r.norm.CIDRs) {
				explicitlyAllowsMetadata = true
			}
		} else {
			denyRules = append(denyRules, r)
		}
	}

	if !opts.DenyAllEgress && !opts.IsolateCrossWorkspace && len(allowRules) == 0 && len(denyRules) == 0 {
		return nil
	}

	// Baseline: intra-workspace pods + CoreDNS (with DNS proxy rules when FQDN allowlists are active).
	dnsPortRule := map[string]any{
		"ports": []any{
			map[string]any{"port": "53", "protocol": "UDP"},
			map[string]any{"port": "53", "protocol": "TCP"},
		},
	}
	if hasDomains && !opts.DenyAllEgress {
		dnsPortRule["rules"] = map[string]any{
			"dns": []any{map[string]any{"matchPattern": "*"}},
		}
	}

	egress := []any{
		map[string]any{
			"toEndpoints": []any{map[string]any{}},
		},
		map[string]any{
			"toEndpoints": []any{
				map[string]any{
					"matchLabels": map[string]any{
						"k8s:io.kubernetes.pod.namespace": "kube-system",
						"k8s-app":                         "kube-dns",
					},
				},
			},
			"toPorts": []any{dnsPortRule},
		},
	}

	switch {
	case opts.DenyAllEgress:
		// Air-gapped egress: intra-workspace + CoreDNS only.
	case len(allowRules) == 0:
		// AllowAll / Blocklist-only mode: permit general external/cluster traffic
		// while egressDeny enforces cross-workspace isolation, cloud metadata guard, and blocklists.
		egress = append(egress, map[string]any{
			"toEntities": []any{"world"},
		})
		if opts.IsolateCrossWorkspace {
			egress = append(egress, map[string]any{
				"toEntities": []any{"cluster"},
			})
		}
	default:
		for _, ar := range allowRules {
			ports := buildCiliumPorts(ar.norm.Ports, ar.norm.Protocol)
			if len(ar.norm.CIDRs) > 0 {
				entry := map[string]any{
					"toCIDRSet": buildCiliumCIDRSet(collapsePrefixes(ar.norm.CIDRs)),
				}
				if len(ports) > 0 {
					entry["toPorts"] = ports
				}
				egress = append(egress, entry)
			}
			if len(ar.norm.Domains) > 0 {
				entry := map[string]any{
					"toFQDNs": buildCiliumFQDNs(ar.norm.Domains),
				}
				if len(ports) > 0 {
					entry["toPorts"] = ports
				}
				egress = append(egress, entry)
			}
		}
	}

	var egressDeny []any
	if opts.ProtectCloudMetadata && !explicitlyAllowsMetadata {
		egressDeny = append(egressDeny, map[string]any{
			"toCIDRSet": []any{map[string]any{"cidr": wellknown.CloudMetadataCIDR}},
		})
	}
	if opts.IsolateCrossWorkspace && namespace != "" {
		// Bidirectional cross-workspace isolation: explicitly deny egress to pods in any
		// other KubePort-managed workspace namespace even in default AllowAll mode.
		egressDeny = append(egressDeny, map[string]any{
			"toEndpoints": []any{
				map[string]any{
					"matchExpressions": []any{
						map[string]any{
							"key":      "k8s:io.cilium.k8s.namespace.labels." + wellknown.LabelWorkspace,
							"operator": "Exists",
						},
						map[string]any{
							"key":      "k8s:io.kubernetes.pod.namespace",
							"operator": "NotIn",
							"values":   []any{namespace},
						},
					},
				},
			},
		})
	}
	for _, dr := range denyRules {
		if len(dr.norm.CIDRs) == 0 {
			continue
		}
		entry := map[string]any{
			"toCIDRSet": buildCiliumCIDRSet(collapsePrefixes(dr.norm.CIDRs)),
		}
		if ports := buildCiliumPorts(dr.norm.Ports, dr.norm.Protocol); len(ports) > 0 {
			entry["toPorts"] = ports
		}
		egressDeny = append(egressDeny, entry)
	}

	spec := map[string]any{
		"endpointSelector": map[string]any{
			"matchExpressions": []any{
				map[string]any{
					"key":      wellknown.LabelWorkloadKind,
					"operator": "NotIn",
					"values":   []any{wellknown.WorkloadSandbox},
				},
			},
		},
		"egress": egress,
	}
	if len(egressDeny) > 0 {
		spec["egressDeny"] = egressDeny
	}
	return newCiliumPolicyObject(WorkspaceEgressNetworkPolicyName, namespace, workspace, spec)
}

func buildCiliumIngressPolicy(workspace, namespace string, active []activeRule, dedicatedOnly bool, gatewayPeers []GatewayPeer) *unstructured.Unstructured {
	var allowRules, denyRules []activeRule
	for _, r := range active {
		if !appliesToPodDirection(r.norm, "Ingress") || len(r.norm.CIDRs) == 0 {
			continue
		}
		if r.norm.Mode == "Allowlist" {
			allowRules = append(allowRules, r)
		} else {
			denyRules = append(denyRules, r)
		}
	}

	if len(allowRules) == 0 && len(denyRules) == 0 {
		return nil
	}

	ingress := []any{
		map[string]any{
			"fromEndpoints": []any{map[string]any{}},
		},
		map[string]any{
			"fromEndpoints": []any{
				map[string]any{
					"matchLabels": map[string]any{
						"k8s:io.kubernetes.pod.namespace": wellknown.SystemNamespace,
						"app.kubernetes.io/part-of":       "kubeport",
					},
				},
			},
		},
	}
	if workspace != "" {
		ingress = append(ingress, map[string]any{
			"fromEndpoints": []any{
				map[string]any{
					"matchLabels": map[string]any{
						wellknown.LabelGatewayWorkspace: workspace,
					},
				},
			},
		})
	}
	if !dedicatedOnly {
		ingress = append(ingress, map[string]any{
			"fromEndpoints": []any{
				map[string]any{
					"matchLabels": map[string]any{
						"k8s:io.cilium.k8s.namespace.labels." + wellknown.LabelGatewayDataPlane: "true",
					},
					"matchExpressions": []any{
						map[string]any{
							"key":      wellknown.LabelGatewayTenancy,
							"operator": "NotIn",
							"values":   []any{wellknown.GatewayTenancyDedicated},
						},
					},
				},
			},
		})
	}

	for _, gp := range gatewayPeers {
		match := map[string]any{
			"k8s:io.kubernetes.pod.namespace": gp.Namespace,
		}
		for k, v := range gp.PodSelector {
			match[k] = v
		}
		ingress = append(ingress, map[string]any{
			"fromEndpoints": []any{map[string]any{"matchLabels": match}},
		})
	}

	if len(allowRules) == 0 {
		ingress = append(ingress, map[string]any{
			"fromEntities": []any{"world"},
		})
	} else {
		for _, ar := range allowRules {
			entry := map[string]any{
				"fromCIDRSet": buildCiliumCIDRSet(collapsePrefixes(ar.norm.CIDRs)),
			}
			if ports := buildCiliumPorts(ar.norm.Ports, ar.norm.Protocol); len(ports) > 0 {
				entry["toPorts"] = ports
			}
			ingress = append(ingress, entry)
		}
	}

	var ingressDeny []any
	for _, dr := range denyRules {
		entry := map[string]any{
			"fromCIDRSet": buildCiliumCIDRSet(collapsePrefixes(dr.norm.CIDRs)),
		}
		if ports := buildCiliumPorts(dr.norm.Ports, dr.norm.Protocol); len(ports) > 0 {
			entry["toPorts"] = ports
		}
		ingressDeny = append(ingressDeny, entry)
	}

	spec := map[string]any{
		"endpointSelector": map[string]any{},
		"ingress":          ingress,
	}
	if len(ingressDeny) > 0 {
		spec["ingressDeny"] = ingressDeny
	}
	return newCiliumPolicyObject(WorkspaceIngressNetworkPolicyName, namespace, workspace, spec)
}

func buildCiliumCIDRSet(pfxs []netip.Prefix) []any {
	out := make([]any, 0, len(pfxs))
	for _, p := range pfxs {
		out = append(out, map[string]any{"cidr": p.String()})
	}
	return out
}

func buildCiliumFQDNs(domains []string) []any {
	out := make([]any, 0, len(domains))
	for _, d := range domains {
		if strings.Contains(d, "*") {
			out = append(out, map[string]any{"matchPattern": d})
		} else {
			out = append(out, map[string]any{"matchName": d})
		}
	}
	return out
}

func buildCiliumPorts(ports []int32, proto string) []any {
	if len(ports) == 0 {
		return nil
	}
	list := make([]any, 0, len(ports)*2)
	for _, p := range ports {
		ps := strconv.Itoa(int(p))
		switch proto {
		case "UDP":
			list = append(list, map[string]any{"port": ps, "protocol": "UDP"})
		case "All":
			list = append(list,
				map[string]any{"port": ps, "protocol": "TCP"},
				map[string]any{"port": ps, "protocol": "UDP"},
			)
		default:
			list = append(list, map[string]any{"port": ps, "protocol": "TCP"})
		}
	}
	return []any{map[string]any{"ports": list}}
}

func newCiliumPolicyObject(name, namespace, workspace string, spec map[string]any) *unstructured.Unstructured {
	lbls := make(map[string]any, 4)
	for k, v := range netaclLabels(workspace) {
		lbls[k] = v
	}
	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      name,
				"namespace": namespace,
				"labels":    lbls,
			},
			"spec": spec,
		},
	}
	obj.SetGroupVersionKind(CiliumNetworkPolicyGVK)
	return obj
}

// copyStringMap returns a shallow copy or nil if empty.
func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	return maps.Clone(in)
}
