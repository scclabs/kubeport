/**
 * The props every page receives from the shell.
 *
 * Kept apart from `App.tsx` so a view imports types without importing the
 * shell that mounts it — a cycle the bundler would tolerate but a reader would
 * not.
 */

import type { Cluster, VersionInfo, Whoami } from "./api";
import type { Route } from "./router";

export interface Fleet {
  clusters: Cluster[];
  version?: VersionInfo;
  whoami?: Whoami;
  workspaces: string[];
  error?: string;
  /** True when a stored credential was sent and rejected with HTTP 401. */
  authRejected?: boolean;
  reload: () => void;
}

export interface ViewProps {
  route: Route;
  fleet: Fleet;
  /** The tenant selector in the top bar, mirrored into `?workspace=`. */
  workspace: string;
  setWorkspace: (workspace: string) => void;
}
