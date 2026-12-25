/**
 * Browser-side credential store and kubeconfig / JWT helpers.
 *
 * kubeport is stateless: there is no server session, no cookie, and no gateway
 * user database. Credentials come from:
 *   1. Bound Kubernetes ServiceAccount JWTs issued by the `workspace` subproject
 *      (`kubectl ws platform/access kubeconfig` or `kubectl create token`),
 *   2. Static API keys (`kp_sk_...`) from `keys.yaml`, or
 *   3. OIDC access tokens obtained via Authorization Code + PKCE.
 *
 * Credentials live in localStorage and travel as `Authorization: Bearer <token>`.
 */

export type AccountKind = "workspace" | "key" | "oidc" | "anonymous";

export interface Account {
  id: string;
  label: string;
  kind: AccountKind;
  token?: string;
  refreshToken?: string;
  user?: string;
  issuer?: string;
  clientId?: string;
  scope?: string;
  /** Epoch milliseconds; decoded from JWT `exp` or OIDC token response. */
  expiresAt?: number;
  /** Ephemeral delegated session stored in sessionStorage (e.g. cloud jump link). */
  ephemeral?: boolean;
  /** Optional workspace namespace locked by a jump-link callback. */
  lockedNamespace?: string;
  /** Optional portal return URL for renewing an expiring jump-link session. */
  returnUrl?: string;
}

interface AccountState {
  activeId?: string;
  items: Account[];
}

export interface DecodedJwtInfo {
  sub?: string;
  iss?: string;
  /** Epoch seconds when JWT carries numeric `exp`. */
  exp?: number;
  /** Epoch milliseconds when JWT carries numeric `exp`. */
  expiresAtMs?: number;
  saNamespace?: string;
  saName?: string;
}

export interface ExtractedCredential {
  token: string;
  source: "token" | "kubeconfig";
  kind: "workspace" | "key";
  contextName?: string;
  namespace?: string;
  userName?: string;
  serverUrl?: string;
  claims?: DecodedJwtInfo;
}

const STORAGE_KEY = "kp.accounts.v1";
const SESSION_STORAGE_KEY = "kp.session.account.v1";
const EVENT_NAME = "kp:credentials-changed";

function readEphemeralAccount(): Account | undefined {
  try {
    if (typeof sessionStorage === "undefined") {
      return undefined;
    }
    const raw = sessionStorage.getItem(SESSION_STORAGE_KEY);
    if (!raw) {
      return undefined;
    }
    const parsed = JSON.parse(raw) as Account;
    if (!parsed || typeof parsed.token !== "string" || !parsed.token.trim()) {
      return undefined;
    }
    return { ...parsed, kind: normalizeKind(parsed.kind), ephemeral: true };
  } catch {
    return undefined;
  }
}

export function saveEphemeralAccount(account: Account): void {
  try {
    if (typeof sessionStorage !== "undefined") {
      sessionStorage.setItem(SESSION_STORAGE_KEY, JSON.stringify({ ...account, ephemeral: true }));
    }
  } catch {
    /* sessionStorage unavailable */
  }
  if (typeof window !== "undefined") {
    window.dispatchEvent(new CustomEvent(EVENT_NAME));
  }
}

function dropEphemeralStorage(): boolean {
  try {
    if (typeof sessionStorage !== "undefined" && sessionStorage.getItem(SESSION_STORAGE_KEY) !== null) {
      sessionStorage.removeItem(SESSION_STORAGE_KEY);
      return true;
    }
  } catch {
    /* sessionStorage unavailable */
  }
  return false;
}

export function clearEphemeralAccount(): void {
  if (dropEphemeralStorage() && typeof window !== "undefined") {
    window.dispatchEvent(new CustomEvent(EVENT_NAME));
  }
}

export interface HashAuthCallbackResult {
  handled: boolean;
  namespace?: string;
  returnUrl?: string;
  error?: string;
}

/**
 * Consumes a `#/auth/callback?token=<jwt>&namespace=<ws>` deep-link minted by
 * kubeport-cloud, persisting the short-lived token in sessionStorage only so it
 * never touches localStorage, cookies, or server logs.
 */
export function consumeHashAuthCallback(hash: string): HashAuthCallbackResult {
  const cleaned = hash.replace(/^#/, "").replace(/^\/+/, "");
  const qIdx = cleaned.indexOf("?");
  const pathOnly = (qIdx >= 0 ? cleaned.slice(0, qIdx) : cleaned).replace(/\/+$/, "");
  if (pathOnly !== "auth/callback") {
    return { handled: false };
  }
  const params = new URLSearchParams(qIdx >= 0 ? cleaned.slice(qIdx + 1) : "");
  const rawToken = (params.get("token") ?? "").trim();
  const rawNs = (params.get("namespace") ?? params.get("workspace") ?? "").trim();
  const namespace =
    rawNs && rawNs.length <= 63 && /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(rawNs)
      ? rawNs
      : undefined;
  const rawReturn = (params.get("returnUrl") ?? "").trim();
  let returnUrl: string | undefined;
  if (rawReturn) {
    try {
      const parsed = new URL(rawReturn);
      const sameOriginHttp =
        parsed.protocol === "http:" &&
        typeof window !== "undefined" &&
        Boolean(window.location?.origin) &&
        parsed.origin === window.location.origin;
      if (parsed.protocol === "https:" || sameOriginHttp) {
        returnUrl = parsed.toString();
      }
    } catch {
      /* ignore invalid returnUrl */
    }
  }
  if (!rawToken || /\s/.test(rawToken)) {
    return { handled: true, namespace, returnUrl, error: "callback carried no valid bearer token" };
  }
  const claims = decodeJwtClaims(rawToken);
  const user = claims?.sub || "delegated-user";
  saveEphemeralAccount({
    id: `session-${user}-${namespace ?? "all"}`,
    label: user,
    kind: claims?.saNamespace ? "workspace" : "oidc",
    token: rawToken,
    user,
    issuer: claims?.iss,
    expiresAt: claims?.expiresAtMs,
    ephemeral: true,
    lockedNamespace: namespace,
    returnUrl,
  });
  return { handled: true, namespace, returnUrl };
}

function emptyState(): AccountState {
  return { items: [] };
}

function normalizeKind(raw: unknown): AccountKind {
  if (raw === "oidc" || raw === "key" || raw === "anonymous" || raw === "workspace") {
    return raw;
  }
  if (raw === "session") {
    return "workspace";
  }
  return "key";
}

function readState(): AccountState {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) {
      return emptyState();
    }
    const parsed = JSON.parse(raw) as AccountState;
    if (!parsed || !Array.isArray(parsed.items)) {
      return emptyState();
    }
    return {
      activeId: parsed.activeId,
      items: parsed.items.map((item) => ({
        ...item,
        kind: normalizeKind(item.kind),
      })),
    };
  } catch {
    return emptyState();
  }
}

function writeState(next: AccountState): void {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
  } catch {
    /* storage disabled: the session simply does not persist */
  }
  window.dispatchEvent(new CustomEvent(EVENT_NAME));
}

export function subscribeAccounts(listener: () => void): () => void {
  const onLocal = () => listener();
  const onStorage = (event: StorageEvent) => {
    if (event.key === STORAGE_KEY) {
      listener();
    }
  };
  window.addEventListener(EVENT_NAME, onLocal);
  window.addEventListener("storage", onStorage);
  return () => {
    window.removeEventListener(EVENT_NAME, onLocal);
    window.removeEventListener("storage", onStorage);
  };
}

export function listAccounts(): AccountState {
  return readState();
}

export function currentAccount(): Account | undefined {
  const ephemeral = readEphemeralAccount();
  if (ephemeral) {
    return ephemeral;
  }
  const state = readState();
  if (state.activeId) {
    const found = state.items.find((item) => item.id === state.activeId);
    if (found) {
      return found;
    }
  }
  return state.items[0];
}

export function storedAccountKind(): AccountKind | undefined {
  return currentAccount()?.kind;
}

export function accountLabel(account: Account): string {
  if (account.user) return account.user;
  if (account.label) return account.label;
  if (account.kind === "oidc") return "OIDC";
  if (account.kind === "workspace") return "Workspace Token";
  return "API key";
}

export function saveAccount(account: Account, makeActive = true): void {
  if (makeActive) {
    dropEphemeralStorage();
  }
  const state = readState();
  const index = state.items.findIndex((item) => item.id === account.id);
  const items = [...state.items];
  if (index >= 0) {
    items[index] = { ...items[index], ...account };
  } else {
    items.push(account);
  }
  writeState({
    items,
    activeId: makeActive ? account.id : state.activeId ?? account.id,
  });
}

export function removeAccount(id: string): void {
  const ephemeral = readEphemeralAccount();
  if (ephemeral && ephemeral.id === id) {
    clearEphemeralAccount();
    return;
  }
  const state = readState();
  const items = state.items.filter((item) => item.id !== id);
  let activeId = state.activeId;
  if (activeId === id) {
    activeId = items[0]?.id;
  }
  writeState({ items, activeId });
}

export function setActiveAccount(id: string): void {
  dropEphemeralStorage();
  const state = readState();
  if (!state.items.some((item) => item.id === id)) {
    return;
  }
  writeState({ ...state, activeId: id });
}

export function clearAccounts(): void {
  dropEphemeralStorage();
  writeState(emptyState());
}

export function patchAccount(id: string, patch: Partial<Account>): void {
  const state = readState();
  const index = state.items.findIndex((item) => item.id === id);
  if (index < 0) {
    return;
  }
  const items = [...state.items];
  items[index] = { ...items[index], ...patch };
  writeState({ ...state, items });
}

export function isExpired(account: Account | undefined, skewMs = 30_000): boolean {
  if (!account || (account.kind !== "oidc" && account.kind !== "workspace") || !account.expiresAt) {
    return false;
  }
  return Date.now() + skewMs >= account.expiresAt;
}

/** A stable id for a bearer token so re-entering the same token updates one row. */
export function keyAccountId(token: string): string {
  let hash = 0;
  for (let i = 0; i < token.length; i += 1) {
    hash = (hash * 31 + token.charCodeAt(i)) | 0;
  }
  return `key-${Math.abs(hash).toString(36)}-${token.slice(-6)}`;
}

function decodeBase64Url(segment: string): string | undefined {
  try {
    const padded = segment.replace(/-/g, "+").replace(/_/g, "/");
    const padLen = (4 - (padded.length % 4)) % 4;
    const base64 = padded + "=".repeat(padLen);
    if (typeof globalThis.atob === "function") {
      const bin = globalThis.atob(base64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i += 1) {
        bytes[i] = bin.charCodeAt(i);
      }
      return new TextDecoder().decode(bytes);
    }
  } catch {
    /* ignore malformed base64url */
  }
  return undefined;
}

/**
 * Decodes unverified claims from a 3-part JWT so the browser can display
 * token expiry (`exp`) and Kubernetes ServiceAccount metadata locally.
 */
export function decodeJwtClaims(token: string): DecodedJwtInfo | undefined {
  const trimmed = token.trim();
  if (trimmed.startsWith("kp_")) return undefined;
  const parts = trimmed.split(".");
  if (parts.length !== 3) return undefined;
  const jsonText = decodeBase64Url(parts[1]);
  if (!jsonText) return undefined;
  try {
    const payload = JSON.parse(jsonText) as Record<string, unknown>;
    const sub = typeof payload.sub === "string" ? payload.sub : undefined;
    const iss = typeof payload.iss === "string" ? payload.iss : undefined;
    const expSec = typeof payload.exp === "number" && Number.isFinite(payload.exp) ? payload.exp : undefined;
    const exp = expSec !== undefined ? expSec * 1000 : undefined;
    let saNamespace: string | undefined;
    let saName: string | undefined;
    if (sub?.startsWith("system:serviceaccount:")) {
      const rest = sub.slice("system:serviceaccount:".length);
      const idx = rest.indexOf(":");
      if (idx > 0) {
        saNamespace = rest.slice(0, idx);
        saName = rest.slice(idx + 1);
      }
    }
    const k8s = payload["kubernetes.io"];
    if (k8s && typeof k8s === "object" && !Array.isArray(k8s)) {
      const k8sRec = k8s as Record<string, unknown>;
      if (!saNamespace && typeof k8sRec.namespace === "string") {
        saNamespace = k8sRec.namespace;
      }
      const saObj = k8sRec.serviceaccount;
      if (!saName && saObj && typeof saObj === "object" && !Array.isArray(saObj)) {
        const name = (saObj as Record<string, unknown>).name;
        if (typeof name === "string") saName = name;
      }
    }
    return { sub, iss, exp: expSec, expiresAtMs: exp, saNamespace, saName };
  } catch {
    return undefined;
  }
}

function unquoteYamlScalar(raw: string): string {
  const s = raw.trim();
  if ((s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'"))) {
    return s.slice(1, -1).trim();
  }
  const commentIdx = s.indexOf(" #");
  return (commentIdx >= 0 ? s.slice(0, commentIdx) : s).trim();
}

/**
 * Extracts a Bearer token from either a pasted raw token (`eyJ...` / `kp_sk_...` /
 * `Bearer ...`) or a Kubernetes `kubeconfig` file (YAML or JSON) generated by
 * `kubectl ws platform/access kubeconfig`. Runs purely in the browser.
 */
export function extractCredentialFromInput(raw: string): ExtractedCredential | undefined {
  const trimmed = raw.trim();
  if (!trimmed) return undefined;

  // 1. JSON kubeconfig (`kind: Config` / `users: [...]`)
  if (trimmed.startsWith("{")) {
    try {
      const doc = JSON.parse(trimmed) as {
        "current-context"?: string;
        contexts?: Array<{
          name?: string;
          context?: { user?: string; cluster?: string; namespace?: string };
        }>;
        clusters?: Array<{ name?: string; cluster?: { server?: string } }>;
        users?: Array<{ name?: string; user?: { token?: string } }>;
      };
      if (Array.isArray(doc.users)) {
        const currentCtx = doc["current-context"];
        const ctxEntry =
          doc.contexts?.find((c) => c.name === currentCtx) ?? doc.contexts?.[0];
        const targetUser = ctxEntry?.context?.user;
        const userEntry =
          (targetUser ? doc.users.find((u) => u.name === targetUser) : undefined) ??
          doc.users.find((u) => typeof u.user?.token === "string" && u.user.token.trim() !== "");
        const tok = userEntry?.user?.token?.trim();
        if (tok) {
          const clusterEntry =
            doc.clusters?.find((c) => c.name === ctxEntry?.context?.cluster) ?? doc.clusters?.[0];
          const claims = decodeJwtClaims(tok);
          return {
            token: tok,
            source: "kubeconfig",
            kind: claims?.saNamespace || !tok.startsWith("kp_") ? "workspace" : "key",
            contextName: ctxEntry?.name ?? currentCtx,
            namespace: ctxEntry?.context?.namespace,
            userName: userEntry?.name,
            serverUrl: clusterEntry?.cluster?.server,
            claims,
          };
        }
      }
    } catch {
      /* fall through */
    }
  }

  // 2. Multi-line YAML kubeconfig (`apiVersion: v1` / `users:` / `token: ...`)
  if (trimmed.includes("\n") || /^apiVersion:\s*v1\b/m.test(trimmed) || /^users:\s*$/m.test(trimmed)) {
    const lines = trimmed.split(/\r?\n/);
    let currentContext: string | undefined;
    let serverUrl: string | undefined;
    const contextUserMap = new Map<string, string>();
    const contextNsMap = new Map<string, string>();
    const userTokenMap = new Map<string, string>();

    let section: "none" | "contexts" | "users" | "clusters" = "none";
    let itemName = "";
    let itemUser = "";
    let itemNs = "";
    let itemToken = "";

    const flushItem = () => {
      if (section === "contexts" && itemName) {
        if (itemUser) contextUserMap.set(itemName, itemUser);
        if (itemNs) contextNsMap.set(itemName, itemNs);
      } else if (section === "users" && itemToken) {
        userTokenMap.set(itemName || `__anon_${userTokenMap.size}`, itemToken);
      }
      itemName = "";
      itemUser = "";
      itemNs = "";
      itemToken = "";
    };

    for (const line of lines) {
      if (!line.trim() || line.trim().startsWith("#")) continue;
      const topMatch = /^([a-zA-Z0-9_-]+):\s*(.*)$/.exec(line);
      if (topMatch) {
        flushItem();
        const [, key, rest] = topMatch;
        if (key === "current-context" && rest.trim()) {
          currentContext = unquoteYamlScalar(rest);
          section = "none";
        } else if (key === "contexts") {
          section = "contexts";
        } else if (key === "users") {
          section = "users";
        } else if (key === "clusters") {
          section = "clusters";
        } else {
          section = "none";
        }
        continue;
      }

      if (/^\s*-\s+/.test(line)) {
        flushItem();
        const inline = line.replace(/^\s*-\s+/, "");
        const kv = /^([a-zA-Z0-9_-]+):\s*(.+)$/.exec(inline);
        if (kv) {
          const [, k, v] = kv;
          const val = unquoteYamlScalar(v);
          if (k === "name") itemName = val;
          if (k === "token") itemToken = val;
          if (k === "server" && !serverUrl) serverUrl = val;
        }
        continue;
      }

      const nested = /^\s+([a-zA-Z0-9_-]+):\s*(.+)$/.exec(line);
      if (nested) {
        const [, k, v] = nested;
        const val = unquoteYamlScalar(v);
        if (!val || val === "|" || val === ">") continue;
        if (k === "name" && !itemName) itemName = val;
        if (section === "contexts" && k === "user") itemUser = val;
        if (section === "contexts" && k === "namespace") itemNs = val;
        if (section === "users" && k === "token") itemToken = val;
        if (section === "clusters" && k === "server" && !serverUrl) serverUrl = val;
      }
    }
    flushItem();

    const preferredUser = currentContext ? contextUserMap.get(currentContext) : undefined;
    const chosenUser =
      preferredUser && userTokenMap.has(preferredUser)
        ? preferredUser
        : userTokenMap.keys().next().value;
    const chosenToken = chosenUser ? userTokenMap.get(chosenUser) : undefined;
    if (chosenToken) {
      const claims = decodeJwtClaims(chosenToken);
      const ns =
        (currentContext ? contextNsMap.get(currentContext) : undefined) ??
        contextNsMap.values().next().value;
      return {
        token: chosenToken,
        source: "kubeconfig",
        kind: claims?.saNamespace || !chosenToken.startsWith("kp_") ? "workspace" : "key",
        contextName: currentContext,
        namespace: ns,
        userName: chosenUser?.startsWith("__anon_") ? undefined : chosenUser,
        serverUrl,
        claims,
      };
    }
  }

  // 3. Single token (optionally prefixed with "Bearer ")
  const stripped = trimmed.replace(/^Bearer\s+/i, "").trim();
  if (!stripped || /\s/.test(stripped)) {
    return undefined;
  }
  const claims = decodeJwtClaims(stripped);
  return {
    token: stripped,
    source: "token",
    kind: claims?.saNamespace ? "workspace" : "key",
    claims,
  };
}
