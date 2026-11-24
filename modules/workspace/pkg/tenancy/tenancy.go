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
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// Role verbs granted to each membership role inside a workspace namespace.
//
// The mapping is deliberately narrow: a viewer may read, a member may run
// workloads but not delete other people's, an admin may manage the namespace,
// and only an owner may change RBAC. Everything above that (quota, pools,
// images) stays with the platform operators.
//
// Every role the contract documents has to appear here. ClusterRole falls back
// to the viewer set for a role it does not know, which is the right failure for
// a typo and the wrong outcome for a role the API accepts: "owner" used to be
// missing from this map, so every workspace owner was silently bound as a
// viewer and got a 403 on their first create.
var roleVerbs = map[string][]string{
	"viewer": {"get", "list", "watch"},
	"member": {"get", "list", "watch", "create", "update", "patch", "delete"},
	"admin":  {"get", "list", "watch", "create", "update", "patch", "delete", "deletecollection"},
	// An owner holds the admin verbs and nothing more. `bind` and `escalate`
	// are what would let a RoleBinding an owner writes grant access the owner
	// does not hold — and a role containing them cannot be created by the
	// operator at all, because Kubernetes refuses to let a caller grant a verb
	// it does not hold itself. Delegating to a role outside the tenant is
	// therefore a platform decision, not a workspace one.
	"owner": {"get", "list", "watch", "create", "update", "patch", "delete", "deletecollection"},
}

// RoleName is the per-workspace, per-role ClusterRole name.
func RoleName(workspace, role string) string {
	return fmt.Sprintf("kp-ws-%s-%s", wellknown.SanitizeName(workspace), role)
}

// RoleBindingName is the per-workspace, per-role binding name inside the
// namespace.
func RoleBindingName(role string) string {
	return "kp-" + role
}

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

// Roles returns the sorted set of roles referenced by members.
func Roles(ws *workspacev1alpha1.Workspace) []string {
	seen := map[string]bool{}
	for _, m := range ws.Spec.Members {
		if m.Role == "" {
			continue
		}
		seen[m.Role] = true
	}
	out := make([]string, 0, len(seen))
	for r := range seen {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

var (
	// kubeportReadGroups are all tenant-readable kubeport API groups.
	kubeportReadGroups = []string{
		"devbox.scclabs.dev",
		"train.scclabs.dev",
		"infer.scclabs.dev",
		"rl.scclabs.dev",
		"sandbox.scclabs.dev",
		"storage.scclabs.dev",
		"image.scclabs.dev",
		"catalog.scclabs.dev",
		"gateway.scclabs.dev",
		"metering.scclabs.dev",
		"workspace.scclabs.dev",
	}
	// kubeportWriteGroups are the kubeport API groups members and admins may
	// create, update and delete inside their tenant namespace.
	// gateway.scclabs.dev is split per-resource below: members may manage
	// sshroutes, while networkaccesspolicies are restricted to admins/owners.
	kubeportWriteGroups = []string{
		"devbox.scclabs.dev",
		"train.scclabs.dev",
		"infer.scclabs.dev",
		"rl.scclabs.dev",
		"sandbox.scclabs.dev",
		"storage.scclabs.dev",
		"image.scclabs.dev",
		"catalog.scclabs.dev",
	}
	// safeCoreReadResources are core v1 resources readable by every tenant
	// role. Secrets are deliberately omitted from viewer / group read access.
	safeCoreReadResources = []string{
		"pods",
		"pods/log",
		"services",
		"configmaps",
		"persistentvolumeclaims",
		"events",
		"resourcequotas",
	}
)

func policyRulesForRole(role string) []rbacv1.PolicyRule {
	fileAgentServiceNames := []string{
		fmt.Sprintf("http:%s:%d", wellknown.FileAgentServiceName, wellknown.FileAgentPort),
		wellknown.FileAgentServiceName,
	}
	viewerRules := []rbacv1.PolicyRule{
		{
			APIGroups: kubeportReadGroups,
			Resources: []string{"*"},
			Verbs:     roleVerbs["viewer"],
		},
		{
			APIGroups: []string{""},
			Resources: safeCoreReadResources,
			Verbs:     roleVerbs["viewer"],
		},
		{
			APIGroups:     []string{""},
			Resources:     []string{"services/proxy"},
			ResourceNames: fileAgentServiceNames,
			Verbs:         []string{"get"},
		},
	}

	switch role {
	case "member":
		verbs := roleVerbs["member"]
		return append(viewerRules,
			rbacv1.PolicyRule{
				APIGroups: kubeportWriteGroups,
				Resources: []string{"*"},
				Verbs:     verbs,
			},
			rbacv1.PolicyRule{
				APIGroups: []string{"workspace.scclabs.dev"},
				Resources: []string{"sshkeys"},
				Verbs:     verbs,
			},
			rbacv1.PolicyRule{
				APIGroups: []string{"gateway.scclabs.dev"},
				Resources: []string{"sshroutes", "gatewayroutes"},
				Verbs:     verbs,
			},
			rbacv1.PolicyRule{
				APIGroups: []string{""},
				Resources: []string{"pods/exec", "pods/portforward", "pods/attach"},
				Verbs:     []string{"get", "create"},
			},
			rbacv1.PolicyRule{
				APIGroups:     []string{""},
				Resources:     []string{"services/proxy"},
				ResourceNames: fileAgentServiceNames,
				Verbs:         []string{"get", "create", "update"},
			},
			rbacv1.PolicyRule{
				APIGroups: []string{""},
				Resources: []string{"configmaps"},
				Verbs:     verbs,
			},
		)
	case "admin", "owner":
		verbs := roleVerbs[role]
		// Admins and owners may manage tenant workloads, queues, SSH keys,
		// network access policies and workspace data objects, and delete stuck
		// pods, but may NEVER create raw pods or mutate platform-enforced
		// isolation objects (ResourceQuota, RoleBinding, NetworkPolicy).
		return append(viewerRules,
			rbacv1.PolicyRule{
				APIGroups: kubeportWriteGroups,
				Resources: []string{"*"},
				Verbs:     verbs,
			},
			rbacv1.PolicyRule{
				APIGroups: []string{"workspace.scclabs.dev"},
				Resources: []string{"sshkeys", "queues"},
				Verbs:     verbs,
			},
			rbacv1.PolicyRule{
				APIGroups: []string{"gateway.scclabs.dev"},
				Resources: []string{"sshroutes", "gatewayroutes", "networkaccesspolicies"},
				Verbs:     verbs,
			},
			rbacv1.PolicyRule{
				APIGroups: []string{""},
				Resources: []string{"pods/exec", "pods/portforward", "pods/attach"},
				Verbs:     []string{"get", "create"},
			},
			rbacv1.PolicyRule{
				APIGroups:     []string{""},
				Resources:     []string{"services/proxy"},
				ResourceNames: fileAgentServiceNames,
				Verbs:         []string{"get", "create", "update"},
			},
			rbacv1.PolicyRule{
				APIGroups: []string{""},
				Resources: []string{"pods"},
				Verbs:     []string{"delete"},
			},
			rbacv1.PolicyRule{
				APIGroups: []string{""},
				Resources: []string{"configmaps", "secrets", "persistentvolumeclaims", "services"},
				Verbs:     verbs,
			},
		)
	default:
		return viewerRules
	}
}

// ClusterRole builds the shared role for one membership role.
//
// Roles are cluster-scoped and named after the workspace because a namespace
// binding must reference a role; creating the role in the tenant namespace
// would let a namespace admin edit their own permissions.
func ClusterRole(ws *workspacev1alpha1.Workspace, role string) *rbacv1.ClusterRole {
	return &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name:   RoleName(ws.Name, role),
			Labels: NamespaceLabels(ws),
		},
		Rules: policyRulesForRole(role),
	}
}

// MembersWithRole filters the member list by role.
func MembersWithRole(ws *workspacev1alpha1.Workspace, role string) []string {
	out := make([]string, 0, len(ws.Spec.Members))
	for _, m := range ws.Spec.Members {
		if m.Role == role {
			out = append(out, wellknown.ImpersonationUser(m.Name))
		}
	}
	return out
}

// RoleBinding binds every member of one role into the tenant namespace.
func RoleBinding(ws *workspacev1alpha1.Workspace, role, namespace string) *rbacv1.RoleBinding {
	subjects := make([]rbacv1.Subject, 0, len(ws.Spec.Members))
	for _, m := range ws.Spec.Members {
		if m.Role != role {
			continue
		}
		subjects = append(subjects, rbacv1.Subject{
			Kind:     rbacv1.UserKind,
			APIGroup: rbacv1.GroupName,
			Name:     wellknown.ImpersonationUser(m.Name),
		})
	}
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      RoleBindingName(role),
			Namespace: namespace,
			Labels:    NamespaceLabels(ws),
		},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: RoleName(ws.Name, role)},
		Subjects: subjects,
	}
}

// GroupRoleName is the ClusterRole bound to the tenant's impersonation group.
func GroupRoleName(workspace string) string {
	return RoleName(workspace, "group")
}

// GroupClusterRole is the role kp-apiserver's impersonation group carries.
//
// It exists because kp-apiserver impersonates a group as well as a username,
// and a group with no binding authorizes nothing: `kpctl` reaches the
// cluster as "kubeport:relay" plus "kp:workspace:<ws>", and without this every
// proxied request is 403 even though the per-member bindings next to it look
// right.
//
// The verbs are the viewer set, not the broadest role any member holds. The
// group carries no role information — identity.Principal derives it from the
// workspace alone — so binding it to a write role would hand a viewer the
// member's verbs. What the group establishes is that a caller kp-apiserver already
// authenticated belongs to this tenant and may read inside it; which role that
// caller holds is still decided by the per-user binding, which is the only
// place the member list is consulted.
func GroupClusterRole(ws *workspacev1alpha1.Workspace) *rbacv1.ClusterRole {
	return &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name:   GroupRoleName(ws.Name),
			Labels: NamespaceLabels(ws),
		},
		Rules: policyRulesForRole("viewer"),
	}
}

// GroupRoleBinding binds the tenant's impersonation group into the namespace.
//
// It is always emitted, including for a workspace with no members: the group
// is what kp-apiserver presents, and a tenant namespace that only becomes
// reachable once somebody is listed in the spec would make "kp-apiserver can
// see this workspace" depend on a second reconcile of a different object.
func GroupRoleBinding(ws *workspacev1alpha1.Workspace, namespace string) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      RoleBindingName("group"),
			Namespace: namespace,
			Labels:    NamespaceLabels(ws),
		},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: GroupRoleName(ws.Name)},
		Subjects: []rbacv1.Subject{{
			Kind:     rbacv1.GroupKind,
			APIGroup: rbacv1.GroupName,
			Name:     wellknown.ImpersonationGroup(ws.Name),
		}},
	}
}

// AuthorizedKeys collects every member's SSH public keys.
//
// It is a pure function of the spec so the devbox module can mount the secret
// without reading the Workspace object itself — modules never import each
// other, and the secret is the shared artifact.
func AuthorizedKeys(ws *workspacev1alpha1.Workspace) []string {
	var out []string
	for _, m := range ws.Spec.Members {
		for _, k := range m.SSHPublicKeys {
			if norm, err := NormalizeAuthorizedKey(k); err == nil {
				out = append(out, norm)
			}
		}
	}
	return dedupe(out)
}

// AuthorizedKeysSecret builds the workspace key secret in the tenant namespace.
//
// registered carries the workspace's SSHKey objects: a key registered once via
// kp-apiserver is injected here without being copied into every member's spec.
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
