/**
 * Unit tests for delegated hash callback (`#/auth/callback?token=...&namespace=...`)
 * sessionStorage isolation.
 */
import { beforeEach, describe, expect, it } from "bun:test";
import {
  clearAccounts,
  clearEphemeralAccount,
  consumeHashAuthCallback,
  currentAccount,
  removeAccount,
  saveAccount,
} from "../src/auth";

function makeStorage(): Storage {
  const map = new Map<string, string>();
  return {
    get length() {
      return map.size;
    },
    clear() {
      map.clear();
    },
    getItem(key: string) {
      return map.has(key) ? (map.get(key) ?? null) : null;
    },
    key(index: number) {
      return Array.from(map.keys())[index] ?? null;
    },
    removeItem(key: string) {
      map.delete(key);
    },
    setItem(key: string, value: string) {
      map.set(key, String(value));
    },
  };
}

function makeFakeJwt(payload: Record<string, unknown>): string {
  const enc = (obj: Record<string, unknown>) =>
    Buffer.from(JSON.stringify(obj)).toString("base64url");
  return `${enc({ alg: "EdDSA", typ: "JWT" })}.${enc(payload)}.fakesig`;
}

describe("delegated hash auth callback", () => {
  beforeEach(() => {
    Object.defineProperty(globalThis, "localStorage", {
      value: makeStorage(),
      configurable: true,
      writable: true,
    });
    Object.defineProperty(globalThis, "sessionStorage", {
      value: makeStorage(),
      configurable: true,
      writable: true,
    });
  });

  it("ignores non-callback hashes", () => {
    const res = consumeHashAuthCallback("#/devboxes?workspace=team-a");
    expect(res.handled).toBe(false);
    expect(currentAccount()).toBeUndefined();
  });

  it("stores delegated JWT in sessionStorage without clobbering localStorage accounts", () => {
    saveAccount({
      id: "key-local",
      label: "local-admin",
      kind: "key",
      token: "kp_sk_saved_local",
      user: "local-admin",
    });

    const exp = Math.floor(Date.now() / 1000) + 1800;
    const jwt = makeFakeJwt({
      iss: "https://cloud.example.com",
      sub: "carol@acme",
      role: "workspace-viewer",
      namespaces: ["team-a"],
      exp,
    });

    const res = consumeHashAuthCallback(
      `#/auth/callback?token=${encodeURIComponent(jwt)}&namespace=team-a&returnUrl=${encodeURIComponent("https://cloud.example.com/workspaces/team-a")}`,
    );
    expect(res.handled).toBe(true);
    expect(res.error).toBeUndefined();
    expect(res.namespace).toBe("team-a");
    expect(res.returnUrl).toBe("https://cloud.example.com/workspaces/team-a");

    const active = currentAccount();
    expect(active?.ephemeral).toBe(true);
    expect(active?.token).toBe(jwt);
    expect(active?.user).toBe("carol@acme");
    expect(active?.lockedNamespace).toBe("team-a");
    expect(active?.expiresAt).toBe(exp * 1000);

    // Clearing or removing ephemeral session falls back to saved localStorage account.
    removeAccount(active!.id);
    expect(currentAccount()?.id).toBe("key-local");
  });

  it("rejects javascript: or cross-origin plaintext http: returnUrl and missing token", () => {
    const res = consumeHashAuthCallback("#/auth/callback?namespace=team-a&returnUrl=javascript:alert(1)");
    expect(res.handled).toBe(true);
    expect(res.error).toBeDefined();
    expect(res.returnUrl).toBeUndefined();
    expect(currentAccount()).toBeUndefined();

    const httpRes = consumeHashAuthCallback(
      `#/auth/callback?token=${encodeURIComponent(makeFakeJwt({ sub: "bob" }))}&namespace=team-a&returnUrl=${encodeURIComponent("http://evil.example.com/phish")}`,
    );
    expect(httpRes.handled).toBe(true);
    expect(httpRes.returnUrl).toBeUndefined();
    expect(localStorage.getItem("kp.accounts.v1")).toBeNull();

    clearEphemeralAccount();
    clearAccounts();
  });
});
