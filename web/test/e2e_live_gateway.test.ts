/**
 * Full-stack Frontend <-> Go `kp-apiserver` E2E test.
 *
 * When `KP_E2E_GATEWAY_URL` is set (spawned by `go test ./test/e2e/...`), this
 * suite drives the real console TypeScript client (`web/src/api.ts`, `auth.ts`,
 * `definitions.ts`, `router.ts`) over real HTTP against the compiled
 * `bin/kp-apiserver` binary. When `KP_E2E_GATEWAY_URL` is unset during unit-only
 * `bun test`, it exits cleanly.
 */
import { describe, expect, it } from "bun:test";
import {
  applyManifest,
  authMethods,
  createImageRobot,
  createKind,
  deleteImageRobot,
  deleteKind,
  diagnoseKind,
  execWorkload,
  fetchLogs,
  fetchOpenAPISpec,
  getClusterCapabilities,
  getInventory,
  getOverview,
  listFleetKind,
  listImageRobots,
  listPublicImages,
  listStorageClasses,
  mintSTSToken,
  openVolumeFileSession,
  patchKindMerge,
  serverVersion,
  storeKey,
  usageTotals,
  verifyToken,
  whoami,
} from "../src/api";
import { buildManifest, initialFormValues, RESOURCE_BY_ID } from "../src/resources/definitions";
import { href, parseRoute } from "../src/router";

const gatewayURL = process.env.KP_E2E_GATEWAY_URL ?? "";
const memberToken = process.env.KP_E2E_MEMBER_TOKEN ?? "";
const adminToken = process.env.KP_E2E_ADMIN_TOKEN ?? "";

function installLiveFetchBridge(baseOrigin: string) {
  const realFetch = globalThis.fetch;
  const memStorage = new Map<string, string>();
  const sessionMem = new Map<string, string>();
  const makeStore = (m: Map<string, string>): Storage => ({
    get length() {
      return m.size;
    },
    clear: () => m.clear(),
    getItem: (k: string) => m.get(k) ?? null,
    key: (i: number) => Array.from(m.keys())[i] ?? null,
    removeItem: (k: string) => {
      m.delete(k);
    },
    setItem: (k: string, v: string) => {
      m.set(k, String(v));
    },
  });

  Object.defineProperty(globalThis, "localStorage", {
    value: makeStore(memStorage),
    configurable: true,
    writable: true,
  });
  Object.defineProperty(globalThis, "sessionStorage", {
    value: makeStore(sessionMem),
    configurable: true,
    writable: true,
  });
  const parsed = new URL(baseOrigin);
  Object.defineProperty(globalThis, "window", {
    value: {
      location: {
        origin: parsed.origin,
        protocol: parsed.protocol,
        host: parsed.host,
        hostname: parsed.hostname,
        pathname: "/",
        hash: "#/",
        search: "",
      },
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => true,
    },
    configurable: true,
    writable: true,
  });

  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const raw = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const url = raw.startsWith("/") ? `${baseOrigin}${raw}` : raw;
    return realFetch(url, init);
  }) as typeof fetch;
}

describe("full-stack TypeScript console client <-> kp-apiserver E2E", () => {
  if (!gatewayURL) {
    it("skips live gateway bridge during standalone unit test run", () => {
      expect(parseRoute("#/docs?workspace=team-a")).toEqual({ view: "docs", workspace: "team-a" });
      expect(href({ view: "docs", workspace: "team-a" })).toBe("#/docs?workspace=team-a");
    });
    return;
  }

  it("drives end-to-end auth, OpenAPI 3.1, catalogs, CRD CRUD/SSA, metering, Harbor, STS, and troubleshooting", async () => {
    installLiveFetchBridge(gatewayURL);

    // 1. Public version, auth config, and OpenAPI 3.1 schema explorer fetch.
    const ver = await serverVersion();
    expect(ver.version).toContain("e2e");
    const methods = await authMethods();
    expect(methods.anonymous).toBe(false);

    const openApiFull = await fetchOpenAPISpec(false);
    expect(openApiFull.openapi).toBe("3.1.0");

    // 2. Verify and activate member token via real /v1/whoami.
    const verified = await verifyToken(memberToken);
    expect(verified.role).toBe("workspace-member");
    expect(verified.workspaces).toContain("team-a");
    storeKey(memberToken);

    const me = await whoami();
    expect(me.user).toBe("member-alice");

    const openApiInstalled = await fetchOpenAPISpec(true);
    expect(openApiInstalled.openapi).toBe("3.1.0");

    // 3. Capabilities, Overview, sanitized StorageClasses, and InstanceType slot inventory.
    const caps = await getClusterCapabilities();
    expect(caps.modules.devbox).toBe(true);
    expect(caps.features.images).toBe(true);

    const ov = await getOverview("team-a");
    expect(ov.cluster.ready).toBe(true);

    const scs = await listStorageClasses("team-a");
    expect(scs.some((s) => s.name === "block-nvme" && s.isDefault)).toBe(true);
    expect(JSON.stringify(scs)).not.toContain("top-secret-ceph-id");

    const inv = await getInventory({ workspace: "team-a" });
    const gpuFlavor = inv.instanceTypes?.find((it) => it.flavor === "gpu-5090-1x");
    expect(gpuFlavor?.startable).toBe(6);

    // 4. Guided manifest creation -> createKind -> patchKindMerge -> applyManifest -> diagnose -> deleteKind.
    const devboxDef = RESOURCE_BY_ID.devboxes;
    const formVals = initialFormValues(devboxDef);
    formVals.image = "nvcr.io/nvidia/pytorch:25.08-py3";
    formVals.displayName = "FullStack E2E Box";
    const built = buildManifest(devboxDef, "ts-e2e-box", "team-a", formVals);
    expect(built.error).toBeUndefined();

    const created = await createKind("devboxes", built.manifest!, "team-a");
    expect((created.metadata as Record<string, unknown>)?.name).toBe("ts-e2e-box");

    const patched = await patchKindMerge("devboxes", "ts-e2e-box", { spec: { desiredState: "Stopped" } }, "team-a");
    expect((patched.spec as Record<string, unknown>)?.desiredState).toBe("Stopped");

    const applied = await applyManifest(
      {
        apiVersion: devboxDef.apiVersion,
        kind: devboxDef.kind,
        metadata: { name: "ts-e2e-box", namespace: "team-a" },
        spec: { image: "nvcr.io/nvidia/pytorch:25.08-py3", desiredState: "Running" },
      },
      "team-a",
    );
    expect(applied.action).toBe("configured");

    const listed = await listFleetKind("devboxes", { workspace: "team-a" });
    expect(listed.items.some((i) => (i.object.metadata as Record<string, unknown>)?.name === "ts-e2e-box")).toBe(true);

    // 5. Troubleshooting (:diagnose, :logs, :exec) & PVC :diagnose & FileServer STS session.
    const diag = await diagnoseKind("traintasks", "sft-run", "team-a");
    expect(diag.kind).toBe("TrainTask");
    expect(diag.pods?.[0]?.nodeName ?? "").toBe(""); // redacted for non-admin

    const pvcDiag = await diagnoseKind("persistentvolumeclaims", "shared-data", "team-a");
    expect(pvcDiag.kind).toBe("PersistentVolumeClaim");

    const logs = await fetchLogs("traintasks", "sft-run", "team-a", { rank: 0, tailLines: 5 });
    expect(logs.text).toContain("step=100");

    const execRes = await execWorkload("traintasks", "sft-run", ["nvidia-smi", "-L"], "team-a", { rank: 0 });
    expect(execRes.exitCode).toBe(0);
    expect(execRes.stdout).toContain("exec-ok");

    const fsSess = await openVolumeFileSession("team-a", "files:rw", 600);
    expect(fsSess.accessToken.split(".")).toHaveLength(3);

    // 6. Native CRD client-side metering aggregation (ResourceUsageSummary) & STS minting & Harbor robot lifecycle.
    const usage = await usageTotals("team-a", undefined, undefined, "workload");
    expect(usage.totals.some((t) => t.metric === "gpu-hours")).toBe(true);

    const sts = await mintSTSToken("team-a", { audience: "ssh-gateway", scope: "ssh:connect", ttlSeconds: 300 });
    expect(sts.accessToken.split(".")).toHaveLength(3);

    const pubImgs = await listPublicImages({ framework: "pytorch" });
    expect(pubImgs.items.length).toBeGreaterThan(0);

    const robot = await createImageRobot("team-a", { name: "ts-cli", access: "write", durationDays: 7 });
    expect(robot.secret).toContain("harbor_robot_secret_");
    const robotsAfterCreate = await listImageRobots("team-a");
    expect(robotsAfterCreate.items.some((r) => r.id === robot.id)).toBe(true);
    await deleteImageRobot("team-a", robot.id);

    // 7. Clean up created DevBox and verify cluster-admin sees unredacted nodeName.
    const del = await deleteKind("devboxes", "ts-e2e-box", "team-a");
    expect(del.deleted).toBe(true);

    if (adminToken) {
      storeKey(adminToken);
      const adminDiag = await diagnoseKind("traintasks", "sft-run", "team-a");
      expect(adminDiag.pods?.[0]?.nodeName).toBe("gpu-worker-01");
    }
  });
});
