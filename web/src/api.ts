/**
 * The kp-hub semantic API client.
 *
 * It talks to the same endpoints `kpctl` uses, with the same bearer token, so
 * the console can never show something the CLI disagrees with. Two deliberate
 * choices:
 *
 *   - The key lives in localStorage, not a cookie. The hub serves the console
 *     from the same origin as the API, so a cookie would be ambient authority
 *     for every cross-site request; a header the page attaches itself is not.
 *   - Errors are the hub's structured shape (`code`, `message`, `hint`,
 *     `retryable`) all the way to the view, so a failure renders as an
 *     actionable sentence instead of "HTTP 502".
 */

export interface APIErrorBody {
  code: string;
  message: string;
  hint?: string;
  retryable?: boolean;
}

export class APIError extends Error {
  code: string;
  hint?: string;
  retryable: boolean;
  status: number;

  constructor(status: number, body: APIErrorBody | null) {
    super(body?.message ?? `request failed with HTTP ${status}`);
    this.name = "APIError";
    this.status = status;
    this.code = body?.code ?? `HTTP_${status}`;
    this.hint = body?.hint;
    this.retryable = body?.retryable ?? status >= 500;
  }
}

export interface Cluster {
  name: string;
  displayName: string;
  region: string;
  connectMode: "Tunnel" | "Direct" | string;
  phase: string;
  kubernetesVersion?: string;
  enabledCapabilities?: string[];
  ready: boolean;
  agentConnected?: boolean;
}

export interface ListResponse<T> {
  items: T[];
  total: number;
}

export interface ProjectedObject {
  kind: string;
  name: string;
  namespace?: string;
  createdAt?: string;
  labels?: Record<string, string>;
  phase?: string;
  status?: Record<string, unknown>;
}

export interface WorkspaceOverview {
  workspace: string;
  namespace: string;
  clusters: Array<{
    cluster: string;
    ready: boolean;
    objects?: Record<string, number>;
    error?: string;
  }>;
}

const KEY_STORAGE = "kp.apiKey";
export const API_KEY_EVENT = "kp:api-key-changed";

export function storedKey(): string {
  try {
    return localStorage.getItem(KEY_STORAGE) ?? "";
  } catch {
    // A private window or blocked storage: the console still works, it just
    // forgets the key after a reload.
    return "";
  }
}

export function storeKey(key: string): void {
  try {
    if (key) {
      localStorage.setItem(KEY_STORAGE, key);
    } else {
      localStorage.removeItem(KEY_STORAGE);
    }
  } catch {
    /* storage unavailable; nothing to persist */
  }
  window.dispatchEvent(new CustomEvent(API_KEY_EVENT));
}

async function request<T>(path: string, workspace?: string): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  const key = storedKey();
  if (key) {
    headers.Authorization = `Bearer ${key}`;
  }
  if (workspace) {
    headers["X-Kubeport-Workspace"] = workspace;
  }

  const res = await fetch(path, { headers });
  const text = await res.text();
  let body: unknown = null;
  if (text) {
    try {
      body = JSON.parse(text);
    } catch {
      body = null;
    }
  }
  if (!res.ok) {
    throw new APIError(res.status, (body as APIErrorBody | null) ?? null);
  }
  return body as T;
}

/** listClusters returns every registered cluster. */
export function listClusters(): Promise<ListResponse<Cluster>> {
  return request<ListResponse<Cluster>>("/api/v1/clusters");
}

export interface ClusterOverview {
  cluster: Cluster;
  pods?: { running: number; total: number };
}

export function clusterOverview(name: string): Promise<ClusterOverview> {
  return request<ClusterOverview>(`/api/v1/clusters/${encodeURIComponent(name)}/overview`);
}

/** listKind reads one kind from one cluster, using the header-based routing. */
export function listKind(
  cluster: string,
  kind: string,
  workspace?: string,
): Promise<ListResponse<ProjectedObject>> {
  return request<ListResponse<ProjectedObject>>(
    `/api/v1/clusters/${encodeURIComponent(cluster)}/kinds/${encodeURIComponent(kind)}`,
    workspace,
  );
}

export function workspaceOverview(workspace: string): Promise<WorkspaceOverview> {
  return request<WorkspaceOverview>(`/api/v1/workspaces/${encodeURIComponent(workspace)}/overview`);
}

export interface VersionInfo {
  version: string;
  agents: number;
}

export function hubVersion(): Promise<VersionInfo> {
  return request<VersionInfo>("/api/v1/version");
}

/** describe renders an unknown thrown value as a sentence for the UI. */
export function describe(err: unknown): { message: string; hint?: string; code: string } {
  if (err instanceof APIError) {
    return { message: err.message, hint: err.hint, code: err.code };
  }
  if (err instanceof Error) {
    return {
      message: err.message,
      code: "NETWORK",
      hint: "check that the hub is reachable from this browser",
    };
  }
  return { message: String(err), code: "UNKNOWN" };
}
