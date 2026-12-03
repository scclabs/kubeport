import { beforeEach, describe, expect, it } from "bun:test";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import {
  createKind,
  fetchLogs,
  getInventory,
  getWorkspaceCapacity,
  listFull,
  listFleetKind,
  sandboxExecURL,
  workspaceOverview,
} from "../src/api";

interface CapturedCall {
  url: string;
  method: string;
  headers: Record<string, string>;
  body?: string;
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

describe("single-cluster /v1 API routing", () => {
  let calls: CapturedCall[] = [];

  beforeEach(() => {
    calls = [];
    Object.defineProperty(globalThis, "localStorage", {
      value: {
        getItem: () => null,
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
        headers: Object.fromEntries(new Headers(init?.headers).entries()),
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      return new Response(JSON.stringify({ items: [], total: 0 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;
  });

  it("listFleetKind and workspaceOverview use the namespace-scoped passthrough", async () => {
    await listFleetKind("devboxes", { workspace: "team-a", cluster: "ignored" });
    await workspaceOverview("team-a");

    expect(calls).toHaveLength(2);
    expect(calls[0].url).toBe("/v1/namespaces/team-a/devboxes");
    expect(calls[0].headers["X-Kubeport-Cluster"]).toBeUndefined();
    expect(calls[1].url).toBe("/v1/namespaces/team-a/overview");
    expect(calls[1].headers["X-Kubeport-Cluster"]).toBeUndefined();
  });

  it("createKind wraps a flat payload in the CRD manifest kp-apiserver accepts", async () => {
    await createKind("devboxes", { name: "dev-1", image: "ubuntu:22.04" }, "team-a");

    expect(calls).toHaveLength(1);
    expect(calls[0].method).toBe("POST");
    expect(calls[0].url).toBe("/v1/namespaces/team-a/devboxes");
    expect(calls[0].headers["content-type"]).toBe("application/json");
    expect(JSON.parse(calls[0].body ?? "{}")).toEqual({
      apiVersion: "devbox.scclabs.dev/v1alpha1",
      kind: "DevBox",
      metadata: { name: "dev-1", namespace: "team-a" },
      spec: { image: "ubuntu:22.04" },
    });
  });

  it("fetchLogs targets the workload :logs action and sandboxExecURL stays on :exec", async () => {
    await fetchLogs("devboxes", "dev-1", "team-a", { tailLines: 50, container: "main" });

    expect(calls[0].url).toBe("/v1/namespaces/team-a/devboxes/dev-1:logs?tailLines=50&container=main");
    expect(sandboxExecURL("dev-1", "team-a")).toBe(
      "ws://127.0.0.1:8090/v1/namespaces/team-a/devboxes/dev-1:exec",
    );
  });

  it("getInventory and getWorkspaceCapacity read namespace instance types", async () => {
    await getInventory({ workspace: "team-a", resourcePool: "h800" });
    await getWorkspaceCapacity("team-a");

    expect(calls).toHaveLength(2);
    expect(calls[0].url).toBe("/v1/namespaces/team-a/instancetypes");
    expect(calls[1].url).toBe("/v1/namespaces/team-a/instancetypes");
  });

  it("listFull asks for the raw manifest list of instance types", async () => {
    // The flat catalog carries no metadata.name; the console renders manifests,
    // so reads append raw=1 while writes stay on the passthrough.
    await listFull("instancetypes");
    await listFull("devboxes", "team-a");

    expect(calls[0].url).toBe("/v1/instancetypes?raw=1");
    expect(calls[1].url).toBe("/v1/namespaces/team-a/devboxes");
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
