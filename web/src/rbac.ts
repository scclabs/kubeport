/**
 * Role-based access capabilities for the KubePort console.
 *
 * Mirrors the gateway's four-tier authorization model (`pkg/identity/identity.go`)
 * aligned with the `workspace` subproject (`workspace-managers` + `NamespaceAccess`):
 *   - `platform_admin` (`cluster-admin` / Tier-1 `workspace-managers`):
 *     cluster-wide authority; manages Workspaces, NamespaceAccess, ResourcePools,
 *     InstanceTypes, cluster catalogs, and can view all namespaces.
 *   - `workspace_admin` (`workspace-admin` / `NamespaceAccess` role `admin`):
 *     within its permitted namespace(s), manages both workloads and admin-writable
 *     namespaced kinds (FileServer, SSHGateway, TokenRateLimitPolicy,
 *     NamespaceRegistry, NamespaceObservability, MetricsTenant).
 *   - `user` (`workspace-member` / `NamespaceAccess` role `runner`):
 *     within its permitted namespace(s), manages workloads, storage, SSH routes,
 *     and model routing.
 *   - `viewer` (`workspace-viewer` / `NamespaceAccess` role `view`):
 *     strictly read-only inside its permitted namespace(s); may inspect objects,
 *     events, `:diagnose`, and `:logs`, but cannot create/patch/delete or `:exec`.
 */

import type { Whoami } from "./api";
import type { ResourceDef } from "./resources/definitions";

export type UserRole = "platform_admin" | "workspace_admin" | "user" | "viewer";

export interface RoleCapabilities {
  role: UserRole;
  isPlatformAdmin: boolean;
  isWorkspaceAdmin: boolean;
  isRegularUser: boolean;
  isWorkspaceViewer: boolean;
  /** Platform Admin: create, edit policy, suspend/resume, and delete Workspaces. */
  canManageWorkspaces: boolean;
  /** Cluster admin: manage NamespaceAccess CRDs and workspace credentials. */
  canManageUsers: boolean;
  /** Platform Admin: manage cluster-level settings. */
  canManageClusters: boolean;
  /** Platform Admin: configure per-spec pricing rules for usage statistics. */
  canManagePricing: boolean;
  /** Platform Admin: fund or adjust reference budgets. */
  canFundWallets: boolean;
  /** Platform Admin: mutate cluster-scoped infrastructure CRDs (pools, flavors, gateways, etc.). */
  canManageClusterInfra: boolean;
  /** Platform Admin: may select "All workspaces" unscoped views. */
  canViewAllScopes: boolean;
}

/** Cluster-scoped infrastructure kinds hidden from every non-cluster-admin sidebar. */
const PLATFORM_ADMIN_ONLY_NAV = new Set([
  "imageprewarms",
  "sshgatewayclasses",
  "workspaces",
  "namespacenetworks",
  "namespacequotas",
  "namespaceaccesses",
  "resourcepools",
  "instancetypes",
  "clustermodels",
  "clustermodelpools",
  "clusterdatasets",
  "clusterdatasetpools",
]);

/** Admin-writable namespaced kinds: editable by workspace admins, read-only for members/viewers. */
const WORKSPACE_ADMIN_NAV = new Set([
  "fileservers",
  "sshgateways",
  "tokenratelimitpolicies",
  "namespaceregistries",
  "namespaceobservabilities",
  "metricstenants",
]);

/** Kinds whose sidebar visibility is handled via dedicated groups. */
const TOP_LEVEL_MANAGED = new Set(["workspaces", "resourcepools", "instancetypes"]);

export function getRoleCapabilities(whoami?: Whoami): RoleCapabilities {
  const isPlatformAdmin = whoami?.platformAdmin === true || whoami?.isClusterAdmin === true;
  const role: UserRole =
    whoami?.role === "cluster-admin" || isPlatformAdmin
      ? "platform_admin"
      : whoami?.role === "workspace-admin"
        ? "workspace_admin"
        : whoami?.role === "workspace-viewer"
          ? "viewer"
          : "user";
  const isWorkspaceAdmin = role === "workspace_admin";
  const isWorkspaceViewer = role === "viewer";

  return {
    role,
    isPlatformAdmin,
    isWorkspaceAdmin,
    isRegularUser: role === "user" || role === "viewer",
    isWorkspaceViewer,
    canManageWorkspaces: isPlatformAdmin,
    canManageUsers: whoami?.canManageUsers ?? isPlatformAdmin,
    canManageClusters: isPlatformAdmin,
    canManagePricing: isPlatformAdmin,
    canFundWallets: isPlatformAdmin,
    canManageClusterInfra: isPlatformAdmin,
    canViewAllScopes: isPlatformAdmin,
  };
}

/**
 * Reports whether the current role may create/edit/delete or run write actions
 * on a given CRD kind in the console.
 */
export function canMutateResource(
  def: ResourceDef,
  caps: RoleCapabilities,
  workspace?: string,
): boolean {
  if (def.readOnly || caps.isWorkspaceViewer) {
    return false;
  }
  if (def.adminOnly) {
    if (!def.namespaced) {
      return caps.canManageClusterInfra;
    }
    return caps.isPlatformAdmin || (caps.isWorkspaceAdmin && Boolean(workspace));
  }
  if (!def.namespaced) {
    return caps.canManageClusterInfra;
  }
  if (caps.isPlatformAdmin) {
    return true;
  }
  return Boolean(workspace);
}

/**
 * Reports whether a resource kind should appear inside the categorized sidebar
 * navigation for the given role.
 */
export function isSidebarResourceVisible(def: ResourceDef, caps: RoleCapabilities): boolean {
  if (TOP_LEVEL_MANAGED.has(def.id)) {
    return false;
  }
  return isResourceTabVisible(def.id, caps);
}

/**
 * Reports whether a resource tab ID is accessible for the given role inside
 * grouped in-page sub-tabs and navigation drawers.
 */
export function isResourceTabVisible(resourceId: string, caps: RoleCapabilities): boolean {
  if (caps.isPlatformAdmin) {
    return true;
  }
  if (PLATFORM_ADMIN_ONLY_NAV.has(resourceId)) {
    return false;
  }
  if (WORKSPACE_ADMIN_NAV.has(resourceId)) {
    return caps.isWorkspaceAdmin;
  }
  return true;
}

/** Default cluster tab when entering a cluster surface without an explicit tab. */
export function defaultClusterTab(caps: RoleCapabilities): string {
  return caps.isRegularUser ? "devboxes" : "resourcepools";
}
