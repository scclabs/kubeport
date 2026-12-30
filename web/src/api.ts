/**
 * The kubeport console API client.
 *
 * The console is served by kp-apiserver from the same origin as `/v1`, so a
 * request needs no proxy: it attaches the active Bearer credential and speaks
 * the same aggregated OpenAPI 3.1 REST API. The credential lives in
 * localStorage (or sessionStorage for ephemeral jump-link callbacks) and never
 * in a cookie, so a cross-site request cannot ride the operator's authority.
 *
 * Namespace scope is carried in the URL (`/v1/namespaces/{ns}/{resource}`),
 * which is the only form kp-apiserver's zero-translation passthrough accepts.
 * The console keeps calling this scope a "workspace" because a Workspace CR
 * owns a namespace and that is the term operators see.
 */

import {
  currentAccount,
  decodeJwtClaims,
  isExpired,
  keyAccountId,
  listAccounts,
  patchAccount,
  removeAccount,
  saveAccount,
  setActiveAccount,
  subscribeAccounts,
  type Account,
} from "./auth";
import { removeAccount as forgetSavedAccount } from "./accounts";
import { RESOURCE_BY_ID } from "./resources/definitions";

// ---------------------------------------------------------------------------
// Errors and the one fetch path
// ---------------------------------------------------------------------------

export interface APIErrorBody {
  code?: string;
  message?: string;
  hint?: string;
  retryable?: boolean;
}

export class APIError extends Error {
  code: string;
  hint?: string;
  retryable: boolean;
  status: number;

  constructor(status: number, body: APIErrorBody | null) {
    super(body?.message || `request failed with HTTP ${status}`);
    this.name = "APIError";
    this.status = status;
    this.code = body?.code || `HTTP_${status}`;
    this.hint = body?.hint;
    this.retryable = body?.retryable ?? status >= 500;
  }
}

export const UNAUTHORIZED_EVENT = "kp:unauthorized";

interface OIDCDiscovery {
  authorization_endpoint?: string;
  token_endpoint?: string;
  userinfo_endpoint?: string;
}

const discoveryCache = new Map<string, OIDCDiscovery>();

function isLoopbackHost(hostname: string): boolean {
  return hostname === "localhost" || hostname === "127.0.0.1" || hostname === "[::1]" || hostname === "::1";
}

/**
 * assertSafeOIDCEndpoint enforces HTTPS on every IdP URL except loopback dev
 * servers (`http://localhost` / `http://127.0.0.1`), preventing token or code
 * leakage over plaintext HTTP or non-HTTP schemes.
 */
export function assertSafeOIDCEndpoint(endpoint: string, field: string): string {
  let parsed: URL;
  try {
    parsed = new URL(endpoint);
  } catch {
    throw new Error(`the IdP discovery document has an invalid ${field}`);
  }
  if (parsed.protocol === "https:") {
    return parsed.toString();
  }
  if (parsed.protocol === "http:" && isLoopbackHost(parsed.hostname)) {
    return parsed.toString();
  }
  throw new Error(`the IdP ${field} must use https (or loopback http for local development)`);
}

/** Fetch and cache an IdP's discovery document. */
export async function oidcDiscovery(issuer: string): Promise<OIDCDiscovery> {
  const clean = assertSafeOIDCEndpoint(issuer, "issuer").replace(/\/+$/, "");
  const cached = discoveryCache.get(clean);
  if (cached) {
    return cached;
  }
  const res = await fetch(`${clean}/.well-known/openid-configuration`, {
    headers: { Accept: "application/json" },
  });
  if (!res.ok) {
    throw new APIError(res.status, {
      message: `OIDC discovery failed with HTTP ${res.status}`,
      hint: `check that ${clean}/.well-known/openid-configuration is reachable from the browser`,
    });
  }
  const doc = (await res.json()) as OIDCDiscovery;
  discoveryCache.set(clean, doc);
  return doc;
}

let refreshInFlight: Promise<boolean> | null = null;

async function refreshOIDC(account: Account): Promise<boolean> {
  if (refreshInFlight) {
    return refreshInFlight;
  }
  refreshInFlight = (async () => {
    if (!account.issuer || !account.clientId || !account.refreshToken) {
      return false;
    }
    try {
      const discovery = await oidcDiscovery(account.issuer);
      if (!discovery.token_endpoint) {
        return false;
      }
      const tokenEndpoint = assertSafeOIDCEndpoint(discovery.token_endpoint, "token_endpoint");
      const body = new URLSearchParams({
        grant_type: "refresh_token",
        client_id: account.clientId,
        refresh_token: account.refreshToken,
      });
      const res = await fetch(tokenEndpoint, {
        method: "POST",
        headers: { "Content-Type": "application/x-www-form-urlencoded" },
        body,
      });
      if (!res.ok) {
        return false;
      }
      const token = (await res.json()) as {
        access_token?: string;
        refresh_token?: string;
        expires_in?: number;
      };
      if (!token.access_token) {
        return false;
      }
      patchAccount(account.id, {
        token: token.access_token,
        refreshToken: token.refresh_token || account.refreshToken,
        expiresAt: token.expires_in ? Date.now() + token.expires_in * 1000 : undefined,
      });
      return true;
    } catch {
      return false;
    } finally {
      refreshInFlight = null;
    }
  })();
  return refreshInFlight;
}

function headersFor(account: Account | undefined, init?: HeadersInit): Headers {
  const headers = new Headers(init);
  if (!headers.has("Accept")) {
    headers.set("Accept", "application/json");
  }
  if (account?.token && !headers.has("Authorization")) {
    headers.set("Authorization", `Bearer ${account.token}`);
  }
  return headers;
}

/**
 * apiFetch performs one authenticated request. OIDC tokens are refreshed once
 * transparently before expiry or after a single 401.
 */
export async function apiFetch(path: string, init: RequestInit = {}): Promise<Response> {
  let account = currentAccount();
  if (account && isExpired(account)) {
    await refreshOIDC(account);
    account = currentAccount();
  }

  const headers = headersFor(account, init.headers);
  const res = await fetch(path, { ...init, headers });

  if (res.status === 401 && account?.kind === "oidc" && account.refreshToken) {
    if (await refreshOIDC(account)) {
      const retry = await fetch(path, {
        ...init,
        headers: headersFor(currentAccount(), init.headers),
      });
      if (retry.status === 401) {
        window.dispatchEvent(new CustomEvent(UNAUTHORIZED_EVENT));
      }
      return retry;
    }
    window.dispatchEvent(new CustomEvent(UNAUTHORIZED_EVENT));
  } else if (res.status === 401) {
    window.dispatchEvent(new CustomEvent(UNAUTHORIZED_EVENT));
  }
  return res;
}

async function errorFrom(res: Response): Promise<APIError> {
  let body: APIErrorBody | null = null;
  try {
    body = (await res.json()) as APIErrorBody;
  } catch {
    body = null;
  }
  return new APIError(res.status, body);
}

export async function apiJSON<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers);
  if (init.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  const res = await apiFetch(path, { ...init, headers });
  if (!res.ok) {
    throw await errorFrom(res);
  }
  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}

export async function apiText(path: string, init: RequestInit = {}): Promise<string> {
  const res = await apiFetch(path, init);
  if (!res.ok) {
    throw await errorFrom(res);
  }
  return res.text();
}

export interface RequestOptions {
  method?: string;
  body?: unknown;
  headers?: HeadersInit;
}

/** requestJSON is the shared fetch path for the console's typed calls. */
async function requestJSON<T>(
  path: string,
  init: RequestOptions = {},
): Promise<T> {
  const headers = new Headers(init.headers);
  headers.set("Accept", "application/json");
  if (init.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  const res = await apiFetch(path, {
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

function request<T>(path: string): Promise<T> {
  return requestJSON<T>(path);
}

// ---------------------------------------------------------------------------
// Wire types
// ---------------------------------------------------------------------------

export interface VersionInfo {
  version: string;
  commit?: string;
  buildDate?: string;
  brand?: string;
  cluster?: string;
  issuer?: string;
  jwksUrl?: string;
}

export interface OIDCConfig {
  enabled: boolean;
  issuer?: string;
  clientId?: string;
  scopes?: string[];
  redirectUri?: string;
}

export interface WorkspaceIdentityConfig {
  enabled: boolean;
  accountsNamespace?: string;
  managersNamespace?: string;
}

export interface AuthConfig {
  /** "keys" | "anonymous" | "oidc" */
  mode: string;
  anonymous: boolean;
  oidc?: OIDCConfig;
  workspace?: WorkspaceIdentityConfig;
  /** Static API keys and workspace SA tokens are accepted as Bearer credentials. */
  key?: boolean;
}

/** AuthMethods is which credential routes the gateway offers. */
export type AuthMethods = AuthConfig;

export interface Whoami {
  user?: string;
  keyID?: string;
  principal?: string;
  platformAdmin?: boolean;
  groups?: string[];
  workspaces?: string[];
  isClusterAdmin?: boolean;
  namespaces?: string[];
  scopes?: string[];
  role?: PlatformRole;
  canManageUsers?: boolean;
}

/** PlatformRole is the gateway's four-tier caller role. */
export type PlatformRole =
  | "cluster-admin"
  | "workspace-admin"
  | "workspace-member"
  | "workspace-viewer";

export interface DiagnoseCondition {
  type: string;
  status: string;
  reason?: string;
  message?: string;
  lastTransitionTime?: string;
}

export interface DiagnoseEvent {
  involvedKind?: string;
  involvedName?: string;
  reason?: string;
  message?: string;
  count?: number;
  lastSeen?: string;
}

export interface DiagnoseContainerStatus {
  name: string;
  ready: boolean;
  restartCount: number;
  state?: string;
  reason?: string;
  exitCode?: number;
  previousCrashLog?: string[];
}

export interface DiagnosePodStatus {
  name: string;
  phase?: string;
  node?: string;
  nodeName?: string;
  ready?: boolean;
  restarts?: number;
  reason?: string;
  message?: string;
  containers?: DiagnoseContainerStatus[];
}

export interface DiagnoseQueue {
  workloadName: string;
  queueName?: string;
  admitted: boolean;
  reason?: string;
  message?: string;
}

export interface DiagnoseResult {
  kind: string;
  name: string;
  namespace: string;
  phase?: string;
  reason?: string;
  message?: string;
  conditions?: DiagnoseCondition[];
  queue?: DiagnoseQueue;
  pods?: DiagnosePodStatus[];
  events?: DiagnoseEvent[];
  hints?: string[];
}

export interface FileSessionMount {
  name: string;
  claimName: string;
  /** Legacy alias kept optional for backwards compatibility. */
  claim?: string;
  path: string;
  readOnly?: boolean;
}

export interface FileSessionResult {
  namespace: string;
  url?: string;
  authMode?: string;
  fileServerPhase?: string;
  accessToken: string;
  tokenType: string;
  expiresAt?: string;
  mounts?: FileSessionMount[];
}

export interface StorageClassView {
  name: string;
  displayName?: string;
  supportedAccessModes?: string[];
  defaultAccessMode?: string;
  allowVolumeExpansion: boolean;
  volumeBindingMode?: string;
  reclaimPolicy?: string;
  isDefault: boolean;
  isDefaultShared?: boolean;
}

export interface STSTokenResponse {
  accessToken: string;
  tokenType: string;
  expiresIn: number;
  expiresAt: string;
  kid?: string;
}

/** Cluster is the single cluster this gateway serves. */
export interface Cluster {
  name: string;
  displayName?: string;
  region?: string;
  phase?: string;
  kubernetesVersion?: string;
  ready: boolean;
}

/** ManagedCluster is kept for component compatibility; kubeport is single-cluster. */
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
  workloads?: Record<string, number>;
  volumes?: number;
  namespaces?: number;
  workspace?: Record<string, unknown>;
  totalClusters?: number;
  healthyClusters?: number;
  clusters?: ClusterOverviewItem[];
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

export interface ProjectedObject {
  kind: string;
  name: string;
  namespace?: string;
  createdAt?: string;
  labels?: Record<string, string>;
  phase?: string;
  status?: Record<string, unknown>;
}

export interface ListResponse<T> {
  items: T[];
  total: number;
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

export interface LogsResult {
  text: string;
  pod?: string;
  container?: string;
}

export interface ExecResult {
  pod?: string;
  stdout: string;
  stderr: string;
  exitCode: number;
  truncated?: boolean;
}

export interface ApplyResult {
  kind: string;
  name: string;
  action: "created" | "configured" | string;
  cluster: string;
}

export interface DeleteResult {
  deleted: boolean;
  kind?: string;
  name?: string;
  reason?: string;
}

export interface FlavorAvailability {
  cluster: string;
  pool: string;
  flavor: string;
  gpus?: number;
  gpuType?: string;
  freeGPU: number;
  reclaimableSpotGPU?: number;
  physicalStartable: number;
  startable: number;
  state: string;
  reason?: string;
}

export type InstanceTypeAvailabilityState = "available" | "queue_required" | "exceeds_quota";

export interface InstanceTypeAvailability {
  cluster?: string;
  flavor: string;
  displayName?: string;
  cpu?: string;
  memory?: string;
  resourcePools?: string[];
  hardwareFamily: string;
  gpus?: number;
  gpuType?: string;
  gpuMemoryGiB?: number;
  rdma?: boolean;
  systemDiskGiB?: number;
  phase?: string;
  freeGPU?: number;
  physicalStartable: number;
  startable: number;
  state: InstanceTypeAvailabilityState | string;
  reason?: string;
}

export interface ClusterInventoryView {
  cluster: string;
  synced: boolean;
  error?: string;
  availability: FlavorAvailability[];
  instanceTypes?: InstanceTypeAvailability[];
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
}

/** MetricTotal is one metered usage metric, summed across the cluster. */
export interface MetricTotal {
  metric: string;
  quantity: string;
  amount?: string;
  currency?: string;
  records: number;
}

export interface SpecUsageTotal {
  instanceType: string;
  kind?: string;
  resourcePool?: string;
  metric: string;
  quantity: string;
  unitPrice?: string;
  amount?: string;
  currency?: string;
  records: number;
}

export type UsageGroupBy = "instanceType" | "workload" | "kind";

export interface ClusterMeters {
  cluster: string;
  totals: MetricTotal[];
  byInstanceType?: SpecUsageTotal[];
  recordCount: number;
}

export interface UsageTotals {
  workspace?: string;
  from?: string;
  to?: string;
  groupBy?: UsageGroupBy;
  totals: MetricTotal[];
  byInstanceType?: SpecUsageTotal[];
  clusters: ClusterMeters[];
  errors?: string[];
}

// ---------------------------------------------------------------------------
// Credential storage (API key or OIDC token, never a cookie)
// ---------------------------------------------------------------------------

/** API_KEY_EVENT fires after a credential change so every view reloads. */
export const API_KEY_EVENT = "kp:api-key-changed";

export function storedKey(): string {
  return currentAccount()?.token ?? "";
}

export function storeKey(key: string): void {
  const trimmed = key.trim();
  if (!trimmed) {
    const account = currentAccount();
    if (account) {
      removeAccount(account.id);
    }
    return;
  }
  const existing = listAccounts().items.find((item) => item.token === trimmed);
  if (existing) {
    setActiveAccount(existing.id);
    return;
  }
  const jwt = decodeJwtClaims(trimmed);
  saveAccount({
    id: keyAccountId(trimmed),
    label: jwt ? "Workspace Token" : "API key",
    kind: jwt ? "workspace" : "key",
    token: trimmed,
    expiresAt: jwt?.expiresAtMs,
  });
}

export function subscribeKey(fn: () => void): () => void {
  const unsubscribe = subscribeAccounts(fn);
  const onLocal = () => fn();
  window.addEventListener(API_KEY_EVENT, onLocal);
  return () => {
    unsubscribe();
    window.removeEventListener(API_KEY_EVENT, onLocal);
  };
}

/**
 * True when the active credential is an OIDC access token rather than a static
 * API key. The console labels saved accounts by this: "session" is the cloud
 * vocabulary for an IdP-issued token.
 */
export function isSession(_key: string = storedKey()): boolean {
  const kind = currentAccount()?.kind;
  return kind === "oidc" || kind === "workspace";
}

export function newIdempotencyKey(): string {
  const rand = globalThis.crypto?.randomUUID?.();
  return rand ?? `kp_web_${Date.now()}_${Math.random().toString(36).slice(2)}`;
}

// ---------------------------------------------------------------------------
// Paths
// ---------------------------------------------------------------------------

function isNamespaced(kind: string): boolean {
  const def = RESOURCE_BY_ID[kind];
  return def ? def.namespaced : true;
}

/**
 * collectionPath resolves the aggregated REST path for one collection.
 *
 * Namespaced kinds live under `/v1/namespaces/{ns}/...`; an empty namespace
 * asks for the cluster-wide list, which kp-apiserver allows only for a
 * cluster-admin (and which is what "all workspaces" means to an admin).
 */
export function collectionPath(collection: string, workspace?: string, name?: string): string {
  const enc = encodeURIComponent;
  const ns = workspace?.trim();
  let base: string;
  if (isNamespaced(collection) && ns) {
    base = `/v1/namespaces/${enc(ns)}/${enc(collection)}`;
  } else {
    base = `/v1/${enc(collection)}`;
  }
  return name ? `${base}/${enc(name)}` : base;
}

/** v1CollectionPath is the canonical AIP-style path built by the cloud console. */
export function v1CollectionPath(collection: string, workspace?: string, name?: string): string {
  return collectionPath(collection, workspace, name);
}

/**
 * instanceTypes serves a flat catalog on GET; `?raw=1` switches it back to the
 * aggregated manifest list/detail the console renders. Writes always take the
 * passthrough route, so only reads need the flag.
 */
function withRawFlag(kind: string, params?: Record<string, string>): string {
  if (kind !== "instancetypes") {
    return "";
  }
  const q = new URLSearchParams(params ?? {});
  q.set("raw", "1");
  return `?${q.toString()}`;
}

function itemPath(kind: string, name: string, workspace?: string): string {
  return collectionPath(kind, workspace, name);
}

// ---------------------------------------------------------------------------
// Resource reads and writes
// ---------------------------------------------------------------------------

function pluralForKind(kind: string | undefined): string | undefined {
  if (!kind) {
    return undefined;
  }
  for (const def of Object.values(RESOURCE_BY_ID)) {
    if (def.kind === kind) {
      return def.id;
    }
  }
  return undefined;
}

interface K8sList<T = Record<string, unknown>> {
  items?: T[];
  metadata?: Record<string, unknown>;
}

/** listFull reads every object of a kind with its full manifest. */
export async function listFull(
  kind: string,
  workspace?: string,
  extraParams?: Record<string, string>,
  _cluster?: string,
): Promise<Array<Record<string, unknown>>> {
  const q = new URLSearchParams(extraParams ?? {});
  const qs = kind === "instancetypes" ? withRawFlag(kind, extraParams) : q.toString() ? `?${q}` : "";
  const list = await requestJSON<K8sList>(`${collectionPath(kind, workspace)}${qs}`);
  return list.items ?? [];
}

/** getKind reads one object by name. */
export async function getKind(
  kind: string,
  name: string,
  workspace?: string,
  _cluster?: string,
): Promise<Record<string, unknown>> {
  return request<Record<string, unknown>>(`${itemPath(kind, name, workspace)}${withRawFlag(kind)}`);
}

/** fetchFull is getKind under the cloud console's name. */
export function fetchFull(
  kind: string,
  name: string,
  workspace?: string,
  cluster?: string,
): Promise<Record<string, unknown>> {
  return getKind(kind, name, workspace, cluster);
}

/**
 * createKind creates a resource from a flat spec payload.
 *
 * The guided forms produce `{ name, ...specFields }`; kp-apiserver's
 * passthrough expects a Kubernetes object, so the client wraps it here. A
 * caller that already built a manifest is passed through untouched.
 */
export function createKind(
  kind: string,
  payload: Record<string, unknown>,
  workspace?: string,
  _cluster?: string,
): Promise<ProjectedObject & Record<string, unknown>> {
  const def = RESOURCE_BY_ID[kind];
  let body: Record<string, unknown>;
  if (typeof payload.apiVersion === "string" && typeof payload.kind === "string") {
    body = payload;
  } else {
    const { name, workspace: _ignored, labels, ...spec } = payload;
    const metadata: Record<string, unknown> = { name: String(name ?? "") };
    if (def?.namespaced && workspace) {
      metadata.namespace = workspace;
    }
    // Some kinds (DevBox instance type, Kueue queue) are selected through
    // labels rather than spec fields, so a flat payload may carry them.
    if (labels && typeof labels === "object") {
      metadata.labels = labels;
    }
    body = {
      apiVersion: def?.apiVersion,
      kind: def?.kind,
      metadata,
      spec,
    };
  }
  return requestJSON<ProjectedObject & Record<string, unknown>>(
    collectionPath(kind, workspace),
    { method: "POST", body },
  );
}

/** deleteKind deletes one object; a missing object is a soft success. */
export async function deleteKind(
  kind: string,
  name: string,
  workspace?: string,
  _cluster?: string,
): Promise<DeleteResult> {
  const res = await apiFetch(itemPath(kind, name, workspace), { method: "DELETE" });
  if (res.status === 404) {
    return { deleted: false, kind, name, reason: "not found" };
  }
  if (!res.ok) {
    throw await errorFrom(res);
  }
  return { deleted: true, kind, name };
}

/** Strip server-managed fields that server-side apply rejects. */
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

/**
 * applyManifest server-side applies a whole manifest, the only write path for
 * editing an existing object (there is no semantic PATCH endpoint).
 */
export async function applyManifest(
  manifest: Record<string, unknown>,
  workspace?: string,
  _cluster?: string,
): Promise<ApplyResult> {
  const meta = (manifest.metadata ?? {}) as Record<string, unknown>;
  const kind = typeof manifest.kind === "string" ? manifest.kind : "";
  const plural = pluralForKind(kind);
  if (!plural) {
    throw new APIError(400, {
      code: "UNSUPPORTED_KIND",
      message: `kind ${kind || "(missing)"} is not served by this gateway`,
      hint: "see GET /v1/openapi.json for supported resources",
    });
  }
  const name = String(meta.name ?? "");
  if (!name) {
    throw new APIError(400, { code: "INVALID", message: "manifest.metadata.name is required" });
  }
  const ns = typeof meta.namespace === "string" && meta.namespace ? meta.namespace : workspace;
  const path = `${itemPath(plural, name, ns)}?fieldManager=kp-console&force=true`;
  const res = await apiFetch(path, {
    method: "PATCH",
    headers: {
      "Content-Type": "application/apply-patch+yaml",
      Accept: "application/json",
    },
    body: JSON.stringify(cleanForApply(manifest)),
  });
  if (!res.ok) {
    throw await errorFrom(res);
  }
  return { kind, name, action: "configured", cluster: "" };
}

/**
 * patchKindMerge sends a JSON Merge Patch (`application/merge-patch+json`) to
 * update specific CRD fields (such as `spec.desiredState`, `spec.suspend`,
 * `spec.restore`, or `Workspace.spec`) without rewriting unrelated fields.
 */
export function patchKindMerge(
  kind: string,
  name: string,
  patch: Record<string, unknown>,
  workspace?: string,
): Promise<Record<string, unknown>> {
  return requestJSON<Record<string, unknown>>(itemPath(kind, name, workspace), {
    method: "PATCH",
    headers: { "Content-Type": "application/merge-patch+json" },
    body: patch,
  });
}

/**
 * diagnoseKind calls the gateway's 8-hop owner-graph `:diagnose` endpoint for
 * workloads or PersistentVolumeClaims.
 */
export function diagnoseKind(
  kind: string,
  name: string,
  workspace: string,
): Promise<DiagnoseResult> {
  return request<DiagnoseResult>(`${itemPath(kind, name, workspace)}:diagnose`);
}

/**
 * execWorkload executes a non-interactive command inside a workload pod via `:exec`.
 */
export function execWorkload(
  kind: string,
  name: string,
  command: string[],
  workspace: string,
  opts: {
    container?: string;
    pod?: string;
    role?: string;
    rank?: number;
    replica?: number;
    timeoutSeconds?: number;
  } = {},
): Promise<ExecResult> {
  const body: Record<string, unknown> = { command };
  if (opts.container) body.container = opts.container;
  if (opts.pod) body.pod = opts.pod;
  if (opts.role) body.role = opts.role;
  if (opts.rank !== undefined) body.rank = opts.rank;
  if (opts.replica !== undefined) body.replica = opts.replica;
  if (opts.timeoutSeconds !== undefined && opts.timeoutSeconds > 0) {
    body.timeoutSeconds = opts.timeoutSeconds;
  }
  return requestJSON<ExecResult>(`${itemPath(kind, name, workspace)}:exec`, {
    method: "POST",
    body,
  });
}

/**
 * openVolumeFileSession wakes `FileServer/default` in the namespace and mints
 * a short-lived Ed25519 STS token for HTTP file browsing (`kubectl ffs`).
 */
export function openVolumeFileSession(
  workspace: string,
  scope?: "files:rw" | "files:ro",
  ttlSeconds = 900,
): Promise<FileSessionResult> {
  return requestJSON<FileSessionResult>(
    `/v1/namespaces/${encodeURIComponent(workspace)}/volumes:file-session`,
    {
      method: "POST",
      body: scope ? { scope, ttlSeconds } : { ttlSeconds },
    },
  );
}

/**
 * actKind invokes the gateway's fixed troubleshooting action vocabulary.
 *
 * kubeport exposes diagnose/logs/exec only; business lifecycle verbs stay in
 * the operators' CRDs, so a UI action that is not one of these is not offered.
 */
export async function actKind(
  kind: string,
  name: string,
  action: string,
  body: Record<string, unknown> = {},
  workspace?: string,
  _cluster?: string,
): Promise<Record<string, unknown>> {
  const path = `${itemPath(kind, name, workspace)}:${encodeURIComponent(action)}`;
  if (action === "diagnose" || action === "logs") {
    return request<Record<string, unknown>>(path);
  }
  return requestJSON<Record<string, unknown>>(path, { method: "POST", body });
}

/** fetchLogs reads recent workload logs (`GET …/{name}:logs`). */
export interface FetchLogsOptions {
  container?: string;
  pod?: string;
  role?: string;
  rank?: number;
  replica?: number;
  tailLines?: number;
  previous?: boolean;
  cluster?: string;
}

function buildLogsURL(
  kind: string,
  name: string,
  workspace: string,
  opts: FetchLogsOptions & { follow?: boolean } = {},
): string {
  const q = new URLSearchParams();
  if (opts.tailLines && opts.tailLines > 0) {
    q.set("tailLines", String(opts.tailLines));
  }
  if (opts.container) {
    q.set("container", opts.container);
  }
  if (opts.pod) {
    q.set("pod", opts.pod);
  }
  if (opts.role) {
    q.set("role", opts.role);
  }
  if (opts.rank !== undefined && Number.isInteger(opts.rank) && opts.rank >= 0) {
    q.set("rank", String(opts.rank));
  }
  if (opts.replica !== undefined && Number.isInteger(opts.replica) && opts.replica >= 0) {
    q.set("replica", String(opts.replica));
  }
  if (opts.previous) {
    q.set("previous", "true");
  }
  if (opts.follow) {
    q.set("follow", "true");
  }
  return `${itemPath(kind, name, workspace)}:logs${q.toString() ? `?${q.toString()}` : ""}`;
}

export async function fetchLogs(
  kind: string,
  name: string,
  workspace: string,
  opts: FetchLogsOptions = {},
): Promise<LogsResult> {
  const res = await apiFetch(buildLogsURL(kind, name, workspace, opts), {
    headers: { Accept: "text/plain, application/json" },
  });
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

/** streamLogs follows workload logs via `GET …/{name}:logs?follow=true`. */
export async function streamLogs(
  kind: string,
  name: string,
  workspace: string,
  opts: FetchLogsOptions,
  callbacks: {
    signal: AbortSignal;
    onMeta?: (meta: { pod?: string; container?: string }) => void;
    onChunk: (chunk: string) => void;
  },
): Promise<void> {
  const res = await apiFetch(buildLogsURL(kind, name, workspace, { ...opts, follow: true }), {
    headers: { Accept: "text/plain, application/json" },
    signal: callbacks.signal,
  });
  if (!res.ok) {
    const text = await res.text();
    let body: APIErrorBody | null = null;
    try {
      body = JSON.parse(text) as APIErrorBody;
    } catch {
      body = null;
    }
    throw new APIError(res.status, body);
  }
  callbacks.onMeta?.({
    pod: res.headers.get("X-Kubeport-Pod") ?? undefined,
    container: res.headers.get("X-Kubeport-Container") ?? undefined,
  });
  if (!res.body) {
    const text = await res.text();
    if (text) callbacks.onChunk(text);
    return;
  }
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      if (value) {
        const text = decoder.decode(value, { stream: true });
        if (text) callbacks.onChunk(text);
      }
    }
    const tail = decoder.decode();
    if (tail) callbacks.onChunk(tail);
  } finally {
    reader.releaseLock();
  }
}

/** listStorageClasses reads the curated StorageClass catalog (no CSI parameters). */
export async function listStorageClasses(workspace?: string): Promise<StorageClassView[]> {
  const ws = workspace?.trim();
  const path = ws
    ? `/v1/namespaces/${encodeURIComponent(ws)}/storageclasses`
    : "/v1/storageclasses";
  const res = await requestJSON<{ items?: StorageClassView[] }>(path);
  return res.items ?? [];
}

/** mintSTSToken issues a short-lived Ed25519 STS JWT for data-plane services. */
export async function mintSTSToken(
  workspace: string,
  opts: { audience?: string; scope?: string; resource?: string; ttlSeconds?: number } = {},
): Promise<STSTokenResponse> {
  const body: Record<string, unknown> = {};
  if (workspace.trim()) body.namespace = workspace.trim();
  if (opts.audience?.trim()) body.audience = opts.audience.trim();
  if (opts.scope?.trim()) body.scope = opts.scope.trim();
  if (opts.resource?.trim()) body.resource = opts.resource.trim();
  if (opts.ttlSeconds && opts.ttlSeconds > 0) body.ttl_seconds = Math.floor(opts.ttlSeconds);
  const raw = await requestJSON<{
    access_token?: string;
    token_type?: string;
    expires_in?: number;
    expires_at?: string;
    kid?: string;
  }>("/v1/sts/token", { method: "POST", body });
  return {
    accessToken: raw.access_token ?? "",
    tokenType: raw.token_type ?? "Bearer",
    expiresIn: raw.expires_in ?? 0,
    expiresAt: raw.expires_at ?? "",
    kid: raw.kid,
  };
}

/** execSandbox runs one command in a workload (non-interactive `:exec`). */
export function execSandbox(
  claim: string,
  command: string[],
  workspace?: string,
  container?: string,
  _cluster?: string,
): Promise<ExecResult> {
  return requestJSON<ExecResult>(`${itemPath("devboxes", claim, workspace)}:exec`, {
    method: "POST",
    body: container ? { command, container } : { command },
  });
}

// ---------------------------------------------------------------------------
// Gateway metadata and identity
// ---------------------------------------------------------------------------

export function serverVersion(): Promise<VersionInfo> {
  return request<VersionInfo>("/v1/version");
}

/** whoami reports the authenticated identity in the console's vocabulary. */
export async function whoami(): Promise<Whoami> {
  const raw = await request<Whoami>("/v1/whoami");
  return normalizeWhoami(raw);
}

function normalizeWhoami(raw: Whoami): Whoami {
  const workspaces = raw.workspaces ?? raw.namespaces ?? [];
  const admin = raw.platformAdmin ?? raw.isClusterAdmin ?? workspaces.includes("*");
  return {
    user: raw.user,
    keyID: raw.keyID,
    principal: raw.principal ?? raw.user,
    platformAdmin: admin,
    isClusterAdmin: admin,
    groups: raw.groups ?? [],
    workspaces,
    namespaces: workspaces,
    scopes: raw.scopes,
    role: raw.role ?? (admin ? "cluster-admin" : "workspace-member"),
    canManageUsers: raw.canManageUsers ?? admin,
  };
}

/**
 * verifyToken checks a pasted bearer token without disturbing the active
 * account. The kubeport console's login page calls it before persisting a token.
 */
export async function verifyToken(token: string): Promise<Whoami> {
  const res = await fetch("/v1/whoami", {
    headers: { Accept: "application/json", Authorization: `Bearer ${token.trim()}` },
  });
  if (!res.ok) {
    let body: APIErrorBody | null = null;
    try {
      body = (await res.json()) as APIErrorBody;
    } catch {
      body = null;
    }
    throw new APIError(res.status, body);
  }
  return normalizeWhoami((await res.json()) as Whoami);
}

/** authMethods returns the public credential modes the gateway offers. */
export async function authMethods(): Promise<AuthMethods> {
  return requestJSON<AuthMethods>("/v1/auth/config");
}

/** logout forgets the active credential locally, in both the credential and switcher stores. */
export async function logout(): Promise<void> {
  const account = currentAccount();
  if (!account) {
    return;
  }
  if (account.token) {
    forgetSavedAccount(account.token);
  }
  removeAccount(account.id);
}

// ---------------------------------------------------------------------------
// Cluster overview, inventory, usage
// ---------------------------------------------------------------------------

interface RawOverview {
  cluster?: Cluster;
  pods?: { running?: number; total?: number };
  workloads?: Record<string, number>;
  volumes?: number;
  namespaces?: number;
  workspace?: Record<string, unknown>;
}

/**
 * getOverview reads the cluster snapshot. A namespace-scoped caller must pass
 * its workspace: `/v1/overview` without a namespace is cluster-admin only.
 */
export async function getOverview(workspace?: string): Promise<ClusterOverview> {
  const ns = workspace?.trim();
  const raw = await request<RawOverview>(
    ns ? `/v1/overview?namespace=${encodeURIComponent(ns)}` : "/v1/overview",
  );
  const cluster = raw.cluster ?? { name: "", ready: true };
  return {
    cluster,
    pods: raw.pods
      ? { running: raw.pods.running ?? 0, total: raw.pods.total ?? 0 }
      : undefined,
    workloads: raw.workloads,
    volumes: raw.volumes,
    namespaces: raw.namespaces,
    workspace: raw.workspace,
    totalClusters: 1,
    healthyClusters: cluster.ready ? 1 : 0,
    clusters: [
      {
        cluster: cluster.name,
        region: cluster.region,
        reachable: cluster.ready !== false,
        overview: { cluster, pods: raw.pods ? { running: raw.pods.running ?? 0, total: raw.pods.total ?? 0 } : undefined },
      },
    ],
  };
}

export function getFleetOverview(workspace?: string): Promise<ClusterOverview> {
  return getOverview(workspace);
}

export async function workspaceOverview(workspace: string): Promise<WorkspaceOverview> {
  const raw = await request<{
    namespace?: string;
    workloads?: Record<string, number>;
    volumes?: number;
  }>(`/v1/namespaces/${encodeURIComponent(workspace)}/overview`);
  return {
    workspace,
    namespace: raw.namespace ?? workspace,
    clusters: [
      {
        cluster: "",
        ready: true,
        objects: { ...(raw.workloads ?? {}), volumes: raw.volumes ?? 0 },
      },
    ],
  };
}

interface RawInstanceType {
  name: string;
  displayName?: string;
  cpu?: string;
  memory?: string;
  gpus?: number;
  gpuModel?: string;
  gpuMemoryGiB?: number;
  rdma?: boolean;
  systemDiskGiB?: number;
  resourcePools?: string[];
  schedulableCount?: number;
  phase?: string;
}

function inventoryItem(item: RawInstanceType): InstanceTypeAvailability {
  const startable = item.schedulableCount ?? 0;
  return {
    flavor: item.name,
    displayName: item.displayName,
    cpu: item.cpu,
    memory: item.memory,
    resourcePools: item.resourcePools,
    hardwareFamily: `${item.cpu ?? ""}/${item.memory ?? ""}`,
    gpus: item.gpus ?? 0,
    gpuType: item.gpuModel,
    gpuMemoryGiB: item.gpuMemoryGiB,
    rdma: item.rdma,
    systemDiskGiB: item.systemDiskGiB,
    phase: item.phase,
    physicalStartable: startable,
    startable,
    state: startable > 0 ? "available" : "queue_required",
  };
}

/** getInventory reads instance types, optionally scoped to a namespace. */
export async function getInventory(params?: {
  workspace?: string;
  resourcePool?: string;
  cluster?: string;
}): Promise<ClusterInventoryView> {
  const ws = params?.workspace?.trim();
  const path = ws
    ? `/v1/namespaces/${encodeURIComponent(ws)}/instancetypes`
    : "/v1/instancetypes";
  const list = await requestJSON<{ items?: RawInstanceType[] }>(path);
  const types = list.items ?? [];
  const availability: FlavorAvailability[] = [];
  for (const item of types) {
    for (const pool of item.resourcePools && item.resourcePools.length > 0 ? item.resourcePools : [""]) {
      if (params?.resourcePool?.trim() && pool !== params.resourcePool.trim()) {
        continue;
      }
      const startable = item.schedulableCount ?? 0;
      availability.push({
        cluster: "",
        pool,
        flavor: item.name,
        gpus: item.gpus,
        gpuType: item.gpuModel,
        freeGPU: 0,
        physicalStartable: startable,
        startable,
        state: startable > 0 ? "available" : "queue_required",
      });
    }
  }
  return {
    cluster: "",
    synced: true,
    availability,
    instanceTypes: types.map(inventoryItem),
  };
}

/** getWorkspaceCapacity is not exposed separately; return the instance-type view. */
export async function getWorkspaceCapacity(workspace: string): Promise<WorkspaceCapacityView> {
  const inventory = await getInventory({ workspace });
  return {
    workspace,
    synced: inventory.synced,
    flavors: [],
    instanceTypes: inventory.instanceTypes,
  };
}

function numField(obj: unknown, key: string): number {
  if (!obj || typeof obj !== "object") return 0;
  const v = (obj as Record<string, unknown>)[key];
  if (typeof v === "number" && Number.isFinite(v)) return v;
  if (typeof v === "string" && v.trim()) {
    const n = Number(v);
    return Number.isFinite(n) ? n : 0;
  }
  return 0;
}

function strMapVal(obj: unknown, key: string): string {
  if (!obj || typeof obj !== "object") return "";
  const v = (obj as Record<string, unknown>)[key];
  return typeof v === "string" ? v.trim() : "";
}

function formatUsageHours(val: number): string {
  const rounded = Math.round(val * 10000) / 10000;
  return String(rounded);
}

/**
 * usageTotals aggregates native `ResourceUsageSummary` CRDs (falling back to
 * `ResourceUsage` CRDs when no rollup summaries exist) directly on the client,
 * with zero custom OLAP endpoint on kp-apiserver.
 */
export async function usageTotals(
  workspace: string,
  from?: string,
  to?: string,
  groupBy: UsageGroupBy = "instanceType",
): Promise<UsageTotals> {
  const fromMs = from ? Date.parse(from) : Number.NaN;
  const toMs = to ? Date.parse(to) : Number.NaN;

  let records = await listFull("resourceusagesummaries", workspace).catch(
    (): Array<Record<string, unknown>> => [],
  );
  const hasInstanceTypeDim = (rec: Record<string, unknown>): boolean => {
    const spec = (rec.spec ?? {}) as Record<string, unknown>;
    const meta = (rec.metadata ?? {}) as Record<string, unknown>;
    return Boolean(
      strMapVal(spec.groupByDimensions, "workspace.scclabs.dev/instance-type") ||
        strMapVal(spec.groupByDimensions, "instanceType") ||
        strMapVal(spec.dimensions, "workspace.scclabs.dev/instance-type") ||
        strMapVal(spec.dimensions, "instanceType") ||
        strMapVal(meta.labels, "workspace.scclabs.dev/instance-type"),
    );
  };
  if (records.length === 0 || (groupBy === "instanceType" && !records.some(hasInstanceTypeDim))) {
    const rawUsages = await listFull("resourceusages", workspace).catch(
      (): Array<Record<string, unknown>> => [],
    );
    if (rawUsages.length > 0) {
      records = rawUsages;
    }
  }

  const metricOrder = [
    "cpu-core-hours",
    "memory-gib-hours",
    "gpu-hours",
    "rdma-hours",
    "storage-gib-hours",
    "running-hours",
  ] as const;

  const globalSums = new Map<string, number>();
  const buckets = new Map<
    string,
    { key: string; kind?: string; sums: Map<string, number>; records: number }
  >();
  let totalRecords = 0;

  const GIB = 1024 * 1024 * 1024;
  for (const item of records) {
    const spec = (item.spec ?? {}) as Record<string, unknown>;
    const status = (item.status ?? {}) as Record<string, unknown>;
    const meta = (item.metadata ?? {}) as Record<string, unknown>;

    const winStart = typeof spec.windowStart === "string" ? Date.parse(spec.windowStart) : Number.NaN;
    const winEnd = typeof spec.windowEnd === "string" ? Date.parse(spec.windowEnd) : Number.NaN;
    if (Number.isFinite(fromMs) && Number.isFinite(winEnd) && winEnd <= fromMs) {
      continue;
    }
    if (Number.isFinite(toMs) && Number.isFinite(winStart) && winStart >= toMs) {
      continue;
    }

    const recCount = Math.max(1, Math.floor(numField(status, "recordCount") || 1));
    totalRecords += recCount;

    const usage = (status.usage ?? {}) as Record<string, unknown>;
    const cpuHours = numField(usage, "cpuMilliCoreSeconds") / (1000 * 3600);
    const memHours = numField(usage, "memoryByteSeconds") / (GIB * 3600);
    const storageBytesSec =
      numField(usage, "storageByteSeconds") +
      numField(usage, "ephemeralStorageByteSeconds") +
      numField(usage, "snapshotStorageByteSeconds");
    const storageHours = storageBytesSec / (GIB * 3600);
    const runningHours = numField(status, "activeSeconds") / 3600;

    let gpuSec = 0;
    let rdmaSec = 0;
    if (usage.extendedSeconds && typeof usage.extendedSeconds === "object") {
      for (const [extKey, extVal] of Object.entries(usage.extendedSeconds as Record<string, unknown>)) {
        const v = typeof extVal === "number" ? extVal : Number(extVal) || 0;
        if (v <= 0) continue;
        const lower = extKey.toLowerCase();
        if (lower.includes("gpu")) {
          gpuSec += v;
        } else if (lower.includes("rdma")) {
          rdmaSec += v;
        }
      }
    }
    const gpuHours = gpuSec / 3600;
    const rdmaHours = rdmaSec / 3600;

    const workloadRef = (spec.workloadRef ?? {}) as Record<string, unknown>;
    const resourceRef = (spec.resourceRef ?? {}) as Record<string, unknown>;
    const resolvedKind =
      (typeof workloadRef.kind === "string" && workloadRef.kind) ||
      (typeof spec.resourceKind === "string" && spec.resourceKind) ||
      (typeof resourceRef.kind === "string" && resourceRef.kind) ||
      undefined;
    const resolvedWorkload =
      (typeof workloadRef.name === "string" && workloadRef.name) ||
      (typeof resourceRef.name === "string" && resourceRef.name) ||
      (typeof meta.name === "string" && meta.name) ||
      "unknown";
    const resolvedInstanceType =
      strMapVal(spec.groupByDimensions, "workspace.scclabs.dev/instance-type") ||
      strMapVal(spec.groupByDimensions, "instanceType") ||
      strMapVal(spec.dimensions, "workspace.scclabs.dev/instance-type") ||
      strMapVal(spec.dimensions, "instanceType") ||
      strMapVal(meta.labels, "workspace.scclabs.dev/instance-type") ||
      resolvedWorkload;

    let bucketKey = resolvedInstanceType;
    let bucketKind: string | undefined;
    if (groupBy === "workload") {
      bucketKey = resolvedWorkload;
      bucketKind = resolvedKind;
    } else if (groupBy === "kind") {
      bucketKey = resolvedKind || "Resource";
    }

    const mapId = `${bucketKey}\u0000${bucketKind ?? ""}`;
    let bucket = buckets.get(mapId);
    if (!bucket) {
      bucket = { key: bucketKey, kind: bucketKind, sums: new Map<string, number>(), records: 0 };
      buckets.set(mapId, bucket);
    }
    bucket.records += recCount;

    const entries: Array<[string, number]> = [
      ["cpu-core-hours", cpuHours],
      ["memory-gib-hours", memHours],
      ["gpu-hours", gpuHours],
      ["rdma-hours", rdmaHours],
      ["storage-gib-hours", storageHours],
      ["running-hours", runningHours],
    ];
    for (const [m, val] of entries) {
      if (val > 0) {
        globalSums.set(m, (globalSums.get(m) ?? 0) + val);
        bucket.sums.set(m, (bucket.sums.get(m) ?? 0) + val);
      }
    }
  }

  const totals: MetricTotal[] = [];
  for (const m of metricOrder) {
    const val = globalSums.get(m);
    if (val && val > 0) {
      totals.push({ metric: m, quantity: formatUsageHours(val), records: totalRecords });
    }
  }

  const byInstanceType: SpecUsageTotal[] = [];
  const sortedBuckets = [...buckets.values()].sort((a, b) => a.key.localeCompare(b.key));
  for (const b of sortedBuckets) {
    for (const m of metricOrder) {
      const val = b.sums.get(m);
      if (val && val > 0) {
        byInstanceType.push({
          instanceType: b.key,
          ...(b.kind ? { kind: b.kind } : {}),
          metric: m,
          quantity: formatUsageHours(val),
          records: b.records,
        });
      }
    }
  }

  return {
    workspace,
    from,
    to,
    groupBy,
    totals,
    byInstanceType,
    clusters: [
      {
        cluster: "",
        totals,
        byInstanceType,
        recordCount: totalRecords,
      },
    ],
  };
}

// ---------------------------------------------------------------------------
// Fleet-shaped views (single cluster)
// ---------------------------------------------------------------------------

/** listFleetKind returns one kind as fleet-shaped items from the single cluster. */
export async function listFleetKind(
  kind: string,
  params?: { cluster?: string; workspace?: string; scope?: string },
): Promise<FleetListResponse> {
  const objects = await listFull(kind, params?.workspace);
  const items: FleetItem[] = objects.map((object) => ({
    cluster: "",
    object,
  }));
  return { items, total: items.length };
}

export function listFleetResourcePools(params?: {
  cluster?: string;
  workspace?: string;
}): Promise<FleetResourcePoolsResponse> {
  return listFleetKind("resourcepools", params);
}

// ---------------------------------------------------------------------------
// Cluster capabilities & Harbor image registry / external push robot tokens
// ---------------------------------------------------------------------------

export interface ClusterCapabilities {
  cluster: string;
  modules: Record<string, boolean>;
  features: Record<string, boolean>;
  defaults?: {
    storageClass?: string;
    sharedStorageClass?: string;
    trashRetention?: string;
    registry?: string;
    ingressDomain?: string;
    ingressPort?: number;
    sshGatewayName?: string;
    sshGatewayNamespace?: string;
  };
}

export interface PublicImage {
  repository: string;
  tag?: string;
  digest: string;
  imageRef: string;
  taggedRef?: string;
  displayName?: string;
  description?: string;
  category?: string;
  framework?: string;
  frameworkVersion?: string;
  cuda?: string;
  python?: string;
  minDriverVersion?: string;
  size: number;
  pushTime?: string;
  scan?: ImageScanSummary;
}

export interface PublicImageList {
  items: PublicImage[];
  total: number;
}

export interface ImageScanSummary {
  status?: string;
  total?: number;
  critical?: number;
  high?: number;
  medium?: number;
  low?: number;
}

export interface ImageQuota {
  project: string;
  storageHard: number;
  storageUsed: number;
  artifactHard?: number;
  artifactUsed?: number;
}

export interface ImageRepository {
  name: string;
  fullName: string;
  artifactCount: number;
  pullCount: number;
  updateTime?: string;
}

export interface ImageRepositoryList {
  project: string;
  items: ImageRepository[];
  total: number;
  page: number;
  pageSize: number;
}

export interface ImageArtifact {
  repository: string;
  digest: string;
  tags?: string[];
  imageRef: string;
  taggedRefs?: string[];
  size: number;
  pushTime?: string;
  labels?: string[];
  annotations?: Record<string, string>;
  scan?: ImageScanSummary;
}

export interface ImageArtifactList {
  project: string;
  repository: string;
  items: ImageArtifact[];
  total: number;
  page: number;
  pageSize: number;
}

export type ImageRobotAccess = "read" | "write";

export interface ImageRobot {
  id: number;
  name: string;
  shortName: string;
  project: string;
  description?: string;
  creator?: string;
  access: ImageRobotAccess;
  disabled?: boolean;
  durationDays?: number;
  createdAt?: string;
  expiresAt?: string;
}

export interface ImageRobotList {
  project: string;
  registry: string;
  ociPrefix: string;
  items: ImageRobot[];
  total: number;
}

export interface CreatedImageRobot extends ImageRobot {
  secret: string;
  registry: string;
  ociPrefix: string;
  dockerLoginCommand: string;
}

export function getClusterCapabilities(): Promise<ClusterCapabilities> {
  return requestJSON<ClusterCapabilities>("/v1/capabilities");
}

export function fetchOpenAPISpec(installedOnly = false): Promise<Record<string, unknown>> {
  return requestJSON<Record<string, unknown>>(
    installedOnly ? "/v1/openapi.json?installed=true" : "/v1/openapi.json",
  );
}

export function listPublicImages(params?: {
  category?: string;
  framework?: string;
  cuda?: string;
  q?: string;
}): Promise<PublicImageList> {
  const qs = new URLSearchParams();
  if (params?.category?.trim()) qs.set("category", params.category.trim());
  if (params?.framework?.trim()) qs.set("framework", params.framework.trim());
  if (params?.cuda?.trim()) qs.set("cuda", params.cuda.trim());
  if (params?.q?.trim()) qs.set("q", params.q.trim());
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return requestJSON<PublicImageList>(`/v1/images/public${suffix}`);
}

export function getImageArtifact(
  workspace: string,
  repository: string,
  reference: string,
): Promise<ImageArtifact> {
  return requestJSON<ImageArtifact>(
    `/v1/namespaces/${encodeURIComponent(workspace)}/image-repositories/${encodeURIComponent(repository)}/artifacts/${encodeURIComponent(reference)}`,
  );
}

export function getImageQuota(workspace: string): Promise<ImageQuota> {
  return requestJSON<ImageQuota>(
    `/v1/namespaces/${encodeURIComponent(workspace)}/image-quota`,
  );
}

export function listImageRepositories(
  workspace: string,
  params?: { page?: number; pageSize?: number; q?: string },
): Promise<ImageRepositoryList> {
  const qs = new URLSearchParams();
  if (params?.page) qs.set("page", String(params.page));
  if (params?.pageSize) qs.set("pageSize", String(params.pageSize));
  if (params?.q?.trim()) qs.set("q", params.q.trim());
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return requestJSON<ImageRepositoryList>(
    `/v1/namespaces/${encodeURIComponent(workspace)}/image-repositories${suffix}`,
  );
}

export function listImageArtifacts(
  workspace: string,
  repository: string,
  params?: { page?: number; pageSize?: number; q?: string },
): Promise<ImageArtifactList> {
  const qs = new URLSearchParams();
  if (params?.page) qs.set("page", String(params.page));
  if (params?.pageSize) qs.set("pageSize", String(params.pageSize));
  if (params?.q?.trim()) qs.set("q", params.q.trim());
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return requestJSON<ImageArtifactList>(
    `/v1/namespaces/${encodeURIComponent(workspace)}/image-repositories/${encodeURIComponent(repository)}/artifacts${suffix}`,
  );
}

export function deleteImageArtifact(
  workspace: string,
  repository: string,
  reference: string,
): Promise<{ deleted: boolean }> {
  return requestJSON<{ deleted: boolean }>(
    `/v1/namespaces/${encodeURIComponent(workspace)}/image-repositories/${encodeURIComponent(repository)}/artifacts/${encodeURIComponent(reference)}`,
    { method: "DELETE" },
  );
}

export function listImageRobots(workspace: string): Promise<ImageRobotList> {
  return requestJSON<ImageRobotList>(
    `/v1/namespaces/${encodeURIComponent(workspace)}/image-robots`,
  );
}

export function createImageRobot(
  workspace: string,
  body: { name: string; description?: string; access?: ImageRobotAccess; durationDays?: number },
): Promise<CreatedImageRobot> {
  return requestJSON<CreatedImageRobot>(
    `/v1/namespaces/${encodeURIComponent(workspace)}/image-robots`,
    { method: "POST", body },
  );
}

export function deleteImageRobot(
  workspace: string,
  robotId: number,
): Promise<{ deleted: boolean }> {
  return requestJSON<{ deleted: boolean }>(
    `/v1/namespaces/${encodeURIComponent(workspace)}/image-robots/${encodeURIComponent(String(robotId))}`,
    { method: "DELETE" },
  );
}

/** listClusters answers the single cluster the gateway serves. */
export async function listClusters(): Promise<ListResponse<ManagedCluster>> {
  const version = await serverVersion().catch(() => undefined);
  const name = version?.cluster || version?.brand || "local";
  return {
    items: [{ name, displayName: name, apiUrl: window.location.origin, enabled: true }],
    total: 1,
  };
}

// ---------------------------------------------------------------------------
// Error formatting helpers
// ---------------------------------------------------------------------------

export function describe(err: unknown): { message: string; hint?: string; code: string } {
  if (err instanceof APIError) {
    return { message: err.message, hint: err.hint, code: err.code };
  }
  if (err instanceof Error) {
    return { message: err.message, code: "ERROR" };
  }
  if (err && typeof err === "object" && typeof (err as { message?: unknown }).message === "string") {
    const e = err as { message: string; hint?: unknown; code?: unknown };
    return {
      message: e.message,
      hint: typeof e.hint === "string" ? e.hint : undefined,
      code: typeof e.code === "string" ? e.code : "ERROR",
    };
  }
  return { message: String(err), code: "ERROR" };
}
