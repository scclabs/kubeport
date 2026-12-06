import { beforeEach, describe, expect, it } from "bun:test";
import {
  apiFetch,
  describe as describeError,
  getInventory,
  storeKey,
  subscribeKey,
  usageTotals,
} from "../src/api";
import { removeAccount, storedAccounts, upsertAccount } from "../src/accounts";
import { currentAccount, listAccounts, saveAccount } from "../src/auth";
import { defaultClusterTab, getRoleCapabilities } from "../src/rbac";
import { buildManifest, initialFormValues, RESOURCE_BY_ID } from "../src/resources/definitions";
import { parseRoute } from "../src/router";

function installBrowserEnv() {
  const storageMap = new Map<string, string>();
  const storage: Storage = {
    get length() {
      return storageMap.size;
    },
    clear() {
      storageMap.clear();
    },
    getItem(key: string) {
      return storageMap.has(key) ? (storageMap.get(key) ?? null) : null;
    },
    key(index: number) {
      return Array.from(storageMap.keys())[index] ?? null;
    },
    removeItem(key: string) {
      storageMap.delete(key);
    },
    setItem(key: string, value: string) {
      storageMap.set(key, String(value));
    },
  };
  Object.defineProperty(globalThis, "localStorage", {
    value: storage,
    configurable: true,
    writable: true,
  });

  const listeners = new Map<string, Set<EventListener>>();
  Object.defineProperty(globalThis, "window", {
    value: {
      location: { protocol: "http:", host: "127.0.0.1:8090", hash: "#/", pathname: "/", search: "" },
      addEventListener(type: string, fn: EventListener) {
        let set = listeners.get(type);
        if (!set) {
          set = new Set();
          listeners.set(type, set);
        }
        set.add(fn);
      },
      removeEventListener(type: string, fn: EventListener) {
        listeners.get(type)?.delete(fn);
      },
      dispatchEvent(ev: Event) {
        for (const fn of listeners.get(ev.type) ?? []) {
          fn(ev);
        }
        return true;
      },
    },
    configurable: true,
    writable: true,
  });
}

describe("web console bugfix regressions", () => {
  beforeEach(() => {
    installBrowserEnv();
  });

  it("parseRoute preserves name, cluster, and action query params on #/workspaces", () => {
    expect(parseRoute("#/workspaces?name=team-a&cluster=bj-1&action=create")).toEqual({
      view: "resource",
      tab: "workspaces",
      workspace: undefined,
      inspect: "team-a",
      cluster: "bj-1",
      action: "create",
    });
  });

  it("defaultClusterTab routes workspace-admin to devboxes instead of cluster-admin-only resourcepools", () => {
    const wsAdmin = getRoleCapabilities({ user: "alice", role: "workspace-admin", namespaces: ["team-a"] });
    const platformAdmin = getRoleCapabilities({ user: "root", role: "cluster-admin", isClusterAdmin: true, namespaces: ["*"] });
    expect(defaultClusterTab(wsAdmin)).toBe("devboxes");
    expect(defaultClusterTab(platformAdmin)).toBe("resourcepools");
  });

  it("usageTotals queries groupBy=instanceType and preserves CPU-only metrics when gpuHours is 0", async () => {
    const urls: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      urls.push(String(input));
      return new Response(
        JSON.stringify({
          namespace: "team-a",
          totals: { cpuCoreHours: 12.5, gpuHours: 0 },
          buckets: [
            {
              key: "cpu-8c-32g",
              metrics: { cpuCoreHours: 12.5, memoryGiBHours: 50, gpuHours: 0 },
              records: 4,
            },
          ],
          recordCount: 4,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    const res = await usageTotals("team-a");
    expect(urls).toEqual(["/v1/namespaces/team-a/usage?groupBy=instanceType"]);
    expect(res.byInstanceType).toEqual([
      { instanceType: "cpu-8c-32g", metric: "cpu-core-hours", quantity: "12.5", records: 4 },
      { instanceType: "cpu-8c-32g", metric: "memory-gib-hours", quantity: "50", records: 4 },
    ]);
  });

  it("getInventory preserves displayName, cpu, memory, and resourcePools for non-admin flavor pickers", async () => {
    globalThis.fetch = (async () =>
      new Response(
        JSON.stringify({
          items: [
            {
              name: "gpu-h20-1x",
              displayName: "H20 x1",
              cpu: "16",
              memory: "128Gi",
              gpus: 1,
              gpuModel: "H20",
              rdma: true,
              resourcePools: ["pool-h20"],
              schedulableCount: 3,
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      )) as typeof fetch;

    const inv = await getInventory({ workspace: "team-a" });
    expect(inv.instanceTypes?.[0]).toMatchObject({
      flavor: "gpu-h20-1x",
      displayName: "H20 x1",
      cpu: "16",
      memory: "128Gi",
      resourcePools: ["pool-h20"],
      gpus: 1,
      gpuType: "H20",
      rdma: true,
      startable: 3,
    });
  });

  it("apiFetch preserves caller-supplied Authorization header instead of overwriting with active account", async () => {
    saveAccount({ id: "key-active", label: "Active", kind: "key", token: "kp_sk_active" });
    let seenAuth = "";
    globalThis.fetch = (async (_input: RequestInfo | URL, init?: RequestInit) => {
      seenAuth = new Headers(init?.headers).get("Authorization") ?? "";
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    }) as typeof fetch;

    await apiFetch("/v1/whoami", { headers: { Authorization: "Bearer kp_sk_candidate" } });
    expect(seenAuth).toBe("Bearer kp_sk_candidate");
  });

  it("storeKey reactivates existing OIDC credential without duplicating, stamping previous user, or double-firing", () => {
    saveAccount({
      id: "oidc-client-alice",
      label: "alice",
      kind: "oidc",
      user: "alice",
      token: "oidc_tok_alice",
      refreshToken: "oidc_refresh_alice",
      issuer: "https://idp.example.com",
      clientId: "console",
    });

    let events = 0;
    const unsub = subscribeKey(() => {
      events += 1;
    });

    // Adding a brand-new key must NOT inherit alice's user and must fire once.
    storeKey("kp_sk_bob");
    expect(events).toBe(1);
    expect(currentAccount()?.user).toBeUndefined();
    expect(listAccounts().items).toHaveLength(2);

    // Switching back to alice's OIDC token must reactivate the OIDC entry with refreshToken intact.
    storeKey("oidc_tok_alice");
    expect(events).toBe(2);
    expect(listAccounts().items).toHaveLength(2);
    expect(currentAccount()?.id).toBe("oidc-client-alice");
    expect(currentAccount()?.kind).toBe("oidc");
    expect(currentAccount()?.refreshToken).toBe("oidc_refresh_alice");
    unsub();
  });

  it("removeAccount by principal id also removes the matching auth.ts credential", () => {
    saveAccount({
      id: "oidc-client-alice",
      label: "alice",
      kind: "oidc",
      user: "alice",
      token: "tok_alice",
    });
    saveAccount({
      id: "key-bob",
      label: "bob",
      kind: "key",
      user: "bob",
      token: "tok_bob",
    });
    upsertAccount({ principal: "alice", token: "tok_alice", kind: "session" });
    upsertAccount({ principal: "bob", token: "tok_bob", kind: "apikey" });

    removeAccount("alice");
    expect(storedAccounts().map((a) => a.principal)).toEqual(["bob"]);
    expect(listAccounts().items.map((a) => a.id)).toEqual(["key-bob"]);
  });

  it("describeError handles already-described AsyncError objects without returning [object Object]", () => {
    expect(describeError({ code: "FORBIDDEN", message: "access denied", hint: "ask admin" })).toEqual({
      code: "FORBIDDEN",
      message: "access denied",
      hint: "ask admin",
    });
  });

  it("intcsv strips trailing empty items and rejects non-integer floats", () => {
    const def = RESOURCE_BY_ID.benchmarksuites;
    const ok = buildManifest(def, "bench-1", "team-a", {
      ...initialFormValues(def),
      workerCounts: "1, 2, 4, ",
    });
    expect(ok.error).toBeUndefined();
    expect((ok.manifest?.spec as Record<string, unknown>).workerCounts).toEqual([1, 2, 4]);

    const bad = buildManifest(def, "bench-1", "team-a", {
      ...initialFormValues(def),
      workerCounts: "1, 2.5",
    });
    expect(bad.error).toBeDefined();
  });

  it("CRD guided forms and columns align with pinned CRD schemas", () => {
    // TokenRateLimitPolicy requires targetGatewayRef and uses tokensPerMinute
    const trlp = buildManifest(
      RESOURCE_BY_ID.tokenratelimitpolicies,
      "rl-1",
      "team-a",
      initialFormValues(RESOURCE_BY_ID.tokenratelimitpolicies),
    );
    expect(trlp.error).toBeUndefined();
    const trlpSpec = trlp.manifest?.spec as Record<string, unknown>;
    expect(trlpSpec.targetGatewayRef).toEqual({ name: "default" });
    expect((trlpSpec.tiers as Array<Record<string, Record<string, unknown>>>)[0].limitsPerUser.tokensPerMinute).toBe(100000);

    // TrashedVolume requires capacity and accessModes
    const tv = buildManifest(RESOURCE_BY_ID.trashedvolumes, "tv-1", "team-a", {
      ...initialFormValues(RESOURCE_BY_ID.trashedvolumes),
      claimName: "data",
      volumeName: "pv-1",
    });
    expect(tv.error).toBeUndefined();
    expect((tv.manifest?.spec as Record<string, unknown>).capacity).toBe("100Gi");
    expect((tv.manifest?.spec as Record<string, unknown>).accessModes).toEqual(["ReadWriteOnce"]);

    // SSHRoute default rules include authorizedKeys and backendRefs[0].username
    const sr = buildManifest(
      RESOURCE_BY_ID.sshroutes,
      "route-1",
      "team-a",
      initialFormValues(RESOURCE_BY_ID.sshroutes),
    );
    expect(sr.error).toBeUndefined();
    const srRule = ((sr.manifest?.spec as Record<string, unknown>).rules as Array<Record<string, unknown>>)[0];
    expect(Array.isArray(srRule.authorizedKeys) && (srRule.authorizedKeys as unknown[]).length).toBeGreaterThan(0);
    expect((srRule.backendRefs as Array<Record<string, unknown>>)[0].username).toBeTruthy();

    // TrainTaskGroup default sweep uses envKeys + values and columns read succeededTasks/runningTasks
    const ttgDef = RESOURCE_BY_ID.traintaskgroups;
    const ttg = buildManifest(ttgDef, "grp-1", "team-a", initialFormValues(ttgDef));
    expect(ttg.error).toBeUndefined();
    expect((ttg.manifest?.spec as Record<string, unknown>).sweep).toEqual({
      envKeys: ["LR"],
      values: { LR: ["1e-4", "5e-5"] },
    });
    expect((ttg.manifest?.spec as Record<string, unknown>).failurePolicy).toBeUndefined();
    const jobsCol = ttgDef.columns.find((c) => c.label === "Jobs")!;
    expect(jobsCol.value({ status: { succeededTasks: 2, totalTasks: 4, runningTasks: 1 } })).toBe("2/4 (run 1)");

    // DevBoxCommit and DevBoxOperation use exact CRD field names
    const dbc = buildManifest(RESOURCE_BY_ID.devboxcommits, "cm-1", "team-a", {
      ...initialFormValues(RESOURCE_BY_ID.devboxcommits),
      devBoxName: "dev-1",
      "destination.repository": "reg/team/img",
      rebaseDevBox: true,
      ttlSecondsAfterFinished: "3600",
    });
    expect(dbc.error).toBeUndefined();
    expect((dbc.manifest?.spec as Record<string, unknown>).rebaseDevBox).toBe(true);
    expect((dbc.manifest?.spec as Record<string, unknown>).ttlSecondsAfterFinished).toBe(3600);

    const dboDef = RESOURCE_BY_ID.devboxoperations;
    const dbo = buildManifest(dboDef, "op-1", "team-a", {
      ...initialFormValues(dboDef),
      devBoxName: "dev-1",
      type: "Rebase",
      targetImage: "reg/base:v2",
    });
    expect(dbo.error).toBeUndefined();
    expect((dbo.manifest?.spec as Record<string, unknown>).targetImage).toBe("reg/base:v2");
    expect(dboDef.columns.find((c) => c.label === "Image")!.value({ spec: { targetImage: "reg/base:v2" } })).toBe(
      "reg/base:v2",
    );

    // ClusterModel requires baseModelRef for LoRAAdapter
    const cmDef = RESOURCE_BY_ID.clustermodels;
    const cm = buildManifest(cmDef, "lora-1", "", {
      ...initialFormValues(cmDef),
      displayName: "My LoRA",
      poolRef: "pool-1",
      artifactType: "LoRAAdapter",
    });
    expect(cm.error).toBeUndefined();
    expect((cm.manifest?.spec as Record<string, unknown>).baseModelRef).toEqual({
      name: "qwen3-8b",
      version: "v1",
    });

    // FileServer volumes is string[]
    const fs = buildManifest(RESOURCE_BY_ID.fileservers, "fs-1", "team-a", {
      ...initialFormValues(RESOURCE_BY_ID.fileservers),
      volumes: "shared, datasets",
    });
    expect(fs.error).toBeUndefined();
    expect((fs.manifest?.spec as Record<string, unknown>).volumes).toEqual(["shared", "datasets"]);
    expect((fs.manifest?.spec as Record<string, unknown>).replicas).toBeUndefined();

    // BenchmarkSuite Step column reads status.results.length / spec.workerCounts.length
    const bsCol = RESOURCE_BY_ID.benchmarksuites.columns.find((c) => c.label === "Step")!;
    expect(bsCol.value({ spec: { workerCounts: [1, 2, 4] }, status: { results: [{ workers: 1 }, { workers: 2 }] } })).toBe(
      "2/3",
    );

    // InferenceService Endpoint column reads status.eppServiceEndpoint
    const isCol = RESOURCE_BY_ID.inferenceservices.columns.find((c) => c.label === "Endpoint")!;
    expect(isCol.value({ status: { eppServiceEndpoint: "epp-qwen.team-a.svc:9002" } })).toBe("epp-qwen.team-a.svc:9002");
  });
});
