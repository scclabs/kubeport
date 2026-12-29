/**
 * Role-based access capabilities for the KubePort console.
 *
 * Mirrors the gateway's four-tier authorization model (`pkg/identity/identity.go`)
 * aligned with the `workspace` subproject (`workspace-managers` + `workspace-accounts`):
 *   - `platform_admin` (`cluster-admin` / Tier-1 `workspace-managers`):
 *     cluster-wide authority; manages Workspaces, WorkspaceTemplates, ResourcePools,
 *     InstanceTypes, cluster catalogs, and can view all namespaces.
 *   - `workspace_admin` (`workspace-admin` / workspace access role `admin`):
 *     within its permitted namespace(s), manages both workloads and admin-writable
 *     namespaced kinds (FileServer, SSHGateway, HTTPAccessPolicy, EgressProxy,
 *     ModelSyncJob, MetricsTenant, MetricsView).
 *   - `user` (`workspace-member` / workspace access role `runner` or `edit`):
 *     within its permitted namespace(s), manages workloads, storage, SSH routes,
 *     and model routing.
 *   - `viewer` (`workspace-viewer` / workspace access role `view`):
 *     strictly read-only inside its permitted namespace(s); may inspect objects,
 *     events, `:diagnose`, and `:logs`, but cannot create/patch/delete or `:exec`.
 */

import type { ClusterCapabilities, Whoami } from "./api";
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
  /** Cluster admin: access administration workbench and workspace credentials. */
  canManageUsers: boolean;
  /** Platform Admin: manage cluster-level settings. */
  canManageClusters: boolean;
  /** Platform Admin: mutate cluster-scoped infrastructure CRDs (pools, flavors, gateways, etc.). */
  canManageClusterInfra: boolean;
  /** Platform Admin: may select "All workspaces" unscoped views. */
  canViewAllScopes: boolean;
}

/** Cluster-scoped infrastructure kinds hidden from every non-cluster-admin sidebar. */
const PLATFORM_ADMIN_ONLY_NAV = new Set([
  "imageprewarms",
  "devboxtemplates",
  "clusterinferenceflavors",
  "sshgatewayclasses",
  "workspaces",
  "workspacetemplates",
  "resourcepools",
  "instancetypes",
  "clustermodels",
  "clustermodelpools",
  "modelwarmups",
  "clusterdatasets",
  "clusterdatasetpools",
  "resourcemeters",
]);

/** Admin-writable namespaced kinds: editable by workspace admins, read-only for members/viewers. */
const WORKSPACE_ADMIN_NAV = new Set([
  "fileservers",
  "egressproxies",
  "httpaccesspolicies",
  "sshgateways",
  "sshaccesspolicies",
  "sshreferencegrants",
  "modelsyncjobs",
  "metricstenants",
  "metricsviews",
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
  return caps.isPlatformAdmin ? "resourcepools" : "devboxes";
}

/**
 * Maps each whitelisted console resource id to the `/v1/capabilities` module
 * and/or feature key that enables it on the cluster.
 */
const RESOURCE_CAPABILITY_REQUIREMENT: Record<
  string,
  { module?: string; feature?: string; orFeature?: string }
> = {
  persistentvolumeclaims: { feature: "volumes" },
  httpaccesspolicies: { module: "gateway-authz", feature: "gatewayAuthz" },
  clusterdatasetpools: { module: "datadock", feature: "datasets" },
  clusterdatasets: { module: "datadock", feature: "datasets" },
  datasets: { module: "datadock", feature: "datasets" },
  devboxes: { module: "devbox", feature: "devboxes" },
  devboxcommits: { module: "devbox", feature: "devboxes" },
  devboxoperations: { module: "devbox", feature: "devboxes" },
  devboxtemplates: { module: "devbox", feature: "devboxes" },
  imageprewarms: { module: "devbox", feature: "devboxes" },
  egressproxies: { module: "egress-proxy", feature: "egressProxies" },
  fileservers: { module: "fileserver", feature: "fileSession" },
  // Keep Image Center reachable when Harbor is configured even if imgbuild operator is absent.
  imagebuilds: { module: "imgbuild", feature: "imageBuilds", orFeature: "images" },
  clusterinferenceflavors: { module: "inference", feature: "inferences" },
  inferencedeployments: { module: "inference", feature: "inferences" },
  inferenceroutes: { module: "inference", feature: "inferences" },
  resourcemeters: { module: "metering", feature: "usage" },
  resourceusages: { module: "metering", feature: "usage" },
  resourceusagesummaries: { module: "metering", feature: "usage" },
  clustermodelpools: { module: "modeldock", feature: "models" },
  clustermodels: { module: "modeldock", feature: "models" },
  models: { module: "modeldock", feature: "models" },
  modelsyncjobs: { module: "modeldock", feature: "models" },
  modelwarmups: { module: "modeldock", feature: "models" },
  metricstenants: { module: "observability", feature: "observability" },
  metricsviews: { module: "observability", feature: "observability" },
  tenantalertrules: { module: "observability", feature: "observability" },
  sshaccesspolicies: { module: "sshgw", feature: "sshRoutes" },
  sshgatewayclasses: { module: "sshgw", feature: "sshRoutes" },
  sshgateways: { module: "sshgw", feature: "sshRoutes" },
  sshreferencegrants: { module: "sshgw", feature: "sshRoutes" },
  sshroutes: { module: "sshgw", feature: "sshRoutes" },
  traintasks: { module: "training", feature: "trainTasks" },
  trashedvolumes: { module: "voltrash", feature: "volumeTrash" },
  instancetypes: { module: "workspace", feature: "instanceTypes" },
  resourcepools: { module: "workspace", feature: "workspaces" },
  workspaces: { module: "workspace", feature: "workspaces" },
  workspacetemplates: { module: "workspace", feature: "workspaces" },
};

/**
 * Reports whether a cluster feature is enabled according to `/v1/capabilities`.
 * Defaults to `true` before capabilities have loaded so UI does not flicker.
 */
export function isClusterFeatureEnabled(
  feature: string,
  clusterCaps?: ClusterCapabilities,
): boolean {
  if (!clusterCaps) return true;
  if (feature in clusterCaps.features) {
    return Boolean(clusterCaps.features[feature]);
  }
  if (feature in clusterCaps.modules) {
    return Boolean(clusterCaps.modules[feature]);
  }
  return true;
}

/**
 * Reports whether a whitelisted resource is available on the connected cluster.
 */
export function isResourceEnabledByCluster(
  resourceId: string,
  clusterCaps?: ClusterCapabilities,
): boolean {
  if (!clusterCaps) return true;
  const req = RESOURCE_CAPABILITY_REQUIREMENT[resourceId];
  if (!req) return true;
  if (req.orFeature && clusterCaps.features[req.orFeature] === true) {
    return true;
  }
  if (req.feature && req.feature in clusterCaps.features) {
    return Boolean(clusterCaps.features[req.feature]);
  }
  if (req.module && req.module in clusterCaps.modules) {
    return Boolean(clusterCaps.modules[req.module]);
  }
  return true;
}

/** Combined RBAC + cluster-capability visibility check for navigation & tabs. */
export function isResourceAvailable(
  resourceId: string,
  roleCaps: RoleCapabilities,
  clusterCaps?: ClusterCapabilities,
): boolean {
  return isResourceTabVisible(resourceId, roleCaps) && isResourceEnabledByCluster(resourceId, clusterCaps);
}
