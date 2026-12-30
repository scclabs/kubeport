import { readFileSync } from "node:fs";
import { beforeEach, describe, expect, it } from "bun:test";
import {
  apiFetch,
  assertSafeOIDCEndpoint,
  describe as describeError,
  execWorkload,
  fetchLogs,
  getInventory,
  listPublicImages,
  listStorageClasses,
  mintSTSToken,
  storeKey,
  subscribeKey,
  usageTotals,
  type ClusterCapabilities,
} from "../src/api";
import { safeExternalHref } from "../src/resources/ResourceDetailPage";
import { removeAccount, storedAccounts, upsertAccount } from "../src/accounts";
import { currentAccount, listAccounts, saveAccount } from "../src/auth";
import {
  canMutateResource,
  defaultClusterTab,
  getRoleCapabilities,
  isResourceAvailable,
  isResourceEnabledByCluster,
} from "../src/rbac";
import {
  buildManifest,
  findPvcWorkloadConsumers,
  findResource,
  findTabGroupForResource,
  formatPvcAccessMode,
  formatPvcSizeSummary,
  getPvcExpansionState,
  initialFormValues,
  parseStorageQuantityBytes,
  phaseOf,
  poolMetrics,
  resolveCreateWorkspace,
  RESOURCE_BY_ID,
  RESOURCE_TAB_GROUPS,
  RESOURCES,
  splitStorageQuantity,
  stepStorageQuantity,
  summarizePvcInventory,
  validateName,
  validatePvcExpandTarget,
} from "../src/resources/definitions";
import {
  buildFileServerUrl,
  buildFileSessionCommands,
  isTextPreviewable,
  parseDufsListing,
  parseWebDavPropfind,
  resolveBrowserFileServerUrl,
  resolveFileSessionToken,
  resolvePvcMountPath,
} from "../src/resources/pvcFileBrowser";
import {
  consumePendingWorkloadDraft,
  setPendingWorkloadDraft,
} from "../src/mlPrefs";
import { parseRoute } from "../src/router";
import {
  fallbackOverviewScope,
  isRecoverableWorkspaceError,
  resolveInitialOverviewScope,
} from "../src/workspace";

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

  it("usageTotals aggregates native ResourceUsageSummary CRDs and preserves CPU-only metrics when gpuHours is 0", async () => {
    const urls: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      urls.push(String(input));
      return new Response(
        JSON.stringify({
          items: [
            {
              metadata: {
                name: "sum-1",
                namespace: "team-a",
                labels: { "workspace.scclabs.dev/instance-type": "cpu-8c-32g" },
              },
              spec: {
                meterRef: "default",
                windowStart: "2026-12-01T00:00:00Z",
                windowEnd: "2026-12-01T01:00:00Z",
              },
              status: {
                recordCount: 4,
                usage: {
                  cpuMilliCoreSeconds: 12.5 * 1000 * 3600,
                  memoryByteSeconds: 50 * 1024 * 1024 * 1024 * 3600,
                  extendedSeconds: { "nvidia.com/gpu": 0 },
                },
              },
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    const res = await usageTotals("team-a");
    expect(urls).toEqual(["/v1/namespaces/team-a/resourceusagesummaries"]);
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
    const def = {
      ...RESOURCE_BY_ID.traintasks,
      fields: [{ path: "workerCounts", label: "Worker counts", type: "intcsv" as const, required: true }],
    };
    const ok = buildManifest(def, "bench-1", "team-a", {
      workerCounts: "1, 2, 4, ",
    });
    expect(ok.error).toBeUndefined();
    expect((ok.manifest?.spec as Record<string, unknown>).workerCounts).toEqual([1, 2, 4]);

    const bad = buildManifest(def, "bench-1", "team-a", {
      workerCounts: "1, 2.5",
    });
    expect(bad.error).toBeDefined();
  });

  it("CRD guided forms and columns align with pinned CRD schemas", () => {
    // InferenceDeployment uses spec.roles[] and spec.servingPorts (inference 0.10+)
    const id = buildManifest(
      RESOURCE_BY_ID.inferencedeployments,
      "qwen-svc",
      "team-a",
      initialFormValues(RESOURCE_BY_ID.inferencedeployments),
    );
    expect(id.error).toBeUndefined();
    const idSpec = id.manifest?.spec as Record<string, unknown>;
    expect(Array.isArray(idSpec.roles)).toBe(true);
    expect((idSpec.roles as Array<Record<string, unknown>>)[0]?.image).toBeTruthy();
    expect(idSpec.servingPorts).toEqual([8000]);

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

    // TrainTask uses training.scclabs.dev/v1alpha1 with spec.roles[] (training 0.13+)
    const ttDef = RESOURCE_BY_ID.traintasks;
    expect(ttDef.apiVersion).toBe("training.scclabs.dev/v1alpha1");
    const tt = buildManifest(ttDef, "run-1", "team-a", {
      ...initialFormValues(ttDef),
      image: "nvcr.io/nvidia/pytorch:25.08-py3",
    });
    expect(tt.error).toBeUndefined();
    expect((tt.manifest as Record<string, unknown>).apiVersion).toBe("training.scclabs.dev/v1alpha1");
    expect(Array.isArray((tt.manifest?.spec as Record<string, unknown>).roles)).toBe(true);

    // DevBoxCommit enforces optimizeBaseLayers compression constraint (devbox 0.17+)
    const dbcBad = buildManifest(RESOURCE_BY_ID.devboxcommits, "cm-bad", "team-a", {
      ...initialFormValues(RESOURCE_BY_ID.devboxcommits),
      devBoxName: "dev-1",
      "destination.repository": "reg/team/img",
      compression: "gzip",
      optimizeBaseLayers: true,
    });
    expect(dbcBad.error).toContain("optimizeBaseLayers");

    // FileServer enforces suspend & alwaysOn mutual exclusion (fileserver 0.8+)
    const fsBad = buildManifest(RESOURCE_BY_ID.fileservers, "data", "team-a", {
      ...initialFormValues(RESOURCE_BY_ID.fileservers),
      suspend: true,
      alwaysOn: true,
    });
    expect(fsBad.error).toContain("alwaysOn");

    // DevBoxCommit and DevBoxOperation use exact CRD field names
    const dbc = buildManifest(RESOURCE_BY_ID.devboxcommits, "cm-1", "team-a", {
      ...initialFormValues(RESOURCE_BY_ID.devboxcommits),
      devBoxName: "dev-1",
      "destination.repository": "reg/team/img",
      optimizeBaseLayers: true,
      rebaseDevBox: true,
      ttlSecondsAfterFinished: "3600",
    });
    expect(dbc.error).toBeUndefined();
    expect((dbc.manifest?.spec as Record<string, unknown>).optimizeBaseLayers).toBe(true);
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

    // FileServer 0.8+ supports named instances, authMode, executionMode, and spec.mounts[]
    const fs = buildManifest(RESOURCE_BY_ID.fileservers, "data", "team-a", {
      ...initialFormValues(RESOURCE_BY_ID.fileservers),
      authMode: "Kubernetes",
      executionMode: "Shared",
      mounts: '[{"claimName":"shared"},{"name":"inputs","claimName":"datasets","readOnly":true}]',
    });
    expect(fs.error).toBeUndefined();
    expect((fs.manifest?.spec as Record<string, unknown>).authMode).toBe("Kubernetes");
    expect((fs.manifest?.spec as Record<string, unknown>).executionMode).toBe("Shared");
    expect((fs.manifest?.spec as Record<string, unknown>).mounts).toEqual([
      { claimName: "shared" },
      { name: "inputs", claimName: "datasets", readOnly: true },
    ]);
    expect((fs.manifest?.spec as Record<string, unknown>).replicas).toBeUndefined();

    // InferenceDeployment Endpoint and Replicas columns handle status.eppServiceEndpoint and suspended status.roles[]
    const isCol = RESOURCE_BY_ID.inferencedeployments.columns.find((c) => c.label === "Endpoint")!;
    expect(isCol.value({ status: { eppServiceEndpoint: "epp-qwen.team-a.svc:9002" } })).toBe("epp-qwen.team-a.svc:9002");
    const repCol = RESOURCE_BY_ID.inferencedeployments.columns.find((c) => c.label === "Replicas")!;
    expect(
      repCol.value({
        spec: { suspend: true, roles: [{ name: "serving", replicas: 1 }] },
        status: { roles: [{ name: "serving", readyReplicas: 0, desiredReplicas: 0 }] },
      }),
    ).toBe("0/0");

    // TrainTask Flavor column reads dotted label key from spec.roles[].podLabels
    const flavorCol = RESOURCE_BY_ID.traintasks.columns.find((c) => c.label === "Flavor")!;
    expect(
      flavorCol.value({
        spec: {
          roles: [
            {
              name: "worker",
              replicas: 1,
              podLabels: { "workspace.scclabs.dev/instance-type": "gpu-5090-8x" },
            },
          ],
        },
      }),
    ).toBe("gpu-5090-8x");
  });

  it("recovers from stale remembered workspace (404/403/400) after login", () => {
    const admin = { platformAdmin: true, isClusterAdmin: true, workspaces: ["*"] };
    const tenant = { platformAdmin: false, isClusterAdmin: false, workspaces: ["team-a", "team-b"] };

    // Platform admin keeps remembered workspace initially, then falls back to all workspaces on 404/403/400.
    expect(resolveInitialOverviewScope("modelbest", admin)).toBe("modelbest");
    expect(fallbackOverviewScope("modelbest", { status: 404 }, admin)).toBe("");
    expect(fallbackOverviewScope("modelbest", { status: 403 }, admin)).toBe("");
    expect(fallbackOverviewScope("modelbest", { status: 400 }, admin)).toBe("");
    expect(fallbackOverviewScope("modelbest", { status: 401 }, admin)).toBeUndefined();
    expect(fallbackOverviewScope("modelbest", { status: 500 }, admin)).toBeUndefined();
    expect(fallbackOverviewScope("", { status: 404 }, admin)).toBeUndefined();

    // Workspace-scoped user clamps stale remembered workspace to an allowed one, and falls back to another allowed ws on 404.
    expect(resolveInitialOverviewScope("modelbest", tenant)).toBe("team-a");
    expect(resolveInitialOverviewScope("team-b", tenant)).toBe("team-b");
    expect(resolveInitialOverviewScope("", tenant)).toBe("team-a");
    expect(fallbackOverviewScope("team-a", { status: 404 }, tenant)).toBe("team-b");
    expect(
      fallbackOverviewScope("team-a", { status: 404 }, { platformAdmin: false, workspaces: ["team-a"] }),
    ).toBeUndefined();

    // Unauthenticated initial load does not drop remembered workspace before login.
    expect(resolveInitialOverviewScope("modelbest", undefined)).toBe("modelbest");
    expect(isRecoverableWorkspaceError({ status: 404 })).toBe(true);
    expect(isRecoverableWorkspaceError({ status: 401 })).toBe(false);
  });

  it("RESOURCE_TAB_GROUPS covers every whitelisted resource once without duplicates", () => {
    const seen = new Set<string>();
    for (const g of RESOURCE_TAB_GROUPS) {
      for (const tab of g.tabs) {
        expect(seen.has(tab)).toBe(false);
        seen.add(tab);
      }
    }
    for (const def of RESOURCES) {
      expect(seen.has(def.id)).toBe(true);
    }
    // workspaces belongs exclusively to management so all management CRDs are reachable.
    expect(findTabGroupForResource("workspaces")?.id).toBe("management");
    expect(findTabGroupForResource("resourcepools")?.id).toBe("resources");
    expect(findTabGroupForResource("instancetypes")?.id).toBe("resources");
  });

  it("filters resources by live /v1/capabilities modules and features", () => {
    const adminCaps = getRoleCapabilities({ user: "root", role: "cluster-admin", isClusterAdmin: true });
    const clusterCaps: ClusterCapabilities = {
      cluster: "bz1-dev1",
      modules: { devbox: true, training: false, imgbuild: false, harbor: true, workspace: true },
      features: {
        devboxes: true,
        trainTasks: false,
        imageBuilds: false,
        images: true,
        workspaces: true,
      },
    };
    expect(isResourceEnabledByCluster("devboxes", clusterCaps)).toBe(true);
    expect(isResourceEnabledByCluster("traintasks", clusterCaps)).toBe(false);
    // Harbor images=true keeps imagebuilds tab reachable even when imgbuild operator is absent.
    expect(isResourceEnabledByCluster("imagebuilds", clusterCaps)).toBe(true);
    expect(isResourceAvailable("traintasks", adminCaps, clusterCaps)).toBe(false);
    expect(isResourceAvailable("devboxes", adminCaps, clusterCaps)).toBe(true);
  });

  it("wires public images, storageclasses, STS token minting, multi-pod logs/exec, and workload usage", async () => {
    const calls: Array<{ url: string; method: string; body?: unknown }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      const body = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
      calls.push({ url, method, body });
      if (url.startsWith("/v1/images/public")) {
        return new Response(JSON.stringify({ items: [{ repository: "maas/pytorch", digest: "sha256:abc", imageRef: "cr/maas/pytorch:latest", size: 1024 }], total: 1 }), { status: 200 });
      }
      if (url.includes("/storageclasses")) {
        return new Response(JSON.stringify({ items: [{ name: "block-nvme", allowVolumeExpansion: true, isDefault: true }], total: 1 }), { status: 200 });
      }
      if (url === "/v1/sts/token") {
        return new Response(JSON.stringify({ access_token: "eyJ.sts", token_type: "Bearer", expires_in: 900, expires_at: "2026-12-18T00:00:00Z", kid: "k1" }), { status: 200 });
      }
      if (url.includes("/resourceusagesummaries")) {
        return new Response(
          JSON.stringify({
            items: [
              {
                metadata: { name: "sum-dev-1", namespace: "team-a" },
                spec: {
                  meterRef: "default",
                  windowStart: "2026-12-18T00:00:00Z",
                  windowEnd: "2026-12-18T02:00:00Z",
                  workloadRef: { kind: "DevBox", name: "dev-1" },
                },
                status: {
                  recordCount: 2,
                  activeSeconds: 7200,
                  usage: {
                    extendedSeconds: { "nvidia.com/gpu": 4 * 3600 },
                  },
                },
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.includes(":logs")) {
        return new Response("hello logs", { status: 200, headers: { "X-Kubeport-Pod": "tt-worker-1", "X-Kubeport-Container": "trainer" } });
      }
      return new Response(JSON.stringify({ pod: "tt-worker-1", stdout: "ok", stderr: "", exitCode: 0, truncated: false }), { status: 200 });
    }) as typeof fetch;

    const pub = await listPublicImages({ category: "devbox", framework: "pytorch", q: "cuda" });
    expect(pub.total).toBe(1);
    const scAll = await listStorageClasses();
    expect(scAll[0]?.name).toBe("block-nvme");
    const scNs = await listStorageClasses("team-a");
    expect(scNs[0]?.name).toBe("block-nvme");

    const sts = await mintSTSToken("team-a", { audience: "ssh-gateway", scope: "ssh:connect", ttlSeconds: 900 });
    expect(sts).toEqual({
      accessToken: "eyJ.sts",
      tokenType: "Bearer",
      expiresIn: 900,
      expiresAt: "2026-12-18T00:00:00Z",
      kid: "k1",
    });

    const usage = await usageTotals("team-a", undefined, undefined, "workload");
    expect(usage.totals.map((m) => m.metric)).toEqual(["gpu-hours", "running-hours"]);
    expect(usage.byInstanceType?.[0]?.kind).toBe("DevBox");

    const logs = await fetchLogs("traintasks", "tt-1", "team-a", { role: "worker", rank: 1, tailLines: 50 });
    expect(logs.pod).toBe("tt-worker-1");
    expect(logs.container).toBe("trainer");

    const exec = await execWorkload("traintasks", "tt-1", ["nvidia-smi"], "team-a", { role: "worker", rank: 1, timeoutSeconds: 45 });
    expect(exec.pod).toBe("tt-worker-1");

    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "GET /v1/images/public?category=devbox&framework=pytorch&q=cuda",
      "GET /v1/storageclasses",
      "GET /v1/namespaces/team-a/storageclasses",
      "POST /v1/sts/token",
      "GET /v1/namespaces/team-a/resourceusagesummaries",
      "GET /v1/namespaces/team-a/traintasks/tt-1:logs?tailLines=50&role=worker&rank=1",
      "POST /v1/namespaces/team-a/traintasks/tt-1:exec",
    ]);
    expect(calls[3].body).toEqual({ namespace: "team-a", audience: "ssh-gateway", scope: "ssh:connect", ttl_seconds: 900 });
    expect(calls[6].body).toEqual({ command: ["nvidia-smi"], role: "worker", rank: 1, timeoutSeconds: 45 });

    // Security regressions (S-04, S-25): block javascript:/data: hrefs & non-HTTPS remote OIDC endpoints.
    expect(safeExternalHref("javascript:alert(1)")).toBeUndefined();
    expect(safeExternalHref("data:text/html,<script>alert(1)</script>")).toBeUndefined();
    expect(safeExternalHref("https://jupyter.example.com/lab")).toBe("https://jupyter.example.com/lab");
    expect(assertSafeOIDCEndpoint("https://idp.example.com/oauth/token", "token_endpoint")).toBe(
      "https://idp.example.com/oauth/token",
    );
    expect(assertSafeOIDCEndpoint("http://127.0.0.1:5556/dex/token", "token_endpoint")).toBe(
      "http://127.0.0.1:5556/dex/token",
    );
    expect(() =>
      assertSafeOIDCEndpoint("http://attacker.example.com/token", "token_endpoint"),
    ).toThrow();
  });

  it("enforces CRD CEL constraints, name rules, SSHRoute parent conditions, and accurate poolMetrics", () => {
    // SSHRoute status.parents[].conditions -> Ready/Failed phase
    expect(
      phaseOf({
        status: {
          parents: [{ conditions: [{ type: "Accepted", status: "True" }] }],
        },
      }),
    ).toBe("Ready");
    expect(
      phaseOf({
        status: {
          parents: [{ conditions: [{ type: "Accepted", status: "False", reason: "NotAllowedByListeners" }] }],
        },
      }),
    ).toBe("Degraded");

    // poolMetrics uses real ResourcePool status fields without substituting hotSpareGPU for freeGPU
    const pm = poolMetrics({
      status: {
        healthyNodes: 3,
        totalNodes: 4,
        unhealthyNodes: 1,
        totalGPU: 32,
        allocatedGPU: 20,
        freeGPU: 12,
        hotSpareGPU: 4,
      },
    });
    expect(pm.totalGPU).toBe(32);
    expect(pm.freeGPU).toBe(12);
    expect(pm.hotSpareGPU).toBe(4);
    expect(pm.unhealthyNodes).toBe(1);

    // Name validation constraints per CRD
    expect(validateName("a".repeat(41), "en", RESOURCE_BY_ID.workspaces)).toBeDefined();
    expect(validateName("team-build", "en", RESOURCE_BY_ID.workspaces)).toBeDefined();
    expect(validateName("prod.v1", "en", RESOURCE_BY_ID.workspacetemplates)).toBeUndefined();

    // DevBoxCommit Freeze + rebaseDevBox rejected
    expect(
      buildManifest(RESOURCE_BY_ID.devboxcommits, "cm-bad", "team-a", {
        ...initialFormValues(RESOURCE_BY_ID.devboxcommits),
        devBoxName: "dev-1",
        "destination.repository": "repo/img",
        consistency: "Freeze",
        rebaseDevBox: true,
      }).error,
    ).toBeDefined();

    // DevBoxOperation Snapshot & Rebase allow omitted optional fields; RestoreRootDisk requires snapshotName
    expect(
      buildManifest(RESOURCE_BY_ID.devboxoperations, "op-snap", "team-a", {
        ...initialFormValues(RESOURCE_BY_ID.devboxoperations),
        devBoxName: "dev-1",
        type: "Snapshot",
        targetImage: "",
      }).error,
    ).toBeUndefined();
    expect(
      buildManifest(RESOURCE_BY_ID.devboxoperations, "op-restore-missing", "team-a", {
        ...initialFormValues(RESOURCE_BY_ID.devboxoperations),
        devBoxName: "dev-1",
        type: "RestoreRootDisk",
        snapshotName: "",
      }).error,
    ).toBeDefined();

    // TrashedVolume restore + purge mutually exclusive
    expect(
      buildManifest(RESOURCE_BY_ID.trashedvolumes, "tv-bad", "team-a", {
        ...initialFormValues(RESOURCE_BY_ID.trashedvolumes),
        claimName: "data",
        volumeName: "pv-1",
        restore: true,
        purge: true,
      }).error,
    ).toBeDefined();

    // InstanceType gpu > 0 requires gpuModel
    expect(
      buildManifest(RESOURCE_BY_ID.instancetypes, "it-bad", "", {
        ...initialFormValues(RESOURCE_BY_ID.instancetypes),
        displayName: "Bad GPU",
        gpu: "1",
        gpuModel: "",
      }).error,
    ).toBeDefined();
  });

  it("aligns console UI primitives with shadcn/ui while preserving theme tokens, radius, and clean tab/form styles", () => {
    const styleCss = readFileSync(new URL("../src/style.css", import.meta.url), "utf8");
    const tabsTsx = readFileSync(new URL("../src/components/ui/tabs.tsx", import.meta.url), "utf8");
    const buttonTsx = readFileSync(new URL("../src/components/ui/button.tsx", import.meta.url), "utf8");
    const nativeSelectTsx = readFileSync(
      new URL("../src/components/ui/native-select.tsx", import.meta.url),
      "utf8",
    );

    // Do not import @ui-sdk/core/web.css (it injects underlines, borders, and inset rules that fight shadcn/ui).
    expect(styleCss).not.toContain("@ui-sdk/core/web.css");

    // Preserve the project's theme primary color and border-radius scale.
    expect(styleCss).toContain("--primary: oklch(0.546 0.196 258);");
    expect(styleCss).toContain("--radius: 0.75rem;");

    // Mixing primary blue with oklch(L 0 0) in polar oklch drifts hue through ~350deg (pink).
    expect(styleCss).not.toMatch(/color-mix\(\s*in\s+oklch\b/i);
    expect(styleCss).toContain("--ve-blue-surface: color-mix(in oklab, var(--primary) 8%, var(--background));");
    expect(styleCss).toContain("--ve-blue-surface: color-mix(in oklab, var(--sidebar-primary) 12%, var(--card));");

    // Keep base links un-underlined so tabs/buttons rendered as <a> stay clean.
    expect(styleCss).toMatch(/@layer\s+base\s*\{[\s\S]*?a\s*\{[\s\S]*?text-decoration:\s*none;/);

    // Tabs, Button, and NativeSelect follow shadcn/ui New York design.
    expect(tabsTsx).toContain("no-underline");
    expect(tabsTsx).toContain("border-transparent");
    expect(tabsTsx).toContain("focus-visible:ring-[3px]");
    expect(buttonTsx).toContain("focus-visible:ring-[3px]");
    expect(nativeSelectTsx).toContain("appearance-none");
    expect(nativeSelectTsx).toContain("ChevronDownIcon");
  });

  it("hides inline workspace picker on create forms when top-left workspace context is set (Plan A)", () => {
    // Namespaced create with top-left workspace selected -> inherit context & hide redundant picker.
    expect(resolveCreateWorkspace(true, "team-a", "team-b")).toEqual({
      workspace: "team-a",
      showPicker: false,
    });
    // Namespaced create from admin "All workspaces" (context="") -> show required picker with fallback.
    expect(resolveCreateWorkspace(true, "", "team-b")).toEqual({
      workspace: "team-b",
      showPicker: true,
    });
    expect(resolveCreateWorkspace(true, "   ", "")).toEqual({
      workspace: "",
      showPicker: true,
    });
    // Cluster-scoped resources never show a workspace picker.
    expect(resolveCreateWorkspace(false, "", "team-a")).toEqual({
      workspace: "",
      showPicker: false,
    });
    expect(resolveCreateWorkspace(false, "team-a", "team-b")).toEqual({
      workspace: "",
      showPicker: false,
    });
  });

  it("does not expose destructive raw JSON editing or debug protocol labels in detail/create UI", () => {
    const detailTsx = readFileSync(
      new URL("../src/resources/ResourceDetailPage.tsx", import.meta.url),
      "utf8",
    );
    const workloadCreateTsx = readFileSync(
      new URL("../src/resources/WorkloadCreatePage.tsx", import.meta.url),
      "utf8",
    );
    const resourceCreateTsx = readFileSync(
      new URL("../src/resources/ResourceCreatePage.tsx", import.meta.url),
      "utf8",
    );
    expect(detailTsx).not.toContain("applyManifest");
    expect(detailTsx).not.toContain("drawer.tabEdit");
    expect(detailTsx).not.toContain("API Version");
    expect(detailTsx).not.toContain("Declarative Spec & Status");
    expect(detailTsx).toContain('export type DetailTab = "overview" | "diagnose" | "logs" | "exec";');
    // Read-only JSON inspection remains available via the on-demand sheet drawer.
    expect(detailTsx).toContain("showRawJson");
    expect(detailTsx).toContain("ControlledSheet");
    // Create page headers show target scope rather than raw REST POST paths.
    expect(workloadCreateTsx).not.toContain("POST {endpointPath}");
    expect(resourceCreateTsx).not.toContain("POST {endpointPath}");
  });

  it("validates PVC expansion quantities, StorageClass eligibility, and workspace-member permissions", () => {
    // Quantity parsing (binary + decimal) and invalid rejections
    expect(parseStorageQuantityBytes("100Gi")).toBe(100 * 1024 ** 3);
    expect(parseStorageQuantityBytes("2Ti")).toBe(2 * 1024 ** 4);
    expect(parseStorageQuantityBytes("512Mi")).toBe(512 * 1024 ** 2);
    expect(parseStorageQuantityBytes("10G")).toBe(10 * 1000 ** 3);
    expect(parseStorageQuantityBytes("0Gi")).toBeNull();
    expect(parseStorageQuantityBytes("-50Gi")).toBeNull();
    expect(parseStorageQuantityBytes("100GB")).toBeNull();
    expect(parseStorageQuantityBytes("")).toBeNull();

    // Split + quick-step presets
    expect(splitStorageQuantity("100Gi")).toEqual({ amount: "100", unit: "Gi" });
    expect(splitStorageQuantity("2Ti")).toEqual({ amount: "2", unit: "Ti" });
    expect(stepStorageQuantity("100Gi", { addGiB: 50 })).toEqual({ amount: "150", unit: "Gi" });
    expect(stepStorageQuantity("512Gi", { multiply: 2 })).toEqual({ amount: "1", unit: "Ti" });

    // Strict increase validation (Kubernetes forbids shrinking)
    const ok = validatePvcExpandTarget("100Gi", "250", "Gi", "zh");
    expect(ok.ok).toBe(true);
    if (ok.ok) {
      expect(ok.targetQuantity).toBe("250Gi");
      expect(ok.deltaLabel).toBe("150Gi");
    }
    const equal = validatePvcExpandTarget("100Gi", "100", "Gi", "zh");
    expect(equal.ok).toBe(false);
    const shrink = validatePvcExpandTarget("1Ti", "500", "Gi", "en");
    expect(shrink.ok).toBe(false);
    const decimal = validatePvcExpandTarget("100Gi", "150.5", "Gi", "en");
    expect(decimal.ok).toBe(false);

    // StorageClass allowVolumeExpansion + phase + resize condition checks
    const boundPvc = {
      spec: {
        storageClassName: "ceph-rbd",
        resources: { requests: { storage: "100Gi" } },
      },
      status: {
        phase: "Bound",
        capacity: { storage: "100Gi" },
        conditions: [],
      },
    };
    const expandable = getPvcExpansionState(boundPvc, [
      { name: "ceph-rbd", allowVolumeExpansion: true },
    ]);
    expect(expandable.canExpand).toBe(true);
    expect(expandable.allowVolumeExpansion).toBe(true);

    const fixed = getPvcExpansionState(boundPvc, [
      { name: "ceph-rbd", allowVolumeExpansion: false },
    ]);
    expect(fixed.canExpand).toBe(false);
    expect(fixed.disabledReason?.zh).toContain("allowVolumeExpansion=false");

    const pending = getPvcExpansionState(
      { ...boundPvc, status: { phase: "Pending" } },
      [{ name: "ceph-rbd", allowVolumeExpansion: true }],
    );
    expect(pending.canExpand).toBe(false);

    // Mid-resize PVC uses max(requested, capacity) as baseline and surfaces resize conditions
    const resizing = getPvcExpansionState(
      {
        spec: {
          storageClassName: "ceph-rbd",
          resources: { requests: { storage: "200Gi" } },
        },
        status: {
          phase: "Bound",
          capacity: { storage: "100Gi" },
          conditions: [{ type: "FileSystemResizePending", status: "True" }],
        },
      },
      [{ name: "ceph-rbd", allowVolumeExpansion: true }],
    );
    expect(resizing.effectiveCurrent).toBe("200Gi");
    expect(resizing.isPendingApply).toBe(true);
    expect(resizing.isFileSystemResizePending).toBe(true);
    expect(validatePvcExpandTarget(resizing.effectiveCurrent, "150", "Gi", "en").ok).toBe(false);

    // Permission check: regular workspace member can expand, viewer cannot
    const pvcDef = findResource("persistentvolumeclaims")!;
    expect(canMutateResource(pvcDef, getRoleCapabilities({ role: "workspace-member" } as never), "team-a")).toBe(true);
    expect(canMutateResource(pvcDef, getRoleCapabilities({ role: "workspace-admin" } as never), "team-a")).toBe(true);
    expect(canMutateResource(pvcDef, getRoleCapabilities({ role: "cluster-admin", isClusterAdmin: true } as never), "team-a")).toBe(true);
    expect(canMutateResource(pvcDef, getRoleCapabilities({ role: "workspace-viewer" } as never), "team-a")).toBe(false);
  });

  it("extracts PVC workload consumers, summarizes PVC inventory, and builds clone & handoff helpers", () => {
    const consumers = findPvcWorkloadConsumers("shared-data", {
      devboxes: [
        {
          metadata: { name: "dev-a", namespace: "team-a" },
          spec: {
            volumes: [
              {
                name: "data",
                mountPath: "/workspace/data",
                persistentVolumeClaim: { claimName: "shared-data" },
              },
            ],
          },
          status: { phase: "Running" },
        },
      ],
      traintasks: [
        {
          metadata: { name: "train-1", namespace: "team-a" },
          spec: {
            volumes: [
              {
                name: "ds",
                mountPath: "/data",
                readOnly: true,
                roles: ["worker"],
                persistentVolumeClaim: { claimName: "shared-data" },
              },
            ],
          },
          status: { phase: "Running" },
        },
      ],
      inferencedeployments: [
        {
          metadata: { name: "llm-svc", namespace: "team-a" },
          spec: {
            model: { pvc: { claimName: "shared-data" }, mountPath: "/models" },
          },
          status: { phase: "Ready" },
        },
      ],
      fileservers: [
        {
          metadata: { name: "default", namespace: "team-a" },
          spec: { mounts: [{ name: "shared", claimName: "shared-data", readOnly: false }] },
          status: { phase: "Ready" },
        },
      ],
    });
    expect(consumers.map((c) => `${c.kind}:${c.name}:${c.mountPath}`)).toEqual([
      "DevBox:dev-a:/workspace/data",
      "TrainTask:train-1:/data",
      "InferenceDeployment:llm-svc:/models",
      "FileServer:default:/shared",
    ]);
    expect(consumers[1].readOnly).toBe(true);
    expect(consumers[1].note).toBe("worker");

    // Also detects operator-owned DevBox rootDisk PVC naming convention.
    const rootConsumers = findPvcWorkloadConsumers("dev-a-rootdisk", {
      devboxes: [{ metadata: { name: "dev-a", namespace: "team-a" }, status: { phase: "Running" } }],
    });
    expect(rootConsumers).toHaveLength(1);
    expect(rootConsumers[0].note).toBe("rootDisk");

    // Inventory summary + workspace quota + resizing indicator
    const inv = summarizePvcInventory(
      [
        {
          metadata: { name: "v1" },
          spec: { resources: { requests: { storage: "200Gi" } } },
          status: { phase: "Bound", capacity: { storage: "100Gi" } },
        },
        {
          metadata: { name: "v2" },
          spec: { resources: { requests: { storage: "300Gi" } } },
          status: { phase: "Pending" },
        },
      ],
      { spec: { quota: { maxStorage: "1Ti" } } },
    );
    expect(inv.total).toBe(2);
    expect(inv.bound).toBe(1);
    expect(inv.pending).toBe(1);
    expect(inv.resizing).toBe(1);
    expect(inv.totalLabel).toBe("500Gi");
    expect(inv.quotaMaxLabel).toBe("1Ti");

    expect(formatPvcSizeSummary({ spec: { resources: { requests: { storage: "200Gi" } } }, status: { capacity: { storage: "100Gi" } } })).toBe("100Gi → 200Gi");
    expect(formatPvcAccessMode(["ReadWriteOnce", "ReadWriteMany"], "zh")).toBe("RWO 单机读写 · RWX 多机共享");

    // One-shot workload handoff draft (PVC -> DevBox)
    setPendingWorkloadDraft({
      kindId: "devboxes",
      workspace: "team-a",
      draft: {
        sourceName: "",
        name: "",
        workspace: "team-a",
        volumes: [{ kind: "pvc", name: "shared-data", mountPath: "/workspace/data", subPath: "", readOnly: false }],
      },
    });
    expect(consumePendingWorkloadDraft("traintasks")).toBeUndefined();
    const consumed = consumePendingWorkloadDraft("devboxes");
    expect(consumed?.volumes?.[0]?.name).toBe("shared-data");
    expect(consumePendingWorkloadDraft("devboxes")).toBeUndefined();
  });

  it("parses dufs JSON & WebDAV PROPFIND directory listings and builds safe FileServer URLs/commands", () => {
    // Path traversal segments are stripped safely
    expect(
      buildFileServerUrl("https://files.example/", ["shared-data", "..", "nested dir"], {
        trailingSlash: true,
        query: "json",
      }),
    ).toBe("https://files.example/shared-data/nested%20dir/?json");

    // dufs JSON parser sorts directories before files
    const dufsEntries = parseDufsListing({
      paths: [
        { path_type: "File", name: "train.py", size: 2048, mtime: 1735500000000 },
        { path_type: "Dir", name: "checkpoints", size: null, mtime: 1735500001000 },
        { path_type: "File", name: "README.md", size: 512, mtime: 1735500002000 },
      ],
    });
    expect(dufsEntries.map((e) => `${e.isDir ? "D" : "F"}:${e.name}`)).toEqual([
      "D:checkpoints",
      "F:README.md",
      "F:train.py",
    ]);

    // Also parses fileserver 0.8 native JSON (`{ entries: [{ name, isDir, size, modTime }] }`)
    const fs08Entries = parseDufsListing({
      path: "/",
      entries: [
        { name: "file1", isDir: false, size: 21474836480, modTime: "2026-12-19T08:26:37Z" },
        { name: "testdir", isDir: true, size: 0, modTime: "2026-12-19T08:29:22Z" },
      ],
    });
    expect(fs08Entries.map((e) => `${e.isDir ? "D" : "F"}:${e.name}:${e.size ?? "-"}`)).toEqual([
      "D:testdir:0",
      "F:file1:21474836480",
    ]);

    // WebDAV PROPFIND fallback parser excludes self path and parses collection/size
    const davEntries = parseWebDavPropfind(
      `<?xml version="1.0" encoding="utf-8"?>
      <D:multistatus xmlns:D="DAV:">
        <D:response><D:href>/shared-data/</D:href><D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop></D:propstat></D:response>
        <D:response><D:href>/shared-data/models/</D:href><D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop></D:propstat></D:response>
        <D:response><D:href>/shared-data/weights.bin</D:href><D:propstat><D:prop><D:getcontentlength>4096</D:getcontentlength></D:prop></D:propstat></D:response>
      </D:multistatus>`,
      "/shared-data/",
    );
    expect(davEntries.map((e) => `${e.isDir ? "D" : "F"}:${e.name}:${e.size ?? "-"}`)).toEqual([
      "D:models:-",
      "F:weights.bin:4096",
    ]);

    expect(isTextPreviewable("train.py")).toBe(true);
    expect(isTextPreviewable("Dockerfile")).toBe(true);
    expect(isTextPreviewable("model.safetensors")).toBe(false);

    const sess = {
      namespace: "team-a",
      url: "https://files.example",
      accessToken: "eyJ.test.sig",
      tokenType: "Bearer",
      mounts: [{ name: "shared", claimName: "shared-data", path: "/shared" }],
    };
    expect(resolvePvcMountPath(sess, "shared-data")).toBe("/shared");
    const cmds = buildFileSessionCommands(sess, "shared-data", "team-a", ["shared", "sub"]);
    expect(cmds.targetUrl).toBe("https://files.example/shared/sub/");
    expect(cmds.kubectlFfs).toBe("kubectl ffs ls -n team-a shared-data/sub");
    expect(cmds.curlUpload).toContain("Authorization: Bearer eyJ.test.sig");
    expect(cmds.curlUpload).toContain("https://files.example/shared/sub/local-file.txt");

    // Auth mode token resolution: Kubernetes uses caller Bearer token, External uses STS, Basic uses -u
    expect(
      resolveFileSessionToken({ ...sess, authMode: "Kubernetes" }, "k8s-sa-token"),
    ).toEqual({ token: "k8s-sa-token", tokenSource: "k8s" });
    expect(
      resolveFileSessionToken({ ...sess, authMode: "External" }, "k8s-sa-token"),
    ).toEqual({ token: "eyJ.test.sig", tokenSource: "sts" });
    expect(
      buildFileSessionCommands({ ...sess, authMode: "Basic" }, "shared-data", "team-a", ["shared"]).curlList,
    ).toContain('-u "<username>:<password>"');

    // Dev proxy resolution routes /files/... same-origin on localhost dev, untouched in production
    expect(
      resolveBrowserFileServerUrl("https://files.bz1.local:8443/files/team-a/default/", {
        origin: "http://localhost:5173",
        isDev: true,
      }),
    ).toBe("http://localhost:5173/files/team-a/default/");
    expect(
      resolveBrowserFileServerUrl("https://files.bz1.local:8443/files/team-a/default/", {
        origin: "https://console.bz1.local",
        isDev: false,
      }),
    ).toBe("https://files.bz1.local:8443/files/team-a/default/");
  });
});
