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

package wellknown

import (
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// BuildNamespace returns the per-tenant controlled image build namespace.
// Each tenant gets its own namespace so rootless BuildKit privileges and
// build logs RBAC stay isolated.
func BuildNamespace(workspace string) string {
	return workspace + BuildNamespacePrefix
}

// WorkspaceNamespace returns the primary namespace of a tenant project.
// It mirrors the Workspace object name so kubectl-console navigation stays obvious.
func WorkspaceNamespace(workspace string) string {
	return workspace
}

// ImagePullSecretRef returns a namespaced reference to the shared registry
// pull secret inside the given workspace namespace.
func ImagePullSecretRef(workspace string) string {
	return ImagePullSecretName
}

// DevBoxSystemDiskClaim is the claim holding a dev box's overlay upper layer.
//
// It lives here rather than in the devbox module because it is a cross-module
// contract: devbox writes the claim, and the image module mounts that same
// claim to snapshot a box into an image. A formatted string in both places is
// two owners of one name, which is how a snapshot silently starts exporting an
// empty directory.
func DevBoxSystemDiskClaim(devbox string) string {
	return SanitizeName(devbox) + "-system"
}

// SSHPrincipal is the Kubernetes identity the hub impersonates when acting on
// behalf of a human or agent: "{user}@{tenant}".
func SSHPrincipal(user, tenant string) string {
	return user + "@" + tenant
}

// ImpersonationUser returns the Kubernetes user name a workspace member is
// impersonated as. Roles bind to this name inside the tenant namespace.
func ImpersonationUser(user string) string {
	return user
}

const (
	// PlatformAdminGroup is the RBAC group for cluster-wide platform administrators.
	PlatformAdminGroup = "kp:platform-admin"
	// TenantAdminGroupPrefix prefixes per-tenant delegated admin groups ("kp:tenant-admin:{tenant}").
	TenantAdminGroupPrefix = "kp:tenant-admin:"
)

// ImpersonationGroup is the RBAC group every tenant member belongs to.
func ImpersonationGroup(tenant string) string {
	return "kp:workspace:" + tenant
}

// TenantAdminGroup returns the RBAC group for delegated administrators of a Tenant.
func TenantAdminGroup(tenant string) string {
	return TenantAdminGroupPrefix + tenant
}

// TenantCohortName returns the Kueue Cohort name shared across all Queues
// belonging to Workspaces of the given Tenant.
func TenantCohortName(tenant string) string {
	return "kp-tenant-" + SanitizeName(tenant)
}

// RegistryHost returns the in-cluster image reference prefix of a registry.
func RegistryHost(registry string) string {
	return registry
}

// WorkloadLabels returns the standard label set attached to every workload
// object created on behalf of a tenant.
func WorkloadLabels(workspace, pool, instanceType, workloadKind string) map[string]string {
	return map[string]string{
		LabelWorkspace:    workspace,
		LabelResourcePool: pool,
		LabelInstanceType: instanceType,
		LabelWorkloadKind: workloadKind,
	}
}

// SelectorForWorkspace returns a label selector matching every object of a tenant.
func SelectorForWorkspace(workspace string) metav1.LabelSelector {
	return metav1.LabelSelector{
		MatchLabels: map[string]string{LabelWorkspace: workspace},
	}
}

// SanitizeName lowercases a human string into a DNS-1123 label fragment,
// collapsing every run of disallowed characters to a single dash so that
// generated names (devboxes, builds, claims) are always valid.
func SanitizeName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastDash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}
