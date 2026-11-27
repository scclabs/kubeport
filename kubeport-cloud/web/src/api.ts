/**
 * The kp-apiserver semantic API client.
 *
 * It talks to the same endpoints `kpctl` uses, with the same bearer token, so
 * the console can never show something the CLI disagrees with. Two deliberate
 * choices:
 *
 *   - The key lives in localStorage, not a cookie. kp-apiserver serves the
 *     console from the same origin as the API, so a cookie would be ambient
 *     authority for every cross-site request; a header the page attaches
 *     itself is not.
 *   - Errors are the API server's structured shape (`code`, `message`, `hint`,
 *     `retryable`) all the way to the view, so a failure renders as an
 *     actionable sentence instead of "HTTP 502".
 */

import { removeAccount, upsertAccount } from "./accounts";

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
  phase: string;
  kubernetesVersion?: string;
  enabledCapabilities?: string[];
  ready: boolean;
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

export type SystemOverview = ClusterOverview;

export interface ClusterOverviewItem {
  cluster: string;
  region?: string;
  reachable: boolean;
  error?: string;
  overview?: {
    cluster?: Cluster;
    pods?: { running: number; total: number };
  };
}

export interface ClusterOverview {
  cluster: Cluster;
  pods?: { running: number; total: number };
  totalClusters?: number;
  healthyClusters?: number;
  clusters?: ClusterOverviewItem[];
}

export interface VersionInfo {
  version: string;
  brand?: string;
  cluster?: string;
  issuer?: string;
  jwksUrl?: string;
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

export type InstanceTypeAvailabilityState = "available" | "queue_required" | "exceeds_quota";

export interface InstanceTypeAvailability {
  cluster?: string;
  flavor: string;
  hardwareFamily: string;
  gpus?: number;
  gpuType?: string;
  rdma?: boolean;
  freeGPU: number;
  reclaimableSpotGPU?: number;
  physicalStartable: number;
  reclaimableStartable?: number;
  quotaRemainingGPUs?: number;
  quotaCeilingGPUs?: number;
  startable: number;
  state: InstanceTypeAvailabilityState | string;
  reason?: string;
}

export interface WorkspaceFlavorCapacity {
  flavor: string;
  gpuModel: string;
  rdma?: boolean;
  guaranteedGPUs: number;
  allocatedGPUs?: number;
  remainingGPUs?: number;
  borrowLimitGPUs?: number;
  lendingLimitGPUs?: number;
  cohortElasticGPUs: number;
  tidalSchedulableGPUs: number;
  iaasSpotCapGPUs: number;
  sellableGuaranteeGPUs: number;
  degradedShortfallGPUs?: number;
  spotBorrowLimitGPUs?: number;
}

export interface WorkspaceCapacityView {
  cluster?: string;
  workspace: string;
  cohort?: string;
  cohortPhase?: string;
  synced: boolean;
  flavors: WorkspaceFlavorCapacity[];
  instanceTypes?: InstanceTypeAvailability[];
  clusters?: Array<{
    cluster: string;
    cohort?: string;
    cohortPhase?: string;
    synced: boolean;
    flavors: WorkspaceFlavorCapacity[];
    instanceTypes?: InstanceTypeAvailability[];
    error?: string;
  }>;
}

export interface ClusterInventoryView {
  cluster: string;
  synced: boolean;
  error?: string;
  availability: FlavorAvailability[];
  instanceTypes?: InstanceTypeAvailability[];
}

export type ManagedUserRole = "platform_admin" | "user";

/** ManagedUser matches `/api/v1/users`. */
export interface ManagedUser {
  id: string;
  username: string;
  displayName?: string;
  email?: string;
  role: ManagedUserRole | string;
  workspaces?: string[];
  workspaceRoles?: Record<string, string>;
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
  password?: string;
  disabled?: boolean;
}

/** SpecPrice matches `/api/v1/pricing`. */
export interface SpecPrice {
  id: string;
  instanceType: string;
  cluster?: string;
  resourcePool?: string;
  billingMode?: string;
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

export interface Whoami {
  user?: string;
  keyID?: string;
  principal?: string;
  platformAdmin?: boolean;
  groups?: string[];
  workspaces?: string[];
  workspaceRoles?: Record<string, string>;
}

/** MetricTotal is one metered usage metric, summed across the cluster. */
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

export interface ManagedCluster {
  name: string;
  displayName?: string;
  apiUrl: string;
  region?: string;
  caPem?: string;
  enabled: boolean;
  createdAt?: string;
  updatedAt?: string;
}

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
  const activeCluster = init.cluster?.trim();
  if (activeCluster) {
    headers["X-Kubeport-Cluster"] = activeCluster;
  }
  if (workspace) {
    headers["X-Kubeport-Workspace"] = workspace;
  }
  if (init.idempotencyKey) {
    // The API server honours Idempotency-Key (and legacy X-Kubeport-Idempotency-Key)
    // on create, so a retry after a timeout converges on the object the first
    // attempt made instead of failing ALREADY_EXISTS.
    headers["Idempotency-Key"] = init.idempotencyKey;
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
function request<T>(path: string, workspace?: string, cluster?: string): Promise<T> {
  return requestJSON<T>(path, workspace, cluster !== undefined ? { cluster } : {});
}

/** newIdempotencyKey is what a create sends when the caller has no stable id. */
export function newIdempotencyKey(): string {
  const rand = globalThis.crypto?.randomUUID?.();
  return rand ?? `kp_web_${Date.now()}_${Math.random().toString(36).slice(2)}`;
}

/**
 * kindPath names one kind in the cluster semantic REST API (`/api/v1/{kind}`).
 */
function kindPath(kind: string, name?: string): string {
  const base = `/api/v1/${encodeURIComponent(kind)}`;
  return name ? `${base}/${encodeURIComponent(name)}` : base;
}

/**
 * v1CollectionPath builds the canonical Google AIP REST path served by
 * kp-apiserver (`/v1/workspaces/{ws}/{collection}` or `/v1/{collection}`).
 */
export function v1CollectionPath(collection: string, workspace?: string, name?: string): string {
  const base = workspace
    ? `/v1/workspaces/${encodeURIComponent(workspace)}/${encodeURIComponent(collection)}`
    : `/v1/${encodeURIComponent(collection)}`;
  return name ? `${base}/${encodeURIComponent(name)}` : base;
}

/**
 * createKind creates a resource via the canonical kp-apiserver `/v1` REST API.
 *
 * Accepts a clean flat semantic JSON payload (`{ name, image, resourcePool, ... }`)
 * as well as a K8s manifest envelope; kp-apiserver's `decodeObject` normalizes
 * both server-side.
 */
export function createKind(
  kind: string,
  payload: Record<string, unknown>,
  workspace?: string,
  cluster?: string,
): Promise<ProjectedObject & Record<string, unknown>> {
  return requestJSON<ProjectedObject & Record<string, unknown>>(
    v1CollectionPath(kind, workspace),
    workspace,
    {
      method: "POST",
      body: payload,
      idempotencyKey: newIdempotencyKey(),
      ...(cluster !== undefined ? { cluster } : {}),
    },
  );
}

/** DeleteResult is what DELETE answers; a missing object is a soft success. */
export interface DeleteResult {
  deleted: boolean;
  kind?: string;
  name?: string;
  reason?: string;
}

export function deleteKind(
  kind: string,
  name: string,
  workspace?: string,
  cluster?: string,
): Promise<DeleteResult> {
  const path = kindPath(kind, name);
  return requestJSON<DeleteResult>(
    workspace ? `${path}?workspace=${encodeURIComponent(workspace)}` : path,
    workspace,
    { method: "DELETE", ...(cluster !== undefined ? { cluster } : {}) },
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
  manifest: Record<string, unknown>,
  workspace?: string,
  cluster?: string,
): Promise<ApplyResult> {
  return requestJSON<ApplyResult>("/api/v1/apply", workspace, {
    method: "POST",
    body: { manifest: JSON.stringify(cleanForApply(manifest)) },
    ...(cluster !== undefined ? { cluster } : {}),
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
  claim: string,
  command: string[],
  workspace?: string,
  container?: string,
  cluster?: string,
): Promise<ExecResult> {
  return requestJSON<ExecResult>(`${kindPath("sandboxclaims", claim)}:exec`, workspace, {
    method: "POST",
    body: container ? { command, container } : { command },
    ...(cluster?.trim() ? { cluster: cluster.trim() } : {}),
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
  claim: string,
  workspace?: string,
  cluster?: string,
): Promise<Record<string, unknown>> {
  return requestJSON<Record<string, unknown>>(
    `${kindPath("sandboxclaims", claim)}:release`,
    workspace,
    {
      method: "POST",
      body: {},
      ...(cluster?.trim() ? { cluster: cluster.trim() } : {}),
    },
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
  kind: string,
  workspace?: string,
  extraParams?: Record<string, string>,
  cluster?: string,
): Promise<Array<Record<string, unknown>>> {
  const q = new URLSearchParams({ view: "full" });
  if (workspace) {
    q.set("workspace", workspace);
  }
  if (extraParams) {
    for (const [k, v] of Object.entries(extraParams)) {
      if (v) {
        q.set(k, v);
      }
    }
  }
  return requestJSON<{ items: Array<Record<string, unknown>> }>(
    `${kindPath(kind)}?${q.toString()}`,
    workspace,
    cluster !== undefined ? { cluster } : {},
  ).then((list) => list.items ?? []);
}

/**
 * actKind invokes one hub lifecycle action (`POST …/{name}:{action}`).
 *
 * Examples: `stop`, `start`, `pause`, `unpause`, `scale`, `rollout`, `resize`,
 * `release`, `commitImage`, `freeze`, `unfreeze`.
 */
export function actKind(
  kind: string,
  name: string,
  action: string,
  body: Record<string, unknown> = {},
  workspace?: string,
  cluster?: string,
): Promise<Record<string, unknown>> {
  const path = `${kindPath(kind, name)}:${encodeURIComponent(action)}`;
  return requestJSON<Record<string, unknown>>(
    workspace ? `${path}?workspace=${encodeURIComponent(workspace)}` : path,
    workspace,
    { method: "POST", body, ...(cluster !== undefined ? { cluster } : {}) },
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
  kind: string,
  name: string,
  workspace: string,
  opts: { container?: string; tailLines?: number; previous?: boolean; cluster?: string } = {},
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
  const targetCluster = opts.cluster?.trim();
  if (targetCluster) {
    headers["X-Kubeport-Cluster"] = targetCluster;
  }
  if (workspace) {
    headers["X-Kubeport-Workspace"] = workspace;
  }
  const path = `${kindPath(kind, name)}:logs${q.toString() ? `?${q.toString()}` : ""}`;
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
  kind: string,
  name: string,
  workspace?: string,
  cluster?: string,
): Promise<Record<string, unknown>> {
  return listFull(kind, workspace, undefined, cluster).then((items) => {
    const found = items.find((item) => {
      const meta = item.metadata as { name?: string } | undefined;
      return meta?.name === name;
    });
    if (!found) {
      throw new APIError(404, {
        code: "NOT_FOUND",
        message: `${kind} ${name} was not found`,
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
  upsertAccount({
    principal: sess.principal || user,
    loginName: user.trim(),
    token: sess.token,
    kind: "session",
    expiresAt: sess.expiresAt,
    invalid: false,
  });
  storeKey(sess.token);
  return sess;
}

/**
 * verifyToken checks whether a saved bearer token is still accepted by
 * kp-apiserver (`GET /api/v1/whoami`) without mutating the active session.
 * Returns the resolved Whoami on 200, or null when rejected (401/403).
 */
export async function verifyToken(token: string): Promise<Whoami | null> {
  const trimmed = token.trim();
  if (!trimmed) {
    return null;
  }
  try {
    const res = await fetch("/api/v1/whoami", {
      method: "GET",
      headers: {
        Accept: "application/json",
        Authorization: `Bearer ${trimmed}`,
      },
    });
    if (!res.ok) {
      return null;
    }
    return (await res.json()) as Whoami;
  } catch {
    return null;
  }
}

/** logout ends the server-side session (a no-op for a plain API key). */
export async function logout(): Promise<void> {
  const key = storedKey();
  if (key) {
    removeAccount(key);
  }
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

/** AuthMethods is which sign-in routes kp-apiserver offers. */
export interface AuthMethods {
  password: boolean;
  oidc: boolean;
}

/**
 * authMethods asks kp-apiserver what it can sign people in with.
 *
 * Public by design: a login page cannot need a login to know whether to show
 * one. Failing it must not break the page, so an unreachable server reads as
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
 * A full navigation, not fetch: kp-apiserver answers 302 to the identity provider
 * and the provider needs the browser, its cookies and its own login page.
 */
export const ssoURL = "/api/v1/auth/oidc/start";

/**
 * takeSSOToken consumes the credential an SSO callback left in the fragment.
 *
 * kp-apiserver redirects to `#/settings?token=kp_sess_…` — the fragment because a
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

/** serverVersion reports the kp-apiserver build and cluster metadata. */
export function serverVersion(): Promise<VersionInfo> {
  return request<VersionInfo>("/api/v1/version");
}

/** whoami reports the authenticated identity (user, principal, groups, scopes). */
export function whoami(): Promise<Whoami> {
  return request<Whoami>("/api/v1/whoami");
}

/** getOverview returns the cluster metadata and aggregate pod counts. */
export function getOverview(): Promise<ClusterOverview> {
  return request<ClusterOverview>("/api/v1/overview");
}

/** getFleetOverview fans out `/api/v1/overview` across all enabled clusters regardless of active sidebar cluster. */
export function getFleetOverview(): Promise<ClusterOverview> {
  return requestJSON<ClusterOverview>("/api/v1/overview", undefined, { cluster: "" });
}

/**
 * listKind reads one kind projection.
 * When `workspace` is set the server also accepts `?workspace=`, which is what
 * makes a copied console URL reproducible outside the browser.
 */
export function listKind(
  kind: string,
  workspace?: string,
): Promise<ListResponse<ProjectedObject>> {
  const path = kindPath(kind);
  return request<ListResponse<ProjectedObject>>(
    workspace ? `${path}?workspace=${encodeURIComponent(workspace)}` : path,
    workspace,
  );
}

/** workspaceOverview is the object counts for one workspace across clusters (or one cluster). */
export function workspaceOverview(workspace: string, cluster?: string): Promise<WorkspaceOverview> {
  const qs = cluster?.trim() ? `?cluster=${encodeURIComponent(cluster.trim())}` : "";
  return request<WorkspaceOverview>(
    `/api/v1/workspaces/${encodeURIComponent(workspace)}/overview${qs}`,
    undefined,
    cluster,
  );
}

/**
 * getKind reads one object by name (cluster-scoped or namespaced).
 */
export function getKind(
  kind: string,
  name: string,
  workspace?: string,
  cluster?: string,
): Promise<Record<string, unknown>> {
  const path = kindPath(kind, name);
  return request<Record<string, unknown>>(
    workspace ? `${path}?workspace=${encodeURIComponent(workspace)}` : path,
    workspace,
    cluster,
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
export function sandboxExecURL(claim: string, workspace?: string, cluster?: string): string {
  const scheme = window.location.protocol === "https:" ? "wss:" : "ws:";
  const path = `/api/v1/sandboxclaims/${encodeURIComponent(claim)}:exec`;
  const q = new URLSearchParams();
  if (workspace) q.set("workspace", workspace);
  if (cluster?.trim()) q.set("cluster", cluster.trim());
  const query = q.toString();
  return `${scheme}//${window.location.host}${path}${query ? `?${query}` : ""}`;
}

/** getInventory reads per-flavor startable capacity for the cluster, optionally filtered by workspace, resourcePool, or cluster. */
export function getInventory(params?: {
  workspace?: string;
  resourcePool?: string;
  cluster?: string;
}): Promise<ClusterInventoryView> {
  const q = new URLSearchParams();
  const ws = params?.workspace?.trim();
  if (ws) q.set("workspace", ws);
  const pool = params?.resourcePool?.trim();
  if (pool) q.set("resourcePool", pool);
  const cl = params?.cluster?.trim();
  if (cl) q.set("cluster", cl);
  const query = q.toString();
  return requestJSON<ClusterInventoryView>(
    `/api/v1/inventory${query ? `?${query}` : ""}`,
    undefined,
    params?.cluster !== undefined ? { cluster: params.cluster } : {},
  );
}

/** getWorkspaceCapacity fetches workspace logical quota headroom joined with startable InstanceType counts. */
export function getWorkspaceCapacity(
  workspace: string,
  cluster?: string,
): Promise<WorkspaceCapacityView> {
  const cl = cluster?.trim();
  const qs = cl ? `?cluster=${encodeURIComponent(cl)}` : "";
  return requestJSON<WorkspaceCapacityView>(
    `/api/v1/workspaces/${encodeURIComponent(workspace)}/capacity${qs}`,
    undefined,
    cluster !== undefined ? { cluster } : {},
  );
}

export interface FleetItem {
  cluster: string;
  clusterDisplayName?: string;
  region?: string;
  object: Record<string, unknown>;
}

export interface FleetListResponse {
  items: FleetItem[];
  total: number;
  errors?: Record<string, string>;
}

export type FleetResourcePoolItem = FleetItem;
export type FleetResourcePoolsResponse = FleetListResponse;

/** listFleetKind fans out any KubePort collection across all enabled clusters (or one cluster). */
export function listFleetKind(
  kind: string,
  params?: {
    cluster?: string;
    workspace?: string;
    scope?: string;
  },
): Promise<FleetListResponse> {
  const q = new URLSearchParams();
  if (params?.cluster?.trim()) q.set("cluster", params.cluster.trim());
  if (params?.workspace?.trim()) q.set("workspace", params.workspace.trim());
  if (params?.scope?.trim()) q.set("scope", params.scope.trim());
  const qs = q.toString();
  return requestJSON<FleetListResponse>(
    `/api/v1/fleet/${encodeURIComponent(kind)}${qs ? `?${qs}` : ""}`,
    params?.workspace,
  );
}

/** listFleetResourcePools fans out ResourcePool lists across all enabled clusters (or one cluster). */
export function listFleetResourcePools(params?: {
  cluster?: string;
  workspace?: string;
}): Promise<FleetResourcePoolsResponse> {
  const q = new URLSearchParams();
  if (params?.cluster?.trim()) q.set("cluster", params.cluster.trim());
  if (params?.workspace?.trim()) q.set("workspace", params.workspace.trim());
  const qs = q.toString();
  return requestJSON<FleetResourcePoolsResponse>(
    `/api/v1/fleet/resourcepools${qs ? `?${qs}` : ""}`,
    params?.workspace,
  );
}

/** listUsers lists managed users visible to the current Platform Admin. */
export function listUsers(params: { workspace?: string; role?: string } = {}): Promise<ListResponse<ManagedUser>> {
  const q = new URLSearchParams();
  if (params.workspace) q.set("workspace", params.workspace);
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

/** listClusters lists registered single-cluster kp-apiserver instances. */
export function listClusters(): Promise<ListResponse<ManagedCluster>> {
  return request<ListResponse<ManagedCluster>>("/api/v1/clusters");
}

/** upsertCluster registers or updates a cluster in kubeport-cloud (Platform Admin). */
export function upsertCluster(input: {
  name: string;
  displayName?: string;
  apiUrl: string;
  region?: string;
  caPem?: string;
  enabled?: boolean;
}): Promise<ManagedCluster> {
  return requestJSON<ManagedCluster>("/api/v1/clusters", undefined, {
    method: "POST",
    body: input,
  });
}

/** deleteCluster unregisters a cluster from kubeport-cloud (Platform Admin). */
export function deleteCluster(name: string): Promise<void> {
  return requestJSON<void>(`/api/v1/clusters/${encodeURIComponent(name)}`, undefined, {
    method: "DELETE",
  });
}

/** listSpecPrices lists configured per-spec reference prices used for usage cost statistics. */
export function listSpecPrices(params?: {
  metric?: string;
  cluster?: string;
  resourcePool?: string;
  instanceType?: string;
}): Promise<ListResponse<SpecPrice>> {
  const q = new URLSearchParams();
  if (params?.metric) q.set("metric", params.metric);
  if (params?.cluster) q.set("cluster", params.cluster);
  if (params?.resourcePool) q.set("resourcePool", params.resourcePool);
  if (params?.instanceType) q.set("instanceType", params.instanceType);
  const qs = q.toString();
  return request<ListResponse<SpecPrice>>(`/api/v1/pricing${qs ? `?${qs}` : ""}`);
}

/** upsertSpecPrice creates or updates a spec price entry (Platform Admin only). */
export async function upsertSpecPrice(input: SpecPriceInput): Promise<SpecPrice> {
  const res = await requestJSON<SpecPrice & { syncedRules?: SpecPrice[] }>("/api/v1/pricing", undefined, {
    method: "POST",
    body: input,
    idempotencyKey: newIdempotencyKey(),
  });
  return res.syncedRules?.[0] ?? res;
}

export interface MarketChannelStatus {
  name: string;
  status: "ok" | "error" | "skipped";
  quotes: number;
  url?: string;
  error?: string;
}

export interface MarketQuote {
  provider: string;
  unitPrice: number;
  currency: string;
  rawUnitPrice?: string;
  rawSpec?: string;
}

export interface SyncSpecResultItem {
  instanceType: string;
  canonicalModel?: string;
  metric: string;
  unitPrice: string;
  currency: string;
  source: string;
  action: "updated" | "skipped" | "error";
  description?: string;
  error?: string;
  quotes?: MarketQuote[];
}

export interface SyncSpecPricesResult {
  source: string;
  currency: string;
  fxRate: number;
  fxSource: string;
  channels?: MarketChannelStatus[];
  synced?: SyncSpecResultItem[];
  created: number;
  updated: number;
  skipped: number;
  errors?: number;
  items: SpecPrice[];
  total: number;
}

/** syncSpecPrices fetches live public cloud GPU/CPU market rates and updates InstanceType reference prices (Platform Admin only). */
export function syncSpecPrices(
  opts: { overwrite?: boolean; currency?: "CNY" | "USD"; refresh?: boolean } | boolean = false,
): Promise<SyncSpecPricesResult> {
  const body =
    typeof opts === "boolean"
      ? { overwrite: opts, currency: "CNY", refresh: true }
      : {
          overwrite: Boolean(opts.overwrite),
          currency: opts.currency ?? "CNY",
          refresh: opts.refresh ?? true,
        };
  return requestJSON("/api/v1/pricing?action=sync", undefined, {
    method: "POST",
    body,
  });
}

/** deleteSpecPrice deletes a spec price entry by id (Platform Admin only). */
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

/* ------------------------------------------------------------------ *
 * Commercial Billing in kubeport-cloud:
 *   - Wallets & member sub-wallets live inside Workspace (/wallet*).
 *   - Independent whole-node reservations (ResourcePoolOrders) manage
 *     Dedicated / SharedDevBox pools with live sellableNodes checks.
 * ------------------------------------------------------------------ */

/** Money is always an exact decimal string, never a JS number. */
export type Money = string;

export interface WalletRecord {
  id: string;
  workspace: string;
  owner?: string;
  currency: string;
  balance: Money;
  lowBalanceThreshold?: Money;
  purchaseLimit?: Money;
  suspended: boolean;
  updatedAt: string;
}

export interface WalletTransaction {
  id: string;
  entryId: string;
  walletId: string;
  workspace: string;
  owner?: string;
  type: "credit" | "debit" | "refund";
  amount: Money;
  currency: string;
  balanceBefore: Money;
  balanceAfter: Money;
  reason?: string;
  operator?: string;
  orderRef?: string;
  createdAt: string;
}

export interface PoolOrderQuote {
  currency: string;
  metric: string;
  unitPrice: Money;
  unitsPerNode: string;
  hoursPerDay: number;
  durationDays: number;
  nodeCount: number;
  totalPrice: Money;
  totalHours: number;
  sellableNodes?: number;
  walletBalance?: Money;
}

export interface ResourcePoolOrder {
  id: string;
  workspace: string;
  cluster: string;
  poolName: string;
  displayName?: string;
  mode: "Dedicated" | "SharedDevBox" | string;
  instanceType: string;
  nodeCount: number;
  durationDays: number;
  payer: "workspace" | "member" | string;
  payerName?: string;
  walletId: string;
  currency: string;
  unitPrice: Money;
  totalPrice: Money;
  chargedAmount: Money;
  refundedAmount?: Money;
  phase: string;
  allocatedNodes?: string[];
  reason?: string;
  startsAt?: string;
  expiresAt?: string;
  cancelRequested?: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface PoolOrderRequest {
  cluster?: string;
  poolName?: string;
  displayName?: string;
  mode?: "Dedicated" | "SharedDevBox";
  instanceType: string;
  nodeCount: number;
  durationDays: number;
  payer?: "workspace" | "member";
  owner?: string;
}

function billingPath(workspace: string, suffix: string): string {
  return `/api/v1/workspaces/${encodeURIComponent(workspace)}/${suffix}`;
}

/** getWorkspaceWallet ensures & reads one wallet (omit owner for workspace wallet). */
export function getWorkspaceWallet(workspace: string, owner?: string): Promise<WalletRecord> {
  const qs = owner ? `?owner=${encodeURIComponent(owner)}` : "";
  return request<WalletRecord>(billingPath(workspace, `wallet${qs}`), workspace);
}

/** listWallets lists wallets across authorized workspaces (optionally filtered to workspace). */
export function listWallets(workspace?: string): Promise<ListResponse<WalletRecord>> {
  const qs = workspace ? `?workspace=${encodeURIComponent(workspace)}` : "";
  return request<ListResponse<WalletRecord>>(`/api/v1/wallets${qs}`, workspace);
}

/** listWalletTransactions returns the append-only PG ledger, newest first. */
export function listWalletTransactions(
  workspace: string,
  owner?: string,
  limit = 100,
): Promise<ListResponse<WalletTransaction>> {
  const q = new URLSearchParams();
  if (owner) q.set("owner", owner);
  if (limit > 0) q.set("limit", String(limit));
  const qs = q.toString();
  return request<ListResponse<WalletTransaction>>(
    billingPath(workspace, `wallet/transactions${qs ? `?${qs}` : ""}`),
    workspace,
  );
}

/** mutateWallet credits, debits, or adjusts a wallet balance/thresholds (Platform Admin). */
export function mutateWallet(
  workspace: string,
  action: "credit" | "debit" | "set",
  body: {
    amount: Money;
    reason?: string;
    owner?: string;
    currency?: string;
    lowBalanceThreshold?: Money;
    purchaseLimit?: Money;
    suspended?: boolean;
  },
  idempotencyKey?: string,
): Promise<{ wallet: WalletRecord; transaction?: WalletTransaction; duplicate?: boolean }> {
  return requestJSON(billingPath(workspace, `wallet:${action}`), workspace, {
    method: "POST",
    body,
    idempotencyKey: idempotencyKey ?? newIdempotencyKey(),
  });
}

/** transferWallet allocates balance from workspace wallet to a member sub-wallet. */
export function transferWallet(
  workspace: string,
  body: { toOwner: string; amount: Money; reason?: string },
  idempotencyKey?: string,
): Promise<{ from: WalletRecord; to: WalletRecord }> {
  return requestJSON(billingPath(workspace, "wallet:transfer"), workspace, {
    method: "POST",
    body,
    idempotencyKey: idempotencyKey ?? newIdempotencyKey(),
  });
}

/** quotePoolOrder prices a reservation with live cluster sellableNodes & wallet balance. */
export function quotePoolOrder(
  workspace: string,
  req: PoolOrderRequest,
): Promise<PoolOrderQuote> {
  return requestJSON<PoolOrderQuote>(billingPath(workspace, "resourcePoolOrders:quote"), workspace, {
    method: "POST",
    body: req,
  });
}

/** createPoolOrder atomically debits wallet and enqueues workspace guaranteed quota provisioning. */
export function createPoolOrder(
  workspace: string,
  req: PoolOrderRequest,
  idempotencyKey?: string,
): Promise<ResourcePoolOrder> {
  return requestJSON<ResourcePoolOrder>(billingPath(workspace, "resourcePoolOrders"), workspace, {
    method: "POST",
    body: req,
    idempotencyKey: idempotencyKey ?? newIdempotencyKey(),
  });
}

export function listPoolOrders(workspace: string): Promise<ListResponse<ResourcePoolOrder>> {
  return request<ListResponse<ResourcePoolOrder>>(billingPath(workspace, "resourcePoolOrders"), workspace);
}

export function renewPoolOrder(
  workspace: string,
  id: string,
  addDays: number,
  idempotencyKey?: string,
): Promise<ResourcePoolOrder> {
  return requestJSON<ResourcePoolOrder>(
    billingPath(workspace, `resourcePoolOrders/${encodeURIComponent(id)}:renew`),
    workspace,
    {
      method: "POST",
      body: { addDays },
      idempotencyKey: idempotencyKey ?? newIdempotencyKey(),
    },
  );
}

export function cancelPoolOrder(
  workspace: string,
  id: string,
  reason?: string,
): Promise<ResourcePoolOrder> {
  return requestJSON<ResourcePoolOrder>(
    billingPath(workspace, `resourcePoolOrders/${encodeURIComponent(id)}:cancel`),
    workspace,
    {
      method: "POST",
      body: { reason },
    },
  );
}

// --- AI Gateway & Token Billing API -----------------------------------------

export interface AIModelBackend {
  id: string;
  provider?: string;
  baseUrl: string;
  cluster?: string;
  namespace?: string;
  serviceName?: string;
  upstreamModel?: string;
  apiKey?: string;
  hasApiKey?: boolean;
  weight?: number;
  priority?: number;
  enabled: boolean;
}

export interface AIModelRecord {
  name: string;
  displayName?: string;
  ownerWorkspace?: string;
  billingMode: "token" | "dedicated" | "free" | string;
  routingStrategy: "weighted" | "priority" | "least-latency" | string;
  backends: AIModelBackend[];
  inputPricePer1M?: string;
  cachedInputPricePer1M?: string;
  outputPricePer1M?: string;
  reasoningPricePer1M?: string;
  currency: string;
  maxContextTokens?: number;
  enabled: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface AIAPIKeyRecord {
  keyId: string;
  name?: string;
  prefix: string;
  workspace: string;
  walletOwner?: string;
  createdBy?: string;
  allowedModels?: string[];
  rpmLimit?: number;
  tpmLimit?: number;
  monthlyBudget?: string;
  expiresAt?: string;
  revoked?: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface CreatedAIAPIKey extends AIAPIKeyRecord {
  token: string;
}

export interface AITokenUsageRecord {
  requestId: string;
  workspace: string;
  walletOwner?: string;
  keyId?: string;
  model: string;
  backendId?: string;
  cluster?: string;
  billingMode: string;
  endpoint?: string;
  stream?: boolean;
  promptTokens: number;
  cachedInputTokens: number;
  completionTokens: number;
  reasoningTokens: number;
  totalTokens: number;
  estimated?: boolean;
  costAmount: string;
  currency: string;
  statusCode: number;
  latencyMs: number;
  ttftMs?: number;
  settlementBatchId?: string;
  createdAt: string;
}

export interface AITokenSettlement {
  batchId: string;
  workspace: string;
  walletOwner?: string;
  currency: string;
  requestCount: number;
  promptTokens: number;
  cachedInputTokens: number;
  completionTokens: number;
  reasoningTokens: number;
  totalTokens: number;
  amount: string;
  walletTxId?: string;
  settledAt: string;
}

export interface AIUsageSummary {
  totalRequests: number;
  promptTokens: number;
  cachedInputTokens: number;
  completionTokens: number;
  reasoningTokens: number;
  totalTokens: number;
  totalCost: string;
  currency: string;
}

export interface AIUsageResponse {
  workspace?: string;
  summary: AIUsageSummary;
  items: AITokenUsageRecord[];
  settlements?: AITokenSettlement[];
  total: number;
}

export function listAIModels(
  workspace?: string,
  enabledOnly?: boolean,
): Promise<ListResponse<AIModelRecord>> {
  const qp = new URLSearchParams();
  if (workspace) qp.set("workspace", workspace);
  if (enabledOnly) qp.set("enabledOnly", "true");
  const qs = qp.toString();
  return request<ListResponse<AIModelRecord>>(`/api/v1/ai/models${qs ? `?${qs}` : ""}`, workspace);
}

export function upsertAIModel(body: {
  name: string;
  displayName?: string;
  ownerWorkspace?: string;
  billingMode?: string;
  routingStrategy?: string;
  backends: AIModelBackend[];
  inputPricePer1M?: string;
  cachedInputPricePer1M?: string;
  outputPricePer1M?: string;
  reasoningPricePer1M?: string;
  currency?: string;
  maxContextTokens?: number;
  enabled?: boolean;
}): Promise<AIModelRecord> {
  return requestJSON<AIModelRecord>("/api/v1/ai/models", body.ownerWorkspace, {
    method: "POST",
    body,
  });
}

export function deleteAIModel(name: string): Promise<{ deleted: boolean; name: string }> {
  return requestJSON<{ deleted: boolean; name: string }>(
    `/api/v1/ai/models/${encodeURIComponent(name)}`,
    undefined,
    { method: "DELETE" },
  );
}

export function listWorkspaceAIKeys(workspace: string): Promise<ListResponse<AIAPIKeyRecord>> {
  return request<ListResponse<AIAPIKeyRecord>>(billingPath(workspace, "ai/keys"), workspace);
}

export function createWorkspaceAIKey(
  workspace: string,
  body: {
    name?: string;
    walletOwner?: string;
    allowedModels?: string[];
    rpmLimit?: number;
    tpmLimit?: number;
    monthlyBudget?: string;
    expiresAt?: string;
  },
): Promise<CreatedAIAPIKey> {
  return requestJSON<CreatedAIAPIKey>(billingPath(workspace, "ai/keys"), workspace, {
    method: "POST",
    body,
  });
}

export function revokeWorkspaceAIKey(
  workspace: string,
  keyId: string,
): Promise<{ revoked: boolean; workspace: string; keyId: string }> {
  return requestJSON<{ revoked: boolean; workspace: string; keyId: string }>(
    billingPath(workspace, `ai/keys/${encodeURIComponent(keyId)}:revoke`),
    workspace,
    { method: "POST" },
  );
}

function buildUsageQuery(params?: {
  workspace?: string;
  walletOwner?: string;
  keyId?: string;
  model?: string;
  from?: string;
  to?: string;
  limit?: number;
}): string {
  if (!params) return "";
  const qp = new URLSearchParams();
  if (params.workspace) qp.set("workspace", params.workspace);
  if (params.walletOwner) qp.set("walletOwner", params.walletOwner);
  if (params.keyId) qp.set("keyId", params.keyId);
  if (params.model) qp.set("model", params.model);
  if (params.from) qp.set("from", params.from);
  if (params.to) qp.set("to", params.to);
  if (params.limit && params.limit > 0) qp.set("limit", String(params.limit));
  const qs = qp.toString();
  return qs ? `?${qs}` : "";
}

export function getWorkspaceAIUsage(
  workspace: string,
  params?: { walletOwner?: string; keyId?: string; model?: string; from?: string; to?: string; limit?: number },
): Promise<AIUsageResponse> {
  const { ...rest } = params ?? {};
  return request<AIUsageResponse>(
    billingPath(workspace, `ai/usage${buildUsageQuery(rest)}`),
    workspace,
  );
}

export function listGlobalAIUsage(params?: {
  workspace?: string;
  walletOwner?: string;
  keyId?: string;
  model?: string;
  from?: string;
  to?: string;
  limit?: number;
}): Promise<AIUsageResponse> {
  return request<AIUsageResponse>(`/api/v1/ai/usage${buildUsageQuery(params)}`);
}

export function settleAIBilling(
  force = true,
): Promise<{ settlements: AITokenSettlement[]; total: number }> {
  return requestJSON<{ settlements: AITokenSettlement[]; total: number }>(
    "/api/v1/ai/billing:settle",
    undefined,
    {
      method: "POST",
      body: { force },
    },
  );
}
