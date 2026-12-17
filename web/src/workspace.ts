/**
 * The selected workspace, remembered per browser.
 *
 * It lives outside the URL as well as inside it because two things need it:
 * the cluster view, which appends it to every namespaced kind listing as
 * `?workspace=`, and the terminal drawer, which scopes a claim lookup to the
 * same workspace. localStorage keeps the choice across reloads; the custom
 * event keeps two open tabs — or two components in this one — in agreement
 * without a store.
 */

export const WORKSPACE_STORAGE = "kp.workspace";
export const WORKSPACE_EVENT = "kp:workspace-changed";

export function storedWorkspace(): string {
  try {
    return localStorage.getItem(WORKSPACE_STORAGE) ?? "";
  } catch {
    // Private window: the selector still works for this page, it just forgets.
    return "";
  }
}

export function storeWorkspace(workspace: string): void {
  try {
    if (workspace) {
      localStorage.setItem(WORKSPACE_STORAGE, workspace);
    } else {
      localStorage.removeItem(WORKSPACE_STORAGE);
    }
  } catch {
    /* storage unavailable; nothing to persist */
  }
  window.dispatchEvent(new CustomEvent(WORKSPACE_EVENT, { detail: workspace }));
}

/**
 * subscribeWorkspace calls back whenever any component or tab changes the
 * selection, and returns the unsubscribe function an effect needs.
 */
export function subscribeWorkspace(fn: (workspace: string) => void): () => void {
  const local = (ev: Event) => {
    fn(typeof (ev as CustomEvent<string>).detail === "string" ? (ev as CustomEvent<string>).detail : storedWorkspace());
  };
  const other = (ev: StorageEvent) => {
    if (ev.key === WORKSPACE_STORAGE) {
      fn(ev.newValue ?? "");
    }
  };
  window.addEventListener(WORKSPACE_EVENT, local);
  window.addEventListener("storage", other);
  return () => {
    window.removeEventListener(WORKSPACE_EVENT, local);
    window.removeEventListener("storage", other);
  };
}

/** normalizeWorkspace trims and rejects names that cannot be a Kubernetes namespace. */
export function normalizeWorkspace(raw: string): string {
  const value = raw.trim();
  if (!value) {
    return "";
  }
  if (!/^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(value)) {
    return "";
  }
  return value;
}

export interface ScopeIdentity {
  platformAdmin?: boolean;
  isClusterAdmin?: boolean;
  workspaces?: string[];
}

/**
 * Reports whether an overview failure indicates a stale or inaccessible
 * workspace scope (400/403/404) rather than an auth (401) or transport error.
 */
export function isRecoverableWorkspaceError(err: unknown): boolean {
  if (!err || typeof err !== "object" || !("status" in err)) {
    return false;
  }
  const status = (err as { status?: unknown }).status;
  return status === 400 || status === 403 || status === 404;
}

/**
 * Picks the initial workspace scope for an overview request.
 *
 * Cluster admins keep their remembered workspace (or "" for all workspaces)
 * until the cluster reports it missing/inaccessible. Workspace-scoped callers
 * are clamped to an allowed workspace so a stale workspace remembered from
 * another cluster or account never blocks login.
 */
export function resolveInitialOverviewScope(
  remembered: string,
  who?: ScopeIdentity,
): string {
  const scope = remembered.trim();
  const isAdmin = Boolean(who?.platformAdmin || who?.isClusterAdmin);
  if (!who || isAdmin) {
    return scope;
  }
  const allowed = (who.workspaces ?? []).filter(Boolean);
  if (allowed.length === 0) {
    return "";
  }
  if (scope && allowed.includes(scope)) {
    return scope;
  }
  return allowed[0];
}

/**
 * Computes a fallback workspace scope when `getOverview(attemptedScope)` fails
 * with a stale or inaccessible workspace error (400/403/404). Returns
 * `undefined` when no fallback can help.
 */
export function fallbackOverviewScope(
  attemptedScope: string,
  err: unknown,
  who?: ScopeIdentity,
): string | undefined {
  if (!attemptedScope || !isRecoverableWorkspaceError(err)) {
    return undefined;
  }
  const isAdmin = Boolean(who?.platformAdmin || who?.isClusterAdmin);
  if (!who || isAdmin) {
    return "";
  }
  const allowed = (who.workspaces ?? []).filter(Boolean);
  return allowed.find((ns) => ns !== attemptedScope);
}
