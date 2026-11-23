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
  connectMode: "Tunnel" | "Direct" | "Local" | string;
  phase: string;
  kubernetesVersion?: string;
  enabledCapabilities?: string[];
  ready: boolean;
  agentConnected?: boolean;
  agentSilent?: boolean;
  agentVersion?: string;
  lastHeartbeatAt?: string;
  heartbeatCount?: number;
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
  brand?: string;
  mode?: "standalone" | "fleet" | string;
  cluster?: string;
  agents: number;
}

export interface FlavorAvailability {
  cluster: string;
  pool: string;
  flavor: string;
  gpus?: number;
  gpuType?: string;
  freeGPU: number;
  startable: number;
}

export interface ClusterInventoryView {
  cluster: string;
  synced: boolean;
  error?: string;
  availability: FlavorAvailability[];
}

export interface FleetInventoryResponse {
  clusters: ClusterInventoryView[];
}

/**
 * FederatedTenant matches `GET/POST /v1/tenants` (Hub Store `TenantRecord`,
 * and the normalized view returned in standalone mode).
 */
export interface FederatedTenant {
  id: string;
  slug: string;
  displayName?: string;
  admins?: string[];
  allowedResourcePools?: string[];
  allowedStoragePools?: string[];
  quota?: unknown;
  status: "ACTIVE" | "SUSPENDED" | string;
  suspendReason?: string;
  externalLabels?: Record<string, string>;
  createdAt?: string;
  updatedAt?: string;
}

export interface FederatedTenantInput {
  id?: string;
  slug: string;
  displayName?: string;
  admins?: string[];
  allowedResourcePools?: string[];
  allowedStoragePools?: string[];
  externalLabels?: Record<string, string>;
}

export interface TenantActionResult {
  tenant: FederatedTenant;
  affectedWorkspaces: string[];
}

export type ManagedUserRole = "platform_admin" | "tenant_admin" | "user";

/** ManagedUser matches `/api/v1/users` (`store.UserRecord`). */
export interface ManagedUser {
  id: string;
  username: string;
  displayName?: string;
  email?: string;
  role: ManagedUserRole | string;
  tenantId?: string;
  workspaces?: string[];
  clusters?: string[];
  groups?: string[];
  disabled?: boolean;
  createdAt?: string;
  updatedAt?: string;
}

export interface ManagedUserInput {
  username?: string;
  displayName?: string;
  email?: string;
  role?: ManagedUserRole;
  tenantId?: string;
  workspaces?: string[];
  clusters?: string[];
  password?: string;
  disabled?: boolean;
}

/** SpecPrice matches `/api/v1/pricing` (`store.SpecPriceRecord`). */
export interface SpecPrice {
  id: string;
  instanceType: string;
  resourcePool?: string;
  metric: string;
  unitPrice: string;
  currency: string;
  description?: string;
  createdAt?: string;
  updatedAt?: string;
}

export interface SpecPriceInput {
  id?: string;
  instanceType: string;
  resourcePool?: string;
  metric: string;
  unitPrice: string;
  currency?: string;
  description?: string;
}

/**
 * RoutingQueue matches `/v1/workspaces/{workspace}/routingQueues` (Layer 2 Fleet).
 * Anchors a logical workspace queue name to a physical cluster and resource pool.
 */
export interface RoutingQueue {
  id: string;
  workspace: string;
  name: string;
  cluster: string;
  resourcePool?: string;
  guaranteedGpus?: number;
  burstGpus?: number;
  priorityClass?: string;
  createdAt?: string;
  updatedAt?: string;
}

export interface RoutingQueueInput {
  name: string;
  cluster: string;
  resourcePool?: string;
  guaranteedGpus?: number;
  burstGpus?: number;
  priorityClass?: string;
}

export interface Whoami {
  user?: string;
  keyID?: string;
  principal?: string;
  tenant?: string;
  adminTenants?: string[];
  platformAdmin?: boolean;
  groups?: string[];
  workspaces?: string[];
  clusters?: string[];
}

/** MetricTotal is one metered usage metric, summed across the cluster or fleet. */
export interface MetricTotal {
  metric: string;
  /** Decimal strings, not numbers, to avoid floating-point drift in metered totals. */
  quantity: string;
  amount?: string;
  currency?: string;
  records: number;
}

/** SpecUsageTotal aggregates usage and estimated cost by (instanceType, resourcePool, metric). */
export interface SpecUsageTotal {
  instanceType: string;
  resourcePool?: string;
  metric: string;
  quantity: string;
  unitPrice?: string;
  amount?: string;
  currency?: string;
  records: number;
}

/** ClusterMeters is one cluster's share of a usage window. */
export interface ClusterMeters {
  cluster: string;
  error?: string;
  totals?: MetricTotal[];
  byInstanceType?: SpecUsageTotal[];
  recordCount: number;
}

/**
 * UsageTotals is the cross-cluster answer to "what did this tenant consume".
 *
 * `errors` matters as much as `totals`: a total that silently omitted an
 * unreachable cluster would under-report usage, so the page has to show them.
 */
export interface UsageTotals {
  workspace?: string;
  from?: string;
  to?: string;
  totals: MetricTotal[];
  byInstanceType?: SpecUsageTotal[];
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

/** requestJSON is the one fetch path every call shares, reads and writes. */
async function requestJSON<T>(
  path: string,
  workspace?: string,
  init: { method?: string; body?: unknown; idempotencyKey?: string; cluster?: string } = {},
): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  const key = storedKey();
  if (key) {
    headers.Authorization = `Bearer ${key}`;
  }
  if (init.cluster) {
    headers["X-Kubeport-Cluster"] = init.cluster;
  }
  if (workspace) {
    headers["X-Kubeport-Workspace"] = workspace;
  }
  if (init.idempotencyKey) {
    // The hub honours this on create, so a retry after a timeout converges on
    // the object the first attempt made instead of failing ALREADY_EXISTS.
    headers["X-Kubeport-Idempotency-Key"] = init.idempotencyKey;
  }
  if (init.body !== undefined) {
    headers["Content-Type"] = "application/json";
  }

  const res = await fetch(path, {
    method: init.method ?? "GET",
    headers,
    body: init.body === undefined ? undefined : JSON.stringify(init.body),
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
  return body as T;
}

// Every read below goes through requestJSON with the default GET, so there is
// exactly one place that attaches the bearer token, the workspace header and
// the structured error. Writes use the same function with a method and body.
function request<T>(path: string, workspace?: string): Promise<T> {
  return requestJSON<T>(path, workspace);
}

/** newIdempotencyKey is what a create sends when the caller has no stable id. */
export function newIdempotencyKey(): string {
  const rand = globalThis.crypto?.randomUUID?.();
  return rand ?? `kp_web_${Date.now()}_${Math.random().toString(36).slice(2)}`;
}

/**
 * kindPath names one kind on one cluster without the routing headers.
 *
 * The console always knows which cluster it is looking at, so it uses the
 * per-cluster path rather than the header form: a copied request reproduces
 * outside the browser, and a view that forgot to select a cluster gets a 404
 * naming the path instead of silently acting on "whichever cluster is Ready".
 */
function kindPath(cluster: string, kind: string, name?: string): string {
  const base = `/api/v1/clusters/${encodeURIComponent(cluster)}/kinds/${encodeURIComponent(kind)}`;
  return name ? `${base}/${encodeURIComponent(name)}` : base;
}

/**
 * createKind submits a manifest.
 *
 * A bare spec is accepted by the hub (it wraps it and lifts `name` out), but
 * the console sends the full envelope because it also sends a generated name
 * for kinds whose controller does not name them.
 */
export function createKind(
  cluster: string,
  kind: string,
  manifest: Record<string, unknown>,
  workspace?: string,
): Promise<ProjectedObject> {
  return requestJSON<ProjectedObject>(kindPath(cluster, kind), workspace, {
    method: "POST",
    body: manifest,
    idempotencyKey: newIdempotencyKey(),
  });
}

/** DeleteResult is what DELETE answers; a missing object is a soft success. */
export interface DeleteResult {
  deleted: boolean;
  kind?: string;
  name?: string;
  reason?: string;
}

export function deleteKind(
  cluster: string,
  kind: string,
  name: string,
  workspace?: string,
): Promise<DeleteResult> {
  const path = kindPath(cluster, kind, name);
  return requestJSON<DeleteResult>(
    workspace ? `${path}?workspace=${encodeURIComponent(workspace)}` : path,
    workspace,
    { method: "DELETE" },
  );
}

/**
 * applyManifest is server-side apply, the only way to change an existing object.
 *
 * The kind API has no PATCH: it exposes create, delete and the fixed action
 * vocabulary (`stop`, `scale`, …). Editing a Workspace's members is none of
 * those, so it goes through the same endpoint `kpctl apply` uses. The hub
 * force-applies as the `kpctl` field manager, which means the manifest must be
 * the whole object: the caller reads it first, changes the one field, and
 * sends it back.
 */
export interface ApplyResult {
  kind: string;
  name: string;
  action: "created" | "configured" | string;
  cluster: string;
}

/** Strip server-managed fields that Kubernetes Server-Side Apply rejects. */
function cleanForApply(manifest: Record<string, unknown>): Record<string, unknown> {
  const cleaned: Record<string, unknown> = { ...manifest };
  delete cleaned.status;
  if (cleaned.metadata && typeof cleaned.metadata === "object" && !Array.isArray(cleaned.metadata)) {
    const meta = { ...(cleaned.metadata as Record<string, unknown>) };
    delete meta.managedFields;
    delete meta.resourceVersion;
    delete meta.uid;
    delete meta.generation;
    delete meta.creationTimestamp;
    delete meta.selfLink;
    cleaned.metadata = meta;
  }
  return cleaned;
}

export function applyManifest(
  cluster: string,
  manifest: Record<string, unknown>,
  workspace?: string,
): Promise<ApplyResult> {
  return requestJSON<ApplyResult>("/api/v1/apply", workspace, {
    method: "POST",
    cluster,
    body: { manifest: JSON.stringify(cleanForApply(manifest)), cluster },
  });
}

/** ExecResult is stdout, stderr and the exit status, kept separate. */
export interface ExecResult {
  stdout: string;
  stderr: string;
  exitCode: number;
}

/**
 * execSandbox runs one command in a claimed sandbox (POST …/{claim}:exec).
 *
 * The body is `{"command": [...]}` — an argv list, not a shell string — so a
 * caller that wants pipes asks for `sh -c`. The reply is JSON rather than a
 * byte stream because the caller needs the two streams and the exit code
 * apart; a non-zero exit is a successful call with a failing command, not an
 * API error.
 */
export function execSandbox(
  cluster: string,
  claim: string,
  command: string[],
  workspace?: string,
  container?: string,
): Promise<ExecResult> {
  return requestJSON<ExecResult>(`${kindPath(cluster, "sandboxclaims", claim)}:exec`, workspace, {
    method: "POST",
    body: container ? { command, container } : { command },
  });
}

/**
 * releaseSandboxClaim returns a claim's sandbox to its pool early.
 *
 * It is the `release` action, which the hub turns into `spec.released: true`;
 * the claim stays for audit, so an operator sees the same object move to
 * phase Released rather than disappear.
 */
export function releaseSandboxClaim(
  cluster: string,
  claim: string,
  workspace?: string,
): Promise<Record<string, unknown>> {
  return requestJSON<Record<string, unknown>>(
    `${kindPath(cluster, "sandboxclaims", claim)}:release`,
    workspace,
    { method: "POST", body: {} },
  );
}

/**
 * listFull reads the whole manifest of every object of a kind (`view=full`).
 *
 * The list projection drops `spec`, which is where the fields a write form
 * needs live (an ImageRegistry's peers, a claim's pool). The hub offers the
 * full objects on the same endpoint, so a panel that needs them asks once.
 */
export function listFull(
  cluster: string,
  kind: string,
  workspace?: string,
): Promise<Array<Record<string, unknown>>> {
  const q = new URLSearchParams({ view: "full" });
  if (workspace) {
    q.set("workspace", workspace);
  }
  return requestJSON<{ items: Array<Record<string, unknown>> }>(
    `${kindPath(cluster, kind)}?${q.toString()}`,
    workspace,
  ).then((list) => list.items ?? []);
}

/**
 * actKind invokes one hub lifecycle action (`POST …/{name}:{action}`).
 *
 * Examples: `stop`, `start`, `pause`, `unpause`, `scale`, `rollout`, `resize`,
 * `release`, `commitImage`, `freeze`, `unfreeze`.
 */
export function actKind(
  cluster: string,
  kind: string,
  name: string,
  action: string,
  body: Record<string, unknown> = {},
  workspace?: string,
): Promise<Record<string, unknown>> {
  const path = `${kindPath(cluster, kind, name)}:${encodeURIComponent(action)}`;
  return requestJSON<Record<string, unknown>>(
    workspace ? `${path}?workspace=${encodeURIComponent(workspace)}` : path,
    workspace,
    { method: "POST", body },
  );
}

/** LogsResult carries the fetched log text plus which pod/container served it. */
export interface LogsResult {
  text: string;
  pod?: string;
  container?: string;
}

/**
 * fetchLogs reads recent pod logs (`GET …/{name}:logs`).
 *
 * Supported for DevBox, TrainJob, InferService, RLJob, Sandbox and ImageBuild.
 */
export async function fetchLogs(
  cluster: string,
  kind: string,
  name: string,
  workspace: string,
  opts: { container?: string; tailLines?: number; previous?: boolean } = {},
): Promise<LogsResult> {
  const q = new URLSearchParams();
  if (workspace) {
    q.set("workspace", workspace);
  }
  if (opts.tailLines && opts.tailLines > 0) {
    q.set("tailLines", String(opts.tailLines));
  }
  if (opts.container) {
    q.set("container", opts.container);
  }
  if (opts.previous) {
    q.set("previous", "true");
  }
  const headers: Record<string, string> = { Accept: "text/plain, application/json" };
  const key = storedKey();
  if (key) {
    headers.Authorization = `Bearer ${key}`;
  }
  if (workspace) {
    headers["X-Kubeport-Workspace"] = workspace;
  }
  const path = `${kindPath(cluster, kind, name)}:logs${q.toString() ? `?${q.toString()}` : ""}`;
  const res = await fetch(path, { method: "GET", headers });
  const text = await res.text();
  if (!res.ok) {
    let body: APIErrorBody | null = null;
    try {
      body = JSON.parse(text) as APIErrorBody;
    } catch {
      body = null;
    }
    throw new APIError(res.status, body);
  }
  return {
    text,
    pod: res.headers.get("X-Kubeport-Pod") ?? undefined,
    container: res.headers.get("X-Kubeport-Container") ?? undefined,
  };
}

/**
 * fetchFull reads one object's whole manifest (see listFull).
 *
 * `listKind` projects to the list columns; a write needs the full document, so
 * the workspace editor reads it this way and picks its object out. A
 * cluster-scoped kind is filtered client-side because the kind list endpoint
 * takes a label selector, not a name.
 */
export function fetchFull(
  cluster: string,
  kind: string,
  name: string,
  workspace?: string,
): Promise<Record<string, unknown>> {
  return listFull(cluster, kind, workspace).then((items) => {
    const found = items.find((item) => {
      const meta = item.metadata as { name?: string } | undefined;
      return meta?.name === name;
    });
    if (!found) {
      throw new APIError(404, {
        code: "NOT_FOUND",
        message: `${kind} ${name} was not found on ${cluster}`,
        hint: "refresh the page; the object may have been deleted",
      });
    }
    return found;
  });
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
  const baseHash = hash.slice(0, q);
  const target = token && baseHash === "#/settings" ? "#/" : baseHash;
  const clean = target + (rest ? `?${rest}` : "");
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

/** whoami reports the authenticated identity (user, principal, groups, scopes). */
export function whoami(): Promise<Whoami> {
  return request<Whoami>("/api/v1/whoami");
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
 * getKind reads one object by name (cluster-scoped or namespaced).
 */
export function getKind(
  cluster: string,
  kind: string,
  name: string,
  workspace?: string,
): Promise<Record<string, unknown>> {
  const path = kindPath(cluster, kind, name);
  return request<Record<string, unknown>>(
    workspace ? `${path}?workspace=${encodeURIComponent(workspace)}` : path,
    workspace,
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
 * sandboxExecURL is the WebSocket URL the web terminal drawer dials.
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

/** clusterInventory reads per-flavor startable capacity for one cluster. */
export function clusterInventory(cluster: string): Promise<ClusterInventoryView> {
  return request<ClusterInventoryView>(`/api/v1/clusters/${encodeURIComponent(cluster)}/inventory`);
}

/** fleetInventory reads per-flavor startable capacity across every visible cluster. */
export function fleetInventory(): Promise<FleetInventoryResponse> {
  return request<FleetInventoryResponse>("/api/v1/inventory");
}

/** listV1Tenants reads tenants from `/v1/tenants` (Layer 2 federated store or normalized Layer 1). */
export function listV1Tenants(): Promise<ListResponse<FederatedTenant>> {
  return request<ListResponse<FederatedTenant>>("/v1/tenants");
}

/** upsertV1Tenant creates or updates a tenant via `POST /v1/tenants`. */
export function upsertV1Tenant(input: FederatedTenantInput): Promise<FederatedTenant> {
  return requestJSON<FederatedTenant>("/v1/tenants", undefined, {
    method: "POST",
    body: input,
    idempotencyKey: newIdempotencyKey(),
  });
}

/** deleteV1Tenant removes a tenant via `DELETE /v1/tenants/{id}`. */
export function deleteV1Tenant(id: string): Promise<{ deleted: boolean; tenant: string }> {
  return requestJSON<{ deleted: boolean; tenant: string }>(
    `/v1/tenants/${encodeURIComponent(id)}`,
    undefined,
    { method: "DELETE" },
  );
}

/** actV1Tenant suspends or resumes a tenant and returns affected workspaces. */
export function actV1Tenant(
  id: string,
  action: "suspend" | "resume",
  reason?: string,
): Promise<TenantActionResult> {
  return requestJSON<TenantActionResult>(
    `/v1/tenants/${encodeURIComponent(id)}:${action}`,
    undefined,
    {
      method: "POST",
      body: reason ? { reason } : {},
      idempotencyKey: newIdempotencyKey(),
    },
  );
}

/** listRoutingQueues lists Layer 2 fleet routing queues for a workspace (501 in standalone mode). */
export function listRoutingQueues(workspace: string): Promise<ListResponse<RoutingQueue>> {
  return request<ListResponse<RoutingQueue>>(
    `/v1/workspaces/${encodeURIComponent(workspace)}/routingQueues`,
    workspace,
  );
}

/** upsertRoutingQueue creates or updates a Layer 2 routing queue binding a logical queue to cluster + pool. */
export function upsertRoutingQueue(workspace: string, input: RoutingQueueInput): Promise<RoutingQueue> {
  return requestJSON<RoutingQueue>(
    `/v1/workspaces/${encodeURIComponent(workspace)}/routingQueues`,
    workspace,
    {
      method: "POST",
      body: input,
      idempotencyKey: newIdempotencyKey(),
    },
  );
}

/** deleteRoutingQueue removes a Layer 2 routing queue binding. */
export function deleteRoutingQueue(
  workspace: string,
  name: string,
): Promise<{ deleted: boolean; workspace: string; queue: string }> {
  return requestJSON<{ deleted: boolean; workspace: string; queue: string }>(
    `/v1/workspaces/${encodeURIComponent(workspace)}/routingQueues/${encodeURIComponent(name)}`,
    workspace,
    { method: "DELETE" },
  );
}

/** listUsers lists managed users visible to the current Super Admin or Tenant Admin. */
export function listUsers(params: { tenant?: string; role?: string } = {}): Promise<ListResponse<ManagedUser>> {
  const q = new URLSearchParams();
  if (params.tenant) q.set("tenant_id", params.tenant);
  if (params.role) q.set("role", params.role);
  const query = q.toString();
  return request<ListResponse<ManagedUser>>(`/api/v1/users${query ? `?${query}` : ""}`);
}

/** upsertUser creates or replaces a managed user via `POST /api/v1/users`. */
export function upsertUser(input: ManagedUserInput): Promise<ManagedUser> {
  return requestJSON<ManagedUser>("/api/v1/users", undefined, {
    method: "POST",
    body: input,
    idempotencyKey: newIdempotencyKey(),
  });
}

/** updateUser updates an existing user via `PATCH /api/v1/users/{username}`. */
export function updateUser(username: string, input: ManagedUserInput): Promise<ManagedUser> {
  return requestJSON<ManagedUser>(`/api/v1/users/${encodeURIComponent(username)}`, undefined, {
    method: "PATCH",
    body: input,
    idempotencyKey: newIdempotencyKey(),
  });
}

/** deleteUser deletes a managed user via `DELETE /api/v1/users/{username}`. */
export function deleteUser(username: string): Promise<{ deleted: boolean; user: string }> {
  return requestJSON<{ deleted: boolean; user: string }>(
    `/api/v1/users/${encodeURIComponent(username)}`,
    undefined,
    { method: "DELETE" },
  );
}

/** actUser invokes `:enable`, `:disable`, or `:resetPassword` on a managed user. */
export function actUser(
  username: string,
  action: "enable" | "disable" | "resetPassword",
  body: Record<string, unknown> = {},
): Promise<ManagedUser> {
  return requestJSON<ManagedUser>(
    `/api/v1/users/${encodeURIComponent(username)}:${action}`,
    undefined,
    {
      method: "POST",
      body,
      idempotencyKey: newIdempotencyKey(),
    },
  );
}

/** listSpecPrices lists configured per-spec reference prices used for usage cost statistics. */
export function listSpecPrices(): Promise<ListResponse<SpecPrice>> {
  return request<ListResponse<SpecPrice>>("/api/v1/pricing");
}

/** upsertSpecPrice creates or updates a spec price entry (Super Admin only). */
export function upsertSpecPrice(input: SpecPriceInput): Promise<SpecPrice> {
  return requestJSON<SpecPrice>("/api/v1/pricing", undefined, {
    method: "POST",
    body: input,
    idempotencyKey: newIdempotencyKey(),
  });
}

/** deleteSpecPrice deletes a spec price entry by id (Super Admin only). */
export function deleteSpecPrice(id: string): Promise<{ deleted: boolean; id: string }> {
  return requestJSON<{ deleted: boolean; id: string }>(
    `/api/v1/pricing/${encodeURIComponent(id)}`,
    undefined,
    { method: "DELETE" },
  );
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
