/**
 * The kubeport gateway API client.
 *
 * It talks to the same `/v1/...` endpoints `kpctl` and the MCP server use, so
 * the console can never show something the CLI disagrees with. Failures keep
 * the gateway's structured envelope (`code`, `message`, `hint`, `retryable`)
 * so a view can render an actionable sentence instead of "HTTP 502".
 */

import {
  currentAccount,
  isExpired,
  patchAccount,
  type Account,
} from "./auth";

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

let refreshInFlight: Promise<boolean> | null = null;

interface OIDCDiscovery {
  authorization_endpoint?: string;
  token_endpoint?: string;
  userinfo_endpoint?: string;
}

const discoveryCache = new Map<string, OIDCDiscovery>();

/** Fetch and cache an IdP's discovery document. */
export async function oidcDiscovery(issuer: string): Promise<OIDCDiscovery> {
  const clean = issuer.replace(/\/+$/, "");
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
      const body = new URLSearchParams({
        grant_type: "refresh_token",
        client_id: account.clientId,
        refresh_token: account.refreshToken,
      });
      const res = await fetch(discovery.token_endpoint, {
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
  if (account?.token) {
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

/** apiText returns a raw response body (log streams, YAML envelopes). */
export async function apiText(path: string, init: RequestInit = {}): Promise<string> {
  const res = await apiFetch(path, init);
  if (!res.ok) {
    throw await errorFrom(res);
  }
  return res.text();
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
}

export interface OIDCConfig {
  enabled: boolean;
  issuer?: string;
  clientId?: string;
  scopes?: string[];
  /** Optional public URL of this console used as the redirect_uri. */
  redirectUri?: string;
}

export interface AuthConfig {
  /** "keys" | "anonymous" | "oidc" */
  mode: string;
  anonymous: boolean;
  oidc?: OIDCConfig;
}

export interface Whoami {
  user: string;
  keyID?: string;
  principal: string;
  namespaces?: string[];
  scopes?: string[];
  isClusterAdmin: boolean;
}

export interface PlatformDefaults {
  storageClass?: string;
  sharedStorageClass?: string;
  trashRetention?: string;
  registry?: string;
  ingressDomain?: string;
  ingressPort?: number;
  sshGatewayName?: string;
  sshGatewayNamespace?: string;
}

export interface Capabilities {
  cluster: string;
  modules: Record<string, boolean>;
  features: Record<string, boolean>;
  defaults: PlatformDefaults;
}

export interface ClusterInfo {
  name: string;
  displayName?: string;
  region?: string;
  phase?: string;
  kubernetesVersion?: string;
  ready: boolean;
}

export interface WorkspaceSummary {
  name: string;
  spec?: Record<string, unknown>;
  status?: Record<string, unknown>;
}

export interface Overview {
  cluster: ClusterInfo;
  namespaces?: number;
  workloads?: Record<string, number>;
  volumes?: number;
  pods?: { running: number; total: number };
  workspace?: WorkspaceSummary;
}

export interface K8sMetadata {
  name: string;
  namespace?: string;
  uid?: string;
  creationTimestamp?: string;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
  ownerReferences?: Array<{ kind: string; name: string; uid?: string; controller?: boolean }>;
}

export interface K8sObject {
  apiVersion: string;
  kind: string;
  metadata: K8sMetadata;
  spec?: Record<string, unknown>;
  status?: Record<string, unknown>;
  [key: string]: unknown;
}

export interface K8sList<T = K8sObject> {
  apiVersion: string;
  kind: string;
  metadata?: { continue?: string; remainingItemCount?: number };
  items: T[];
}

export interface InstanceTypeView {
  name: string;
  displayName?: string;
  cpu: string;
  memory: string;
  gpus: number;
  gpuModel?: string;
  gpuMemoryGiB?: number;
  rdma: boolean;
  systemDiskGiB?: number;
  resourcePools?: string[];
  schedulableCount: number;
  phase?: string;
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

export interface StorageClassListResponse {
  items: StorageClassView[];
  total: number;
}

export interface UsageMetrics {
  cpuCoreHours: number;
  memoryGiBHours: number;
  gpuHours: number;
  rdmaHours: number;
  storageGiBHours: number;
  runningHours: number;
  estimatedCost?: number;
}

export interface UsageBucket {
  key: string;
  kind?: string;
  metrics: UsageMetrics;
  records: number;
}

export interface UsageQueryResponse {
  namespace: string;
  from?: string;
  to?: string;
  groupBy: string;
  totals: UsageMetrics;
  buckets: UsageBucket[];
  recordCount: number;
}

export interface FileSessionMount {
  name: string;
  claimName: string;
  path: string;
  readOnly?: boolean;
}

export interface FileSessionResponse {
  namespace: string;
  url?: string;
  authMode?: string;
  fileServerPhase?: string;
  accessToken: string;
  tokenType: string;
  expiresAt?: string;
  mounts?: FileSessionMount[];
}

export interface ConditionView {
  type: string;
  status: string;
  reason?: string;
  message?: string;
}

export interface EventDiagnosis {
  type?: string;
  reason?: string;
  message?: string;
  count?: number;
  lastTimestamp?: string;
  object?: string;
}

export interface DiagnosisResponse {
  kind?: string;
  name?: string;
  namespace?: string;
  phase?: string;
  ready?: boolean;
  conditions?: ConditionView[];
  ownerChain?: Array<{ kind: string; name: string; namespace?: string; exists?: boolean }>;
  pods?: Array<{ name: string; phase?: string; ready?: boolean; restarts?: number; node?: string; roles?: string[] }>;
  events?: EventDiagnosis[];
  hints?: string[];
  [key: string]: unknown;
}

export interface ExecResponse {
  pod?: string;
  stdout: string;
  stderr: string;
  exitCode: number;
  truncated?: boolean;
}

/** OpenAPI 3.1 document as served by /v1/openapi.json. */
export interface OpenAPIDocument {
  openapi: string;
  info?: { title?: string; version?: string };
  paths?: Record<string, Record<string, OpenAPIOperation>>;
  components?: { schemas?: Record<string, JSONSchema> };
  tags?: Array<{ name: string; description?: string }>;
  "x-tagGroups"?: Array<{ name: string; tags: string[] }>;
}

export interface OpenAPIOperation {
  tags?: string[];
  summary?: string;
  description?: string;
  parameters?: Array<{ name?: string; in?: string; required?: boolean }>;
}

export interface JSONSchema {
  type?: string | string[];
  description?: string;
  properties?: Record<string, JSONSchema>;
  items?: JSONSchema;
  required?: string[];
  enum?: unknown[];
  default?: unknown;
  format?: string;
  "x-kubernetes-preserve-unknown-fields"?: boolean;
  additionalProperties?: JSONSchema | boolean;
  oneOf?: JSONSchema[];
  anyOf?: JSONSchema[];
  allOf?: JSONSchema[];
  [key: string]: unknown;
}
