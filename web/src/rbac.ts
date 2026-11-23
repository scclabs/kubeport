/**
 * Role-based access capabilities for the KubePort hub console.
 *
 * Mirrors the hub's three-tier authorization model (`pkg/identity/identity.go`):
 *   - `platform_admin` (Super Admin): cluster-wide authority; manages Tenants,
 *     all Workspaces, cluster infrastructure CRDs, and can switch across any
 *     Tenant and Workspace.
 *   - `tenant_admin` (Tenant Admin): delegated administrator for one or more
 *     Tenants (`whoami.adminTenants`); manages Workspaces under those Tenants,
 *     inspects own Tenant(s) read-only, and switches between administered
 *     Tenants and their Workspaces.
 *   - `user` (Regular User): workspace-scoped user; manages regular workloads
 *     and namespaced resources (DevBoxes, TrainJobs, InferServices, Sandboxes,
 *     Storage, Models/Datasets, Images, SSH Keys/Routes, Metering) and switches
 *     across permitted Workspaces.
 *
 * All enforcement still lives server-side in `kp-hub` and spoke RBAC; this
 * module shapes navigation, scope switchers, and mutation controls so each
 * persona gets a tailored console without hitting preventable 403/400 errors.
 */

import type { Whoami } from "./api";
import type { ResourceDef } from "./resources/definitions";

export type UserRole = "platform_admin" | "tenant_admin" | "user";

export interface RoleCapabilities {
  role: UserRole;
  isPlatformAdmin: boolean;
  isTenantAdmin: boolean;
  isRegularUser: boolean;
  /** Super Admin: create, edit, suspend/resume, and delete Tenants. */
  canManageTenants: boolean;
  /** Super Admin or Tenant Admin: open the Tenants view (read-only for Tenant Admin). */
  canViewTenants: boolean;
  /** Super Admin or Tenant Admin: create, edit policy, suspend/resume, and delete Workspaces. */
  canManageWorkspaces: boolean;
  /** Super Admin or Tenant Admin: manage users within authorized tenant scope. */
  canManageUsers: boolean;
  /** Super Admin: configure per-spec pricing rules for usage statistics. */
  canManagePricing: boolean;
  /** Super Admin: mutate cluster-scoped infrastructure CRDs (pools, flavors, gateways, etc.). */
  canManageClusterInfra: boolean;
  /** Super Admin: may select "All tenants" / "All workspaces" unscoped views. */
  canViewAllScopes: boolean;
  /** Administered tenants declared by the backend (non-empty for Tenant Admins). */
  adminTenants: string[];
  /** Own organizational tenant reported by whoami (if any). */
  homeTenant: string;
}

/** Platform-admin-only cluster infrastructure kinds hidden from regular user sidebars. */
const PLATFORM_ADMIN_ONLY_NAV = new Set(["tenants", "imageregistries", "sshgateways"]);

/** Kinds whose sidebar visibility is elevated to dedicated top-level management views. */
const TOP_LEVEL_MANAGED = new Set(["tenants", "workspaces", "resourcepools"]);

export function getRoleCapabilities(whoami?: Whoami): RoleCapabilities {
  const adminTenants = (whoami?.adminTenants ?? []).filter(Boolean);
  const isPlatformAdmin = whoami?.platformAdmin === true;
  const isTenantAdmin = !isPlatformAdmin && adminTenants.length > 0;
  const role: UserRole = isPlatformAdmin ? "platform_admin" : isTenantAdmin ? "tenant_admin" : "user";

  return {
    role,
    isPlatformAdmin,
    isTenantAdmin,
    isRegularUser: role === "user",
    canManageTenants: isPlatformAdmin,
    canViewTenants: isPlatformAdmin || isTenantAdmin,
    canManageWorkspaces: isPlatformAdmin || isTenantAdmin,
    canManageUsers: isPlatformAdmin || isTenantAdmin,
    canManagePricing: isPlatformAdmin,
    canManageClusterInfra: isPlatformAdmin,
    canViewAllScopes: isPlatformAdmin,
    adminTenants,
    homeTenant: whoami?.tenant?.trim() ?? "",
  };
}

/**
 * Reports whether the current role may create/edit/delete or run write actions
 * on a given Layer 1 CRD kind in the console.
 */
export function canMutateResource(def: ResourceDef, caps: RoleCapabilities): boolean {
  if (def.id === "tenants") {
    return caps.canManageTenants;
  }
  if (def.id === "workspaces") {
    return caps.canManageWorkspaces;
  }
  if (!def.namespaced) {
    return caps.canManageClusterInfra;
  }
  // Namespaced workload & resource CRDs are manageable by every authenticated
  // user within their authorized workspace(s).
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
  if (caps.isTenantAdmin) {
    return resourceId !== "tenants" && resourceId !== "sshgateways";
  }
  // Regular user: keep all namespaced workloads/resources plus read-only
  // catalog/compute references (instancetypes, clusterimages, sharedvolumes, publicdata),
  // hiding cluster-admin infrastructure (tenants, resourcepools, imageregistries, sshgateways).
  return !PLATFORM_ADMIN_ONLY_NAV.has(resourceId) && resourceId !== "resourcepools";
}

/** Default cluster tab when entering a cluster surface without an explicit tab. */
export function defaultClusterTab(caps: RoleCapabilities): string {
  return caps.isRegularUser ? "devboxes" : "resourcepools";
}
