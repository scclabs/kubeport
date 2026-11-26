/**
 * Role-based access capabilities for the KubePort console.
 *
 * Mirrors the gateway's two-tier authorization model (`pkg/identity/identity.go`):
 *   - `platform_admin`: cluster-wide authority; manages all Workspaces, cluster
 *     infrastructure CRDs, and can switch across any Workspace.
 *   - `user`: workspace-scoped user; manages regular workloads and namespaced
 *     resources (DevBoxes, TrainJobs, InferServices, Sandboxes, Storage,
 *     Models/Datasets, Images, SSH Keys/Routes, Metering) and switches across
 *     permitted Workspaces.
 *
 * All enforcement still lives server-side in `kp-apiserver` and Kubernetes RBAC; this
 * module shapes navigation, scope switchers, and mutation controls so each
 * persona gets a tailored console without hitting preventable 403/400 errors.
 */

import type { Whoami } from "./api";
import type { ResourceDef } from "./resources/definitions";

export type UserRole = "platform_admin" | "user";

export interface RoleCapabilities {
  role: UserRole;
  isPlatformAdmin: boolean;
  isRegularUser: boolean;
  /** Platform Admin: create, edit policy, suspend/resume, and delete Workspaces. */
  canManageWorkspaces: boolean;
  /** Platform Admin: manage user accounts, roles, and workspace assignments. */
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

/** Platform-admin-only cluster infrastructure kinds hidden from regular user sidebars. */
const PLATFORM_ADMIN_ONLY_NAV = new Set([
  "imageregistries",
  "instancetypes",
]);

/** Kinds whose sidebar visibility is elevated to dedicated top-level management views. */
const TOP_LEVEL_MANAGED = new Set(["workspaces", "resourcepools", "instancetypes"]);

export function getRoleCapabilities(whoami?: Whoami): RoleCapabilities {
  const isPlatformAdmin = whoami?.platformAdmin === true;
  const role: UserRole = isPlatformAdmin ? "platform_admin" : "user";

  return {
    role,
    isPlatformAdmin,
    isRegularUser: role === "user",
    canManageWorkspaces: isPlatformAdmin,
    canManageUsers: isPlatformAdmin,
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
  workspaceRoles?: Record<string, string>,
): boolean {
  if (def.id === "workspaces") {
    return caps.canManageWorkspaces;
  }
  if (!def.namespaced) {
    return caps.canManageClusterInfra;
  }
  if (def.id === "usagerecords") {
    return caps.isPlatformAdmin;
  }
  if (caps.isPlatformAdmin) {
    return true;
  }
  if (!workspace) {
    return false;
  }
  const wsRole = workspaceRoles?.[workspace]?.toLowerCase();
  if (wsRole === "viewer") {
    return false;
  }
  if (def.id === "networkaccesspolicies" || def.id === "queues") {
    return wsRole === "owner" || wsRole === "admin";
  }
  return true;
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
  return !PLATFORM_ADMIN_ONLY_NAV.has(resourceId);
}

/** Default cluster tab when entering a cluster surface without an explicit tab. */
export function defaultClusterTab(caps: RoleCapabilities): string {
  return caps.isRegularUser ? "devboxes" : "resourcepools";
}
