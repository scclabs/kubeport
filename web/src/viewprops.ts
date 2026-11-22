/**
 * The props every page receives from the shell.
 *
 * Kept apart from `App.tsx` so a view imports types without importing the
 * shell that mounts it — a cycle the bundler would tolerate but a reader would
 * not.
 */

import type { Cluster, VersionInfo, Whoami } from "./api";
import type { Route } from "./router";
import type { RoleCapabilities } from "./rbac";

export interface TenantSummary {
  name: string;
  displayName?: string;
  suspended?: boolean;
  workspaceCount?: number;
}

export interface WorkspaceSummary {
  name: string;
  displayName?: string;
  tenant?: string;
  suspended?: boolean;
}

export interface Telemetry {
  cluster?: string;
  podsRunning?: number;
  podsTotal?: number;
  gpusUsed?: number;
  gpusTotal?: number;
  nodes?: number;
  poolCount?: number;
  paused: boolean;
  togglePause: () => void;
}

export interface ShellControls {
  sidebarOpen: boolean;
  toggleSidebar: () => void;
  openTerminal: () => void;
  openCommandPalette: () => void;
  setStatusText: (text: string) => void;
}

export interface Fleet {
  clusters: Cluster[];
  version?: VersionInfo;
  whoami?: Whoami;
  capabilities: RoleCapabilities;
  /** Tenants visible/switchable for the current role. */
  tenants: TenantSummary[];
  /** All workspaces accessible to the current user (before active-tenant filtering). */
  allWorkspaces: WorkspaceSummary[];
  /** Workspace names currently in scope (filtered by active tenant when set). */
  workspaces: string[];
  error?: string;
  /** True when a stored credential was sent and rejected with HTTP 401. */
  authRejected?: boolean;
  telemetry: Telemetry;
  shell: ShellControls;
  reload: () => void;
}

export interface ViewProps {
  route: Route;
  fleet: Fleet;
  /** Active tenant filter (Super Admin: "" = all; Tenant Admin: active administered tenant). */
  tenant: string;
  setTenant: (tenant: string) => void;
  /** Active workspace scope, mirrored into `?workspace=`. */
  workspace: string;
  setWorkspace: (workspace: string) => void;
}

