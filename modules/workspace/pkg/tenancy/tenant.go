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

package tenancy

import (
	"fmt"
	"slices"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// TenantAdminRoleName returns the ClusterRole name granted to delegated
// administrators of one Tenant.
func TenantAdminRoleName(tenant string) string {
	return fmt.Sprintf("kp-tenant-%s-admin", wellknown.SanitizeName(tenant))
}

// TenantLabels are the standard labels attached to every Tenant-owned RBAC object.
func TenantLabels(t *workspacev1alpha1.Tenant) map[string]string {
	return map[string]string{
		wellknown.LabelTenant:          t.Name,
		"app.kubernetes.io/part-of":    "kubeport",
		"app.kubernetes.io/managed-by": "kubeport",
	}
}

// TenantAdminClusterRole builds the delegated ClusterRole for a Tenant's
// administrators.
//
// Security boundary:
//   - Read-only (`get`, `watch`) on their own Tenant (`resourceNames: [t.Name]`):
//     a Tenant Admin can inspect quotas and status, but may NEVER edit their own
//     quota, allowedResourcePools, or suspend flag.
//   - Read-only discovery on shared cluster catalog/capacity resources
//     (ResourcePools, InstanceTypes, ClusterImages, ImageRegistries,
//     SharedVolumes, PublicData).
//   - Workspace CRUD is permitted here and scoped to `spec.tenant == t.Name`
//     by the Hub gateway; inside each owned Workspace namespace,
//     WorkspaceReconciler additionally binds `kp-tenant-admin` to the workspace
//     admin role so Tenant Admins can manage workloads/queues/SSH keys without
//     holding cluster-wide platform-admin rights.
func TenantAdminClusterRole(t *workspacev1alpha1.Tenant) *rbacv1.ClusterRole {
	return &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name:   TenantAdminRoleName(t.Name),
			Labels: TenantLabels(t),
		},
		Rules: []rbacv1.PolicyRule{
			{
				APIGroups:     []string{wellknown.GroupWorkspace},
				Resources:     []string{"tenants"},
				ResourceNames: []string{t.Name},
				Verbs:         []string{"get", "watch"},
			},
			{
				APIGroups: []string{wellknown.GroupWorkspace},
				Resources: []string{"workspaces"},
				Verbs:     []string{"get", "list", "watch", "create", "update", "patch", "delete"},
			},
			{
				APIGroups: []string{wellknown.GroupWorkspace},
				Resources: []string{"resourcepools", "instancetypes"},
				Verbs:     []string{"get", "list", "watch"},
			},
			{
				APIGroups: []string{wellknown.GroupImage},
				Resources: []string{"clusterimages", "imageregistries"},
				Verbs:     []string{"get", "list", "watch"},
			},
			{
				APIGroups: []string{wellknown.GroupStorage},
				Resources: []string{"sharedvolumes", "publicdata"},
				Verbs:     []string{"get", "list", "watch"},
			},
		},
	}
}

// TenantAdminSubjects builds the RBAC subjects for a Tenant's delegated
// administrators: always includes the `kp:tenant-admin:{tenant}` group plus any
// explicit login identities declared in `spec.admins`.
func TenantAdminSubjects(tenantName string, admins []string) []rbacv1.Subject {
	subjects := []rbacv1.Subject{{
		Kind:     rbacv1.GroupKind,
		APIGroup: rbacv1.GroupName,
		Name:     wellknown.TenantAdminGroup(tenantName),
	}}
	seen := map[string]bool{}
	for _, raw := range admins {
		admin := strings.TrimSpace(raw)
		if admin == "" || seen[admin] {
			continue
		}
		seen[admin] = true
		subjects = append(subjects, rbacv1.Subject{
			Kind:     rbacv1.UserKind,
			APIGroup: rbacv1.GroupName,
			Name:     wellknown.ImpersonationUser(admin),
		})
	}
	return subjects
}

// TenantAdminClusterRoleBinding binds the Tenant's delegated admins to
// TenantAdminClusterRole.
func TenantAdminClusterRoleBinding(t *workspacev1alpha1.Tenant) *rbacv1.ClusterRoleBinding {
	return &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:   TenantAdminRoleName(t.Name),
			Labels: TenantLabels(t),
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     TenantAdminRoleName(t.Name),
		},
		Subjects: TenantAdminSubjects(t.Name, t.Spec.Admins),
	}
}

// TenantAdminWorkspaceRoleBinding binds a Tenant's delegated administrators as
// workspace admins inside one owned Workspace namespace.
func TenantAdminWorkspaceRoleBinding(ws *workspacev1alpha1.Workspace, t *workspacev1alpha1.Tenant, namespace string) *rbacv1.RoleBinding {
	var admins []string
	if t != nil {
		admins = t.Spec.Admins
	}
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      RoleBindingName("tenant-admin"),
			Namespace: namespace,
			Labels:    NamespaceLabels(ws),
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     RoleName(ws.Name, "admin"),
		},
		Subjects: TenantAdminSubjects(ws.Spec.Tenant, admins),
	}
}

// EffectiveSuspend reports whether a Workspace is effectively suspended either
// directly (`ws.Spec.Suspend`) or via its owning Tenant (`t.Spec.Suspend`).
func EffectiveSuspend(ws *workspacev1alpha1.Workspace, t *workspacev1alpha1.Tenant) bool {
	if ws != nil && ws.Spec.Suspend {
		return true
	}
	return t != nil && t.Spec.Suspend
}

// ValidateWorkspaceAgainstTenant checks that a Workspace's requested resource
// and storage pools stay within its owning Tenant's allow-lists.
func ValidateWorkspaceAgainstTenant(ws *workspacev1alpha1.Workspace, t *workspacev1alpha1.Tenant) error {
	if ws == nil || t == nil {
		return nil
	}
	if len(t.Spec.AllowedResourcePools) > 0 {
		for _, pool := range ws.Spec.ResourcePools {
			if !slices.Contains(t.Spec.AllowedResourcePools, pool) {
				return fmt.Errorf("resourcePool %q is not allowed by tenant %q (allowed: %s)",
					pool, t.Name, strings.Join(t.Spec.AllowedResourcePools, ", "))
			}
		}
	}
	if len(t.Spec.AllowedStoragePools) > 0 {
		for _, sp := range ws.Spec.StoragePools {
			if !slices.Contains(t.Spec.AllowedStoragePools, sp) {
				return fmt.Errorf("storagePool %q is not allowed by tenant %q (allowed: %s)",
					sp, t.Name, strings.Join(t.Spec.AllowedStoragePools, ", "))
			}
		}
	}
	return nil
}

// TenantPhase projects a Tenant spec plus readiness into a status phase.
func TenantPhase(t *workspacev1alpha1.Tenant, ready bool) string {
	if t.Spec.Suspend {
		return "Suspended"
	}
	if !ready {
		return wellknown.PhasePending
	}
	return "Active"
}
