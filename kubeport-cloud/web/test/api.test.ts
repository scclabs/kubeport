import { beforeEach, describe, expect, it } from "bun:test";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import {
  createKind,
  fetchLogs,
  getInventory,
  getWorkspaceCapacity,
  listFleetKind,
  sandboxExecURL,
  workspaceOverview,
} from "../src/api";

interface CapturedCall {
  url: string;
  method: string;
  headers: Record<string, string>;
}

function collectSourceFiles(dir: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    const st = statSync(p);
    if (st.isDirectory()) {
      out.push(...collectSourceFiles(p));
    } else if (p.endsWith(".ts") || p.endsWith(".tsx")) {
      out.push(p);
    }
  }
  return out;
}

describe("multi-cluster API routing without global sidebar cluster state", () => {
  let calls: CapturedCall[] = [];

  beforeEach(() => {
    calls = [];
    Object.defineProperty(globalThis, "localStorage", {
      value: {
        getItem: (k: string) => (k === "kp.apiKey" ? "kp_sess_test" : k === "kp.cluster" ? "stale-cluster" : null),
        setItem: () => {},
        removeItem: () => {},
      },
      configurable: true,
    });
    Object.defineProperty(globalThis, "window", {
      value: {
        location: { protocol: "http:", host: "127.0.0.1:8090", hash: "#/", pathname: "/", search: "" },
        dispatchEvent: () => true,
        addEventListener: () => {},
        removeEventListener: () => {},
      },
      configurable: true,
    });
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: init?.method ?? "GET",
        headers: (init?.headers as Record<string, string>) ?? {},
      });
      return new Response(JSON.stringify({ items: [], total: 0 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;
  });

  it("listFleetKind and workspaceOverview omit X-Kubeport-Cluster (ignoring any stale localStorage)", async () => {
    await listFleetKind("devboxes", { workspace: "team-a", cluster: "sh-1" });
    await workspaceOverview("team-a");

    expect(calls).toHaveLength(2);
    expect(calls[0].url).toBe("/api/v1/fleet/devboxes?cluster=sh-1&workspace=team-a");
    expect(calls[0].headers["X-Kubeport-Cluster"]).toBeUndefined();
    expect(calls[0].headers["X-Kubeport-Workspace"]).toBe("team-a");
    expect(calls[1].url).toBe("/api/v1/workspaces/team-a/overview");
    expect(calls[1].headers["X-Kubeport-Cluster"]).toBeUndefined();
  });

  it("createKind, fetchLogs, and sandboxExecURL attach explicit target cluster cleanly", async () => {
    await createKind("clouddisks", { name: "disk-1", sizeGiB: 100 }, "team-a", "sh-1");
    await fetchLogs("devboxes", "dev-1", "team-a", { cluster: "bj-1", tailLines: 50 });

    expect(calls[0].method).toBe("POST");
    expect(calls[0].url).toBe("/v1/workspaces/team-a/clouddisks");
    expect(calls[0].headers["X-Kubeport-Cluster"]).toBe("sh-1");
    expect(calls[0].headers["Idempotency-Key"]).toBeTruthy();
    expect(calls[0].headers["X-Kubeport-Idempotency-Key"]).toBeUndefined();
    expect(calls[1].url).toBe("/api/v1/devboxes/dev-1:logs?workspace=team-a&tailLines=50");
    expect(calls[1].headers["X-Kubeport-Cluster"]).toBe("bj-1");

    expect(sandboxExecURL("sbx-1", "team-a", "sh-1")).toBe(
      "ws://127.0.0.1:8090/api/v1/sandboxclaims/sbx-1:exec?workspace=team-a&cluster=sh-1",
    );
  });

  it("getInventory forwards workspace & resourcePool filters and getWorkspaceCapacity targets /capacity", async () => {
    await getInventory({ workspace: "team-a", resourcePool: "h800", cluster: "sh-1" });
    await getWorkspaceCapacity("team-a", "sh-1");

    expect(calls).toHaveLength(2);
    expect(calls[0].url).toBe("/api/v1/inventory?workspace=team-a&resourcePool=h800&cluster=sh-1");
    expect(calls[0].headers["X-Kubeport-Cluster"]).toBe("sh-1");
    expect(calls[1].url).toBe("/api/v1/workspaces/team-a/capacity?cluster=sh-1");
    expect(calls[1].headers["X-Kubeport-Cluster"]).toBe("sh-1");
  });

  it("contains zero legacy sidebar cluster switcher references in web/src", () => {
    const srcDir = join(import.meta.dir, "..", "src");
    const forbidden = ["storedCluster", "storeCluster", "subscribeCluster", "fleet.activeCluster", "fleet.setActiveCluster"];
    for (const file of collectSourceFiles(srcDir)) {
      const text = readFileSync(file, "utf8");
      for (const token of forbidden) {
        expect(text.includes(token)).toBe(false);
      }
    }
  });
});
