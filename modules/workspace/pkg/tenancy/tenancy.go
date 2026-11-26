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

// Package tenancy is the workspace module's pure layer: it turns a Workspace
// spec into the objects that realize it, without touching a client. Keeping
// construction here means the reconcilers stay thin and the derivation is unit
// testable without envtest.
package tenancy

import (
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// NamespaceLabels are the labels every workspace namespace carries.
func NamespaceLabels(ws *workspacev1alpha1.Workspace) map[string]string {
	labels := map[string]string{
		wellknown.LabelWorkspace:       ws.Name,
		"app.kubernetes.io/part-of":    "kubeport",
		"app.kubernetes.io/managed-by": "kubeport",
	}
	if ws.Spec.Cohort != "" {
		labels[wellknown.LabelCohort] = ws.Spec.Cohort
	}
	return labels
}

// AuthorizedKeysSecret builds the workspace key secret in the tenant namespace
// from all registered SSHKey objects in that namespace.
func AuthorizedKeysSecret(ws *workspacev1alpha1.Workspace, namespace string, registered []workspacev1alpha1.SSHKey) *corev1.Secret {
	keys := KeyLines(ws, registered)
	body := ""
	for _, k := range keys {
		body += k + "\n"
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      wellknown.DevBoxAuthorizedKeysSecret,
			Namespace: namespace,
			Labels:    NamespaceLabels(ws),
		},
		Type:       corev1.SecretTypeOpaque,
		StringData: map[string]string{"authorized_keys": body},
	}
}

// QuotaName is the ResourceQuota object name inside the tenant namespace.
const QuotaName = "kp-tenant-quota"

// ResourceQuota derives the namespace hard limits from the workspace quota.
//
// Only limits that are actually set are emitted: a zero field means "no cap",
// and emitting zero would block the namespace entirely — except when
// ws.Spec.Suspend is true, where pods is hard-capped at 0 as the cluster-level
// freeze enforcement primitive (blocking new compute while keeping storage).
func ResourceQuota(ws *workspacev1alpha1.Workspace, namespace string) *corev1.ResourceQuota {
	hard := corev1.ResourceList{}
	if ws.Spec.Suspend {
		hard["pods"] = *resource.NewQuantity(0, resource.DecimalSI)
	} else if n := ws.Spec.Quota.MaxConcurrentJobs; n > 0 {
		hard["pods"] = *resource.NewQuantity(int64(n), resource.DecimalSI)
	}
	if g := ws.Spec.Quota.MaxStorageGiB; g > 0 {
		hard[corev1.ResourceRequestsStorage] = *resource.NewQuantity(int64(g)<<30, resource.BinarySI)
	}
	if len(hard) == 0 {
		// No caps configured: return nil so the reconciler does not create an
		// empty quota object at all.
		return nil
	}
	return &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{
			Name:      QuotaName,
			Namespace: namespace,
			Labels:    NamespaceLabels(ws),
		},
		Spec: corev1.ResourceQuotaSpec{Hard: hard},
	}
}

// BaselineIngressNetworkPolicyName is the default cross-workspace east-west
// isolation NetworkPolicy materialized in every tenant namespace.
const BaselineIngressNetworkPolicyName = "kp-ws-baseline-ingress"

// BaselineIngressNetworkPolicy builds the default workspace ingress isolation
// NetworkPolicy blocking cross-tenant pod-to-pod access while permitting:
//  1. Intra-workspace pods
//  2. kubeport-system control-plane pods (app.kubernetes.io/part-of=kubeport)
//  3. Dedicated gateway pods explicitly bound to this workspace (gateway.scclabs.dev/workspace=<ws>)
//  4. Shared gateway data-plane pods (gateway.scclabs.dev/data-plane=true namespace,
//     excluding other tenants' dedicated gateways) unless spec.network.gatewayAccessMode == "Dedicated".
//
// Returns nil when spec.network.isolateCrossWorkspace is explicitly false.
//
// Because Kubernetes unions multiple NetworkPolicies, this baseline is a strict
// subset of gateway module's kp-ws-netacl-ingress and never weakens allowlists.
func BaselineIngressNetworkPolicy(ws *workspacev1alpha1.Workspace, namespace string) *networkingv1.NetworkPolicy {
	if ws != nil && ws.Spec.Network != nil && ws.Spec.Network.IsolateCrossWorkspace != nil && !*ws.Spec.Network.IsolateCrossWorkspace {
		return nil
	}
	dedicatedOnly := ws != nil && ws.Spec.Network != nil && ws.Spec.Network.GatewayAccessMode == "Dedicated"

	rules := []networkingv1.NetworkPolicyIngressRule{
		// Intra-workspace pod-to-pod traffic (e.g. distributed training, service calls).
		{
			From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{}}},
		},
		// Control-plane traffic from kubeport-system KubePort components (least privilege).
		{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"kubernetes.io/metadata.name": wellknown.SystemNamespace},
				},
				PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"app.kubernetes.io/part-of": "kubeport"},
				},
			}},
		},
	}
	if ws != nil && ws.Name != "" {
		// Dedicated gateway pods explicitly bound to this workspace (in any data-plane/system namespace).
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{},
				PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{wellknown.LabelGatewayWorkspace: ws.Name},
				},
			}},
		})
	}
	if !dedicatedOnly {
		// Shared gateway data-plane namespaces; explicitly exclude other tenants' dedicated gateways.
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{wellknown.LabelGatewayDataPlane: "true"},
				},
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

	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      BaselineIngressNetworkPolicyName,
			Namespace: namespace,
			Labels:    NamespaceLabels(ws),
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:     rules,
		},
	}
}

// Phase projects the workspace spec plus readiness into a status phase.
func Phase(ws *workspacev1alpha1.Workspace, ready bool) string {
	if ws.Spec.Suspend {
		return "Suspended"
	}
	if !ready {
		return wellknown.PhasePending
	}
	return wellknown.PhaseRunning
}
