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

export interface ClusterOverview {
  cluster: Cluster;
  pods?: { running: number; total: number };
}

export interface VersionInfo {
  version: string;
  agents: number;
}

/** MetricTotal is one billed metric, summed across the fleet. */
export interface MetricTotal {
  metric: string;
  /** Decimal strings, not numbers: a billing total that drifts is a ticket. */
  quantity: string;
  amount?: string;
  currency?: string;
  records: number;
}

/** ClusterMeters is one cluster's share of a usage window. */
export interface ClusterMeters {
  cluster: string;
  error?: string;
  totals?: MetricTotal[];
  recordCount: number;
}

/**
 * UsageTotals is the cross-cluster answer to "what did this tenant consume".
 *
 * `errors` matters as much as `totals`: a total that silently omitted an
 * unreachable cluster would under-bill, so the page has to show them.
 */
export interface UsageTotals {
  workspace?: string;
  from?: string;
  to?: string;
  totals: MetricTotal[];
  clusters: ClusterMeters[];
  errors?: string[];
}

const KEY_STORAGE = "kp.apiKey";
/** API_KEY_EVENT fires after storeKey, so every open view reloads together. */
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

export function subscribeKey(fn: () => void): () => void {
  window.addEventListener(API_KEY_EVENT, fn);
  return () => window.removeEventListener(API_KEY_EVENT, fn);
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

export interface Session {
  token: string;
  expiresAt: string;
  principal: string;
}

/**
 * login exchanges a "name@tenant" password for a session token.
 *
 * The token is the same kind of bearer credential as an API key, so it goes
 * through storeKey like any other and every view picks it up through
 * API_KEY_EVENT. A session expires (12 h by default) while a key does not;
 * the response says when, and the Settings page shows it.
 */
export async function login(user: string, password: string): Promise<Session> {
  const res = await fetch("/api/v1/auth/login", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ user, password }),
  });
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
  const sess = body as Session;
  storeKey(sess.token);
  return sess;
}

/** logout ends the hub-side session (a no-op for a plain API key). */
export async function logout(): Promise<void> {
  const key = storedKey();
  storeKey("");
  if (!key) {
    return;
  }
  try {
    await fetch("/api/v1/auth/logout", {
      method: "POST",
      headers: { Authorization: `Bearer ${key}` },
    });
  } catch {
    /* offline: the local wipe is what matters */
  }
}

/** isSession reports whether the stored credential is a login session. */
export function isSession(key: string = storedKey()): boolean {
  return key.startsWith("kp_sess_");
}

/** AuthMethods is which sign-in routes the hub offers. */
export interface AuthMethods {
  password: boolean;
  oidc: boolean;
}

/**
 * authMethods asks the hub what it can sign people in with.
 *
 * Public by design: a login page cannot need a login to know whether to show
 * one. Failing it must not break the page, so an unreachable hub reads as
 * "password only" and the form still offers to paste a key.
 */
export async function authMethods(): Promise<AuthMethods> {
  const res = await fetch("/api/v1/auth/methods", { headers: { Accept: "application/json" } });
  if (!res.ok) {
    return { password: false, oidc: false };
  }
  const body = (await res.json()) as Partial<AuthMethods>;
  return { password: body.password === true, oidc: body.oidc === true };
}

/**
 * ssoURL is where the browser goes to start single sign-on.
 *
 * A full navigation, not fetch: the hub answers 302 to the identity provider
 * and the provider needs the browser, its cookies and its own login page.
 */
export const ssoURL = "/api/v1/auth/oidc/start";

/**
 * takeSSOToken consumes the credential an SSO callback left in the fragment.
 *
 * The hub redirects to `#/settings?token=kp_sess_…` — the fragment because a
 * browser never sends it to a server, so it stays out of access logs. Reading
 * it here, once, and rewriting the URL without it means a reload or a copied
 * link does not carry the credential.
 */
export function takeSSOToken(): { token?: string; error?: string } {
  const hash = window.location.hash;
  const q = hash.indexOf("?");
  if (q < 0) {
    return {};
  }
  const params = new URLSearchParams(hash.slice(q + 1));
  const token = params.get("token") ?? undefined;
  const error = params.get("error") ?? undefined;
  if (!token && !error) {
    return {};
  }
  params.delete("token");
  params.delete("error");
  const rest = params.toString();
  const clean = hash.slice(0, q) + (rest ? `?${rest}` : "");
  window.history.replaceState(null, "", `${window.location.pathname}${window.location.search}${clean || "#/"}`);
  if (token) {
    storeKey(token);
  }
  return { token, error };
}

/** hubVersion reports the hub build and how many agents are dialled in. */
export function hubVersion(): Promise<VersionInfo> {
  return request<VersionInfo>("/api/v1/version");
}

/** listClusters returns every registered cluster. */
export function listClusters(): Promise<ListResponse<Cluster>> {
  return request<ListResponse<Cluster>>("/api/v1/clusters");
}

export function clusterOverview(name: string): Promise<ClusterOverview> {
  return request<ClusterOverview>(`/api/v1/clusters/${encodeURIComponent(name)}/overview`);
}

/**
 * listKind reads one kind from one cluster, using the header-based routing.
 * When `workspace` is set the hub also accepts `?workspace=`, which is what
 * makes a copied console URL reproducible outside the browser.
 */
export function listKind(
  cluster: string,
  kind: string,
  workspace?: string,
): Promise<ListResponse<ProjectedObject>> {
  const path = `/api/v1/clusters/${encodeURIComponent(cluster)}/kinds/${encodeURIComponent(kind)}`;
  return request<ListResponse<ProjectedObject>>(
    workspace ? `${path}?workspace=${encodeURIComponent(workspace)}` : path,
    workspace,
  );
}

/** workspaceOverview is the per-cluster object counts for one tenant. */
export function workspaceOverview(workspace: string): Promise<WorkspaceOverview> {
  return request<WorkspaceOverview>(`/api/v1/workspaces/${encodeURIComponent(workspace)}/overview`);
}

/**
 * getKind reads one cluster-scoped object by name.
 *
 * The Workspace CRD is the tenant's policy document — members, pools, quota,
 * storage classes — and it lives in exactly one cluster (the one that owns the
 * tenant), so the caller reads it from whichever spoke has it.
 */
export function getKind(cluster: string, kind: string, name: string): Promise<Record<string, unknown>> {
  return request<Record<string, unknown>>(
    `/api/v1/clusters/${encodeURIComponent(cluster)}/kinds/${encodeURIComponent(kind)}/${encodeURIComponent(name)}`,
  );
}

/**
 * usageTotals asks every cluster what this tenant consumed in a window.
 *
 * The hub fans out; the console only renders. `from`/`to` are RFC3339, and an
 * absent window means the hub picks the default one.
 */
export function usageTotals(workspace: string, from?: string, to?: string): Promise<UsageTotals> {
  const q = new URLSearchParams();
  if (workspace) {
    q.set("workspace", workspace);
  }
  if (from) {
    q.set("from", from);
  }
  if (to) {
    q.set("to", to);
  }
  const query = q.toString();
  return request<UsageTotals>(`/api/v1/metering${query ? `?${query}` : ""}`, workspace);
}

/**
 * sandboxExecURL is the WebSocket URL the AICoder drawer dials.
 *
 * The hub does not serve this route yet — the semantic API refuses `exec`
 * with an explicit "use kpctl exec" hint — so the caller treats a failed
 * handshake as the expected state and says so, rather than reconnecting.
 */
export function sandboxExecURL(claim: string, workspace?: string): string {
  const scheme = window.location.protocol === "https:" ? "wss:" : "ws:";
  const path = `/api/v1/sandboxclaims/${encodeURIComponent(claim)}:exec`;
  const query = workspace ? `?workspace=${encodeURIComponent(workspace)}` : "";
  return `${scheme}//${window.location.host}${path}${query}`;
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
