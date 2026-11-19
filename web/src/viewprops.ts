/**
 * The props every page receives from the shell.
 *
 * Kept apart from `App.tsx` so a view imports types without importing the
 * shell that mounts it — a cycle the bundler would tolerate but a reader would
 * not.
 */

import type { Cluster, VersionInfo } from "./api";
import type { Route } from "./router";

export interface Fleet {
  clusters: Cluster[];
  version?: VersionInfo;
  error?: string;
  reload: () => void;
}

export interface ViewProps {
  route: Route;
  fleet: Fleet;
  /** The tenant selector in the top bar, mirrored into `?workspace=`. */
  workspace: string;
  setWorkspace: (workspace: string) => void;
}
