/**
 * Role-based access capabilities for the KubePort console.
 *
 * Mirrors the gateway's three-tier authorization model (`pkg/identity/identity.go`):
 *   - `platform_admin` (cluster-admin): cluster-wide authority; manages all
 *     Workspaces, cluster infrastructure CRDs, users, and can switch across any
 *     Workspace.
 *   - `workspace_admin` (workspace-admin): within its permitted Workspaces it
 *     may also manage the admin-writable namespaced kinds (FileServers,
 *     SSHGateways, TokenRateLimitPolicies) that members cannot touch.
 *   - `user` (workspace-member): workspace-scoped user; manages regular workloads
 *     and namespaced resources (DevBoxes, TrainJobs, InferServices, Sandboxes,
 *     Storage, Models/Datasets, Images, Metering) and switches across permitted
 *     Workspaces.
 *
 * All enforcement still lives server-side in `kp-apiserver` and Kubernetes RBAC; this
 * module shapes navigation, scope switchers, and mutation controls so each
 * persona gets a tailored console without hitting preventable 403/400 errors.
 */

import type { Whoami } from "./api";
import type { ResourceDef } from "./resources/definitions";

export type UserRole = "platform_admin" | "workspace_admin" | "user";

export interface RoleCapabilities {
  role: UserRole;
  isPlatformAdmin: boolean;
  isWorkspaceAdmin: boolean;
  isRegularUser: boolean;
  /** Platform Admin: create, edit policy, suspend/resume, and delete Workspaces. */
  canManageWorkspaces: boolean;
  /** Cluster admin: manage API keys, roles, and workspace grants in the registry. */
  canManageUsers: boolean;
  /** Platform Admin: register, configure, enable/disable, and delete managed clusters. */
  canManageClusters: boolean;
  /** Platform Admin: configure per-spec pricing rules for usage statistics. */
  canManagePricing: boolean;
  /**
   * Platform Admin: fund or adjust a workspace or member wallet balance.
   * Spending from a funded wallet is a separate right: workspace owners and
   * admins spend the workspace wallet, any member spends their own.
   */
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

/** Admin-writable namespaced kinds: visible to workspace admins, not members. */
const WORKSPACE_ADMIN_NAV = new Set([
  "fileservers",
  "sshgateways",
  "tokenratelimitpolicies",
  "namespaceregistries",
  "namespaceobservabilities",
  "metricstenants",
]);

/** Kinds whose sidebar visibility is elevated to dedicated top-level management views. */
const TOP_LEVEL_MANAGED = new Set(["workspaces", "resourcepools", "instancetypes"]);

export function getRoleCapabilities(whoami?: Whoami): RoleCapabilities {
  const isPlatformAdmin = whoami?.platformAdmin === true;
  const role: UserRole =
    whoami?.role === "cluster-admin" || isPlatformAdmin
      ? "platform_admin"
      : whoami?.role === "workspace-admin"
        ? "workspace_admin"
        : "user";
  const isWorkspaceAdmin = role === "workspace_admin";

  return {
    role,
    isPlatformAdmin,
    isWorkspaceAdmin,
    isRegularUser: role === "user",
    canManageWorkspaces: isPlatformAdmin,
    // The gateway decides whether the registry is usable here; a platform admin
    // with the registry disabled still gets `false`.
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
  if (def.readOnly) {
    return false;
  }
  if (def.adminOnly) {
    if (!def.namespaced) {
      return caps.canManageClusterInfra;
    }
    // Admin-writable namespaced kinds (FileServer, SSHGateway, rate limits):
    // a workspace admin owns them inside its workspaces, never cluster-wide.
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
