/**
 * Browser-side credential store.
 *
 * kubeport is stateless: there is no server session, no cookie and no user
 * table. A credential is either a static API key (`kp_sk_...`) or an OIDC
 * access token obtained with Authorization Code + PKCE. Both are kept in
 * localStorage and attached as a Bearer header by the API client — never as an
 * ambient cookie, so a cross-site request cannot ride the operator's authority.
 *
 * Multiple saved identities are supported so an operator can switch between a
 * platform-admin key and a workspace-scoped key without retyping it.
 */

export type AccountKind = "key" | "session" | "oidc" | "anonymous";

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
  /** Epoch milliseconds; OIDC tokens and password-login sessions. */
  expiresAt?: number;
}

interface AccountState {
  activeId?: string;
  items: Account[];
}

const STORAGE_KEY = "kp.accounts.v1";
// Deliberately distinct from the account-switcher's "kp:accounts-changed":
// sharing one event made the sidebar store's writes re-trigger credential
// reloads (and vice versa), which looped the console's data load forever.
const EVENT_NAME = "kp:credentials-changed";

function emptyState(): AccountState {
  return { items: [] };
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
    return parsed;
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
  const state = readState();
  if (state.activeId) {
    const found = state.items.find((item) => item.id === state.activeId);
    if (found) {
      return found;
    }
  }
  return state.items[0];
}

export function accountLabel(account: Account): string {
  return account.user || account.label || (account.kind === "oidc" ? "OIDC" : "API key");
}

export function saveAccount(account: Account, makeActive = true): void {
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
  const state = readState();
  const items = state.items.filter((item) => item.id !== id);
  let activeId = state.activeId;
  if (activeId === id) {
    activeId = items[0]?.id;
  }
  writeState({ items, activeId });
}

export function setActiveAccount(id: string): void {
  const state = readState();
  if (!state.items.some((item) => item.id === id)) {
    return;
  }
  writeState({ ...state, activeId: id });
}

export function clearAccounts(): void {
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
  if (!account || (account.kind !== "oidc" && account.kind !== "session") || !account.expiresAt) {
    return false;
  }
  return Date.now() + skewMs >= account.expiresAt;
}

/** A stable id for a static API key so re-entering the same key updates one row. */
export function keyAccountId(token: string): string {
  let hash = 0;
  for (let i = 0; i < token.length; i += 1) {
    hash = (hash * 31 + token.charCodeAt(i)) | 0;
  }
  return `key-${Math.abs(hash).toString(36)}-${token.slice(-6)}`;
}
