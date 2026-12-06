/**
 * Unit tests for multi-account session switcher persistence.
 */
import { beforeEach, describe, expect, it } from "bun:test";
import {
  ACCOUNTS_STORAGE,
  isAccountExpired,
  markAccountInvalid,
  removeAccount,
  storedAccounts,
  upsertAccount,
} from "../src/accounts";
import { decodeJwtClaims, extractCredentialFromInput } from "../src/auth";

function installMockLocalStorage() {
  const map = new Map<string, string>();
  const storage: Storage = {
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
  Object.defineProperty(globalThis, "localStorage", {
    value: storage,
    configurable: true,
    writable: true,
  });
}

describe("saved accounts store", () => {
  beforeEach(() => {
    installMockLocalStorage();
  });

  it("stores multiple accounts sorted by most recently used", () => {
    upsertAccount({
      principal: "admin@local",
      token: "kp_sess_admin",
      kind: "session",
      role: "platform_admin",
      lastUsedAt: "2026-11-23T10:00:00.000Z",
    });
    upsertAccount({
      principal: "alice@team-a",
      token: "kp_sess_alice",
      kind: "session",
      role: "user",
      workspaces: ["team-a"],
      lastUsedAt: "2026-11-23T10:05:00.000Z",
    });

    const list = storedAccounts();
    expect(list).toHaveLength(2);
    expect(list[0].principal).toBe("alice@team-a");
    expect(list[0].role).toBe("user");
    expect(list[0].workspaces).toEqual(["team-a"]);
    expect(list[1].principal).toBe("admin@local");
    expect(list[1].role).toBe("platform_admin");
  });

  it("deduplicates by principal and preserves metadata on refresh", () => {
    upsertAccount({
      principal: "admin@local",
      token: "kp_sess_1",
      kind: "session",
      expiresAt: "2026-11-24T00:00:00.000Z",
      lastUsedAt: "2026-11-23T10:00:00.000Z",
    });
    upsertAccount({
      principal: "admin@local",
      token: "kp_sess_1",
      kind: "session",
      role: "platform_admin",
      lastUsedAt: "2026-11-23T10:02:00.000Z",
    });

    const list = storedAccounts();
    expect(list).toHaveLength(1);
    expect(list[0].role).toBe("platform_admin");
    expect(list[0].expiresAt).toBe("2026-11-24T00:00:00.000Z");
  });

  it("removes an account by id or token and clears storage when empty", () => {
    upsertAccount({
      principal: "admin@local",
      token: "kp_sess_admin",
      kind: "session",
    });
    upsertAccount({
      principal: "bob@team-b",
      token: "kp_sk_bob",
      kind: "apikey",
    });

    removeAccount("admin@local");
    expect(storedAccounts().map((a) => a.principal)).toEqual(["bob@team-b"]);

    removeAccount("kp_sk_bob");
    expect(storedAccounts()).toEqual([]);
    expect(localStorage.getItem(ACCOUNTS_STORAGE)).toBeNull();
  });

  it("detects expired sessions and ignores malformed storage", () => {
    const now = Date.parse("2026-11-23T12:00:00.000Z");
    expect(
      isAccountExpired(
        {
          id: "a",
          principal: "a",
          token: "t",
          kind: "session",
          expiresAt: "2026-11-23T11:00:00.000Z",
          lastUsedAt: "2026-11-23T10:00:00.000Z",
        },
        now,
      ),
    ).toBe(true);
    expect(
      isAccountExpired(
        {
          id: "b",
          principal: "b",
          token: "t",
          kind: "apikey",
          lastUsedAt: "2026-11-23T10:00:00.000Z",
        },
        now,
      ),
    ).toBe(false);

    localStorage.setItem(ACCOUNTS_STORAGE, "not-json");
    expect(storedAccounts()).toEqual([]);
  });

  it("marks rejected sessions invalid and clears invalid flag on fresh login", () => {
    upsertAccount({
      principal: "admin@local",
      loginName: "admin@local",
      token: "kp_sess_old",
      kind: "session",
      role: "platform_admin",
    });

    markAccountInvalid("kp_sess_old");
    const afterReject = storedAccounts();
    expect(afterReject).toHaveLength(1);
    expect(afterReject[0].invalid).toBe(true);
    expect(afterReject[0].loginName).toBe("admin@local");

    upsertAccount({
      principal: "admin@local",
      loginName: "admin@local",
      token: "kp_sess_new",
      kind: "session",
      invalid: false,
    });
    const afterRelogin = storedAccounts();
    expect(afterRelogin).toHaveLength(1);
    expect(afterRelogin[0].token).toBe("kp_sess_new");
    expect(afterRelogin[0].invalid).toBeUndefined();
    expect(afterRelogin[0].role).toBe("platform_admin");
  });

  it("extracts Workspace ServiceAccount JWTs and context metadata from kubeconfig YAML/JSON", () => {
    const header = Buffer.from(JSON.stringify({ alg: "RS256", typ: "JWT" })).toString("base64url");
    const payload = Buffer.from(
      JSON.stringify({
        sub: "system:serviceaccount:workspace-accounts:wsn-team-a-alice",
        exp: 1800000000,
        "kubernetes.io": {
          serviceaccount: { name: "wsn-team-a-alice", uid: "uid-1" },
          namespace: "workspace-accounts",
        },
      }),
    ).toString("base64url");
    const fakeJwt = `${header}.${payload}.sig`;

    const claims = decodeJwtClaims(fakeJwt);
    expect(claims?.saNamespace).toBe("workspace-accounts");
    expect(claims?.saName).toBe("wsn-team-a-alice");
    expect(claims?.exp).toBe(1800000000);

    const kubeconfigYaml = [
      "apiVersion: v1",
      "kind: Config",
      "current-context: ws-alice@team-a",
      "clusters:",
      "- name: prod",
      "  cluster:",
      "    server: https://k8s.example.com:6443",
      "contexts:",
      "- name: ws-alice@team-a",
      "  context:",
      "    cluster: prod",
      "    namespace: team-a",
      "    user: wsn-team-a-alice",
      "users:",
      "- name: wsn-team-a-alice",
      "  user:",
      `    token: ${fakeJwt}`,
    ].join("\n");

    const parsed = extractCredentialFromInput(kubeconfigYaml);
    expect(parsed.source).toBe("kubeconfig");
    expect(parsed.kind).toBe("workspace");
    expect(parsed.token).toBe(fakeJwt);
    expect(parsed.contextName).toBe("ws-alice@team-a");
    expect(parsed.namespace).toBe("team-a");

    upsertAccount({
      principal: "alice",
      token: parsed.token,
      kind: "workspace",
      role: "viewer",
      workspaces: ["team-a"],
    });
    expect(storedAccounts()[0]?.kind).toBe("workspace");
    expect(storedAccounts()[0]?.role).toBe("viewer");
  });
});
