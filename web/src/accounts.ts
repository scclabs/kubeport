/**
 * Multi-account credential switcher store persisted per browser (`kp.savedAccounts`).
 *
 * Lets operators keep multiple workspace ServiceAccount tokens or static API keys
 * (for example a Tier-1 `workspace-managers` platform token and a Tier-2
 * `workspace-accounts` tenant token) in the same browser and switch between them
 * in one click from the sidebar account popover, command palette (`⌘K`), or login
 * screen.
 */

import { useEffect, useState } from "react";
import { listAccounts, removeAccount as removeCredential } from "./auth";
import type { UserRole } from "./rbac";

export interface SavedAccount {
  id: string;
  principal: string;
  loginName?: string;
  token: string;
  kind: "workspace" | "session" | "apikey";
  role?: UserRole;
  workspaces?: string[];
  expiresAt?: string;
  /** True when the server rejected this token with HTTP 401 (e.g. expired or revoked via revokeNonce). */
  invalid?: boolean;
  lastUsedAt: string;
}

export const ACCOUNTS_STORAGE = "kp.savedAccounts";
export const ACCOUNTS_EVENT = "kp:accounts-changed";

const MAX_SAVED_ACCOUNTS = 12;

function isRecord(v: unknown): v is Record<string, unknown> {
  return Boolean(v) && typeof v === "object" && !Array.isArray(v);
}

function isValidRole(v: unknown): v is UserRole {
  return v === "platform_admin" || v === "workspace_admin" || v === "user" || v === "viewer";
}

function parseAccounts(raw: string | null): SavedAccount[] {
  if (!raw) {
    return [];
  }
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) {
      return [];
    }
    const out: SavedAccount[] = [];
    for (const item of parsed) {
      if (!isRecord(item)) continue;
      const id = typeof item.id === "string" ? item.id.trim() : "";
      const principal = typeof item.principal === "string" ? item.principal.trim() : "";
      const token = typeof item.token === "string" ? item.token.trim() : "";
      if (!id || !principal || !token) continue;
      const kind: SavedAccount["kind"] =
        item.kind === "apikey" ? "apikey" : item.kind === "session" ? "session" : "workspace";
      const role = isValidRole(item.role) ? item.role : undefined;
      const workspaces = Array.isArray(item.workspaces)
        ? item.workspaces.filter((w): w is string => typeof w === "string" && w.length > 0)
        : undefined;
      const loginName = typeof item.loginName === "string" ? item.loginName.trim() || undefined : undefined;
      const expiresAt = typeof item.expiresAt === "string" ? item.expiresAt : undefined;
      const invalid = item.invalid === true ? true : undefined;
      const lastUsedAt =
        typeof item.lastUsedAt === "string" ? item.lastUsedAt : new Date(0).toISOString();
      out.push({ id, principal, loginName, token, kind, role, workspaces, expiresAt, invalid, lastUsedAt });
    }
    return sortByRecency(out);
  } catch {
    return [];
  }
}

function sortByRecency(items: SavedAccount[]): SavedAccount[] {
  return [...items].sort((a, b) => b.lastUsedAt.localeCompare(a.lastUsedAt));
}

export function storedAccounts(): SavedAccount[] {
  try {
    return parseAccounts(localStorage.getItem(ACCOUNTS_STORAGE));
  } catch {
    return [];
  }
}

function writeAccounts(items: SavedAccount[]): SavedAccount[] {
  const sorted = sortByRecency(items).slice(0, MAX_SAVED_ACCOUNTS);
  try {
    if (sorted.length > 0) {
      localStorage.setItem(ACCOUNTS_STORAGE, JSON.stringify(sorted));
    } else {
      localStorage.removeItem(ACCOUNTS_STORAGE);
    }
  } catch {
    /* storage unavailable */
  }
  if (typeof window !== "undefined") {
    window.dispatchEvent(new CustomEvent<SavedAccount[]>(ACCOUNTS_EVENT, { detail: sorted }));
  }
  return sorted;
}

export function accountIdFor(principal: string, token: string): string {
  const clean = principal.trim().toLowerCase();
  if (clean) {
    return clean;
  }
  return `key:${token.slice(-12)}`;
}

export function upsertAccount(
  entry: Omit<SavedAccount, "id" | "lastUsedAt"> & { id?: string; lastUsedAt?: string },
): SavedAccount[] {
  const token = entry.token.trim();
  const principal = entry.principal.trim();
  if (!token || !principal) {
    return storedAccounts();
  }
  const id = (entry.id?.trim() || accountIdFor(principal, token)).toLowerCase();
  const now = entry.lastUsedAt ?? new Date().toISOString();
  const existing = storedAccounts();
  const prev = existing.find((a) => a.id === id || a.token === token);
  const merged: SavedAccount = {
    id,
    principal,
    loginName: entry.loginName ?? prev?.loginName,
    token,
    kind: entry.kind,
    role: entry.role ?? prev?.role,
    workspaces: entry.workspaces ?? prev?.workspaces,
    expiresAt: entry.expiresAt ?? (prev && prev.token === token ? prev.expiresAt : undefined),
    invalid:
      entry.invalid === false
        ? undefined
        : entry.invalid ?? (prev && prev.token === token ? prev.invalid : undefined),
    lastUsedAt: now,
  };
  const rest = existing.filter((a) => a.id !== id && a.token !== token);
  return writeAccounts([merged, ...rest]);
}

/** Marks a saved account's stored token as rejected (HTTP 401) so clicking it prompts re-authentication. */
export function markAccountInvalid(idOrToken: string): SavedAccount[] {
  const key = idOrToken.trim();
  if (!key) {
    return storedAccounts();
  }
  let changed = false;
  const next = storedAccounts().map((a) => {
    if (a.id === key || a.token === key) {
      changed = true;
      return { ...a, invalid: true };
    }
    return a;
  });
  return changed ? writeAccounts(next) : next;
}

export function removeAccount(idOrToken: string): SavedAccount[] {
  const key = idOrToken.trim();
  if (!key) {
    return storedAccounts();
  }
  const removedTokens = new Set<string>();
  const next: SavedAccount[] = [];
  for (const a of storedAccounts()) {
    if (a.id === key || a.token === key) {
      if (a.token) {
        removedTokens.add(a.token);
      }
    } else {
      next.push(a);
    }
  }
  for (const credential of listAccounts().items) {
    if (
      credential.id === key ||
      credential.token === key ||
      (credential.token !== undefined && removedTokens.has(credential.token))
    ) {
      removeCredential(credential.id);
    }
  }
  return writeAccounts(next);
}

export function isAccountExpired(account: SavedAccount, nowMs = Date.now()): boolean {
  if (!account.expiresAt) {
    return false;
  }
  const ts = Date.parse(account.expiresAt);
  if (!Number.isFinite(ts)) {
    return false;
  }
  return ts <= nowMs;
}

export function useSavedAccounts(): SavedAccount[] {
  const [accounts, setAccounts] = useState<SavedAccount[]>(() => storedAccounts());

  useEffect(() => {
    const onLocal = (ev: Event) => {
      const detail = (ev as CustomEvent<SavedAccount[]>).detail;
      setAccounts(Array.isArray(detail) ? detail : storedAccounts());
    };
    const onStorage = (ev: StorageEvent) => {
      if (ev.key === ACCOUNTS_STORAGE) {
        setAccounts(storedAccounts());
      }
    };
    window.addEventListener(ACCOUNTS_EVENT, onLocal);
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener(ACCOUNTS_EVENT, onLocal);
      window.removeEventListener("storage", onStorage);
    };
  }, []);

  return accounts;
}
