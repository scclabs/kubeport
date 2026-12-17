/**
 * The props every page receives from the shell.
 *
 * Kept apart from `App.tsx` so a view imports types without importing the
 * shell that mounts it — a cycle the bundler would tolerate but a reader would
 * not.
 */

import type {
  Cluster,
  ClusterCapabilities,
  ClusterOverviewItem,
  ManagedCluster,
  VersionInfo,
  Whoami,
} from "./api";
import type { Route } from "./router";
import type { RoleCapabilities } from "./rbac";

export interface WorkspaceSummary {
  name: string;
  displayName?: string;
  suspended?: boolean;
  clusters?: string[];
}

export interface Telemetry {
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
  cluster?: Cluster;
  clusters?: ManagedCluster[];
  overviewClusters?: ClusterOverviewItem[];
  version?: VersionInfo;
  whoami?: Whoami;
  capabilities: RoleCapabilities;
  /** Live cluster operator modules, features, and platform defaults from `/v1/capabilities`. */
  clusterCapabilities?: ClusterCapabilities;
  /** Read-only summary of the active workspace returned by `/v1/overview?namespace=...`. */
  workspaceSummary?: Record<string, unknown>;
  /** All workspaces accessible to the current user. */
  allWorkspaces: WorkspaceSummary[];
  /** Workspace names currently in scope. */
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
  /** Active workspace scope, mirrored into `?workspace=`. */
  workspace: string;
  setWorkspace: (workspace: string) => void;
}
