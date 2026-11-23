/**
 * Multi-account session switcher store persisted per browser (`kp.savedAccounts`).
 *
 * Lets operators keep multiple signed-in identities (for example a Platform Admin
 * and a regular Workspace member) in the same browser and switch between them in
 * one click from the sidebar account popover, command palette (`⌘K`), or login
 * screen without re-entering credentials each time.
 */

import { useEffect, useState } from "react";
import type { UserRole } from "./rbac";

export interface SavedAccount {
  id: string;
  principal: string;
  token: string;
  kind: "session" | "apikey";
  role?: UserRole;
  workspaces?: string[];
  expiresAt?: string;
  lastUsedAt: string;
}

export const ACCOUNTS_STORAGE = "kp.savedAccounts";
export const ACCOUNTS_EVENT = "kp:accounts-changed";

const MAX_SAVED_ACCOUNTS = 12;

function isRecord(v: unknown): v is Record<string, unknown> {
  return Boolean(v) && typeof v === "object" && !Array.isArray(v);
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
      const kind = item.kind === "apikey" ? "apikey" : "session";
      const role =
        item.role === "platform_admin" || item.role === "user" ? item.role : undefined;
      const workspaces = Array.isArray(item.workspaces)
        ? item.workspaces.filter((w): w is string => typeof w === "string" && w.length > 0)
        : undefined;
      const expiresAt = typeof item.expiresAt === "string" ? item.expiresAt : undefined;
      const lastUsedAt =
        typeof item.lastUsedAt === "string" ? item.lastUsedAt : new Date(0).toISOString();
      out.push({ id, principal, token, kind, role, workspaces, expiresAt, lastUsedAt });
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
    token,
    kind: entry.kind,
    role: entry.role ?? prev?.role,
    workspaces: entry.workspaces ?? prev?.workspaces,
    expiresAt: entry.expiresAt ?? (prev && prev.token === token ? prev.expiresAt : undefined),
    lastUsedAt: now,
  };
  const rest = existing.filter((a) => a.id !== id && a.token !== token);
  return writeAccounts([merged, ...rest]);
}

export function removeAccount(idOrToken: string): SavedAccount[] {
  const key = idOrToken.trim();
  if (!key) {
    return storedAccounts();
  }
  const next = storedAccounts().filter((a) => a.id !== key && a.token !== key);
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
