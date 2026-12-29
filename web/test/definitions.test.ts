/**
 * Regression tests for the console's guided-create contract.
 *
 * These pin the manifest a create drawer produces for every kubeport resource,
 * because that manifest is the only thing kp-apiserver sees: a wrong nested key
 * fails at the API server, where nobody is watching a unit test. `bun test`
 * runs this from `make test-web`.
 */
import { describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  CATEGORIES,
  RESOURCES,
  RESOURCE_TAB_GROUPS,
  buildApiPayload,
  buildCheckpointSpec,
  buildManifest,
  initialFormValues,
  stripServerFields,
  validateName,
  type FieldDef,
  type ResourceDef,
} from "../src/resources/definitions";
import { canMutateResource, getRoleCapabilities, isResourceTabVisible } from "../src/rbac";
import { v1CollectionPath } from "../src/api";
import {
  translateActionLabel,
  translateColumnLabel,
  translateDescription,
  translateFieldLabel,
} from "../src/fieldLabels";

const WORKSPACE = "team-a";

/** A value good enough to satisfy a required field of any type. */
function requiredValue(field: FieldDef): string {
  switch (field.type) {
    case "select":
      return (field.options ?? []).find((o) => o) ?? "";
    case "number":
      return "1";
    case "argv":
      return "echo hello";
    case "intcsv":
      return "1,2";
    case "csv":
      return "a,b";
    case "json":
      return "{}";
    case "lookup":
      return "lookup-value";
    default:
      return "value";
  }
}

function valuesFor(def: ResourceDef): Record<string, string | boolean> {
  const values = initialFormValues(def, "cluster-x") as Record<string, string | boolean>;
  for (const field of def.fields) {
    const current = values[field.path];
    if (field.type === "boolean") {
      values[field.path] = false;
      continue;
    }
    if (typeof current === "string" && current.trim() !== "") {
      continue;
    }
    if (field.required) {
      values[field.path] = requiredValue(field);
    }
  }
  return values;
}

function def(id: string): ResourceDef {
  const found = RESOURCES.find((r) => r.id === id);
  if (!found) {
    throw new Error(`unknown resource id: ${id}`);
  }
  return found;
}

function specOf(result: { manifest?: Record<string, unknown>; error?: string }): Record<string, unknown> {
  expect(result.error).toBeUndefined();
  expect(result.manifest).toBeDefined();
  return (result.manifest as { spec: Record<string, unknown> }).spec;
}

describe("validateName", () => {
  it("accepts DNS-1123 labels", () => {
    expect(validateName("my-devbox")).toBeUndefined();
    expect(validateName("a1")).toBeUndefined();
    expect(validateName("stage-2-run")).toBeUndefined();
  });

  it("rejects empty, uppercase, edge dashes, underscores and over-long names", () => {
    expect(validateName("")).toBeDefined();
    expect(validateName("  ")).toBeDefined();
    expect(validateName("MyBox")).toBeDefined();
    expect(validateName("-leading")).toBeDefined();
    expect(validateName("trailing-")).toBeDefined();
    expect(validateName("under_score")).toBeDefined();
    expect(validateName("a".repeat(64))).toBeDefined();
    expect(validateName("a".repeat(63))).toBeUndefined();
  });
});

describe("buildManifest", () => {
  it("rejects an invalid name before it reaches the API server", () => {
    const devboxes = def("devboxes");
    const result = buildManifest(devboxes, "Bad_Name", WORKSPACE, valuesFor(devboxes));
    expect(result.manifest).toBeUndefined();
    expect(result.error).toContain("lowercase");
  });

  it("requires a workspace for a namespaced kind", () => {
    const devboxes = def("devboxes");
    const result = buildManifest(devboxes, "my-box", "", valuesFor(devboxes));
    expect(result.manifest).toBeUndefined();
    expect(result.error).toContain("workspace");
  });

  it("sets metadata.namespace but never injects a spec.workspace field", () => {
    const devboxes = def("devboxes");
    const values = valuesFor(devboxes);
    values.image = "pytorch:24.10";
    values.shmSizePercent = "50";
    const { manifest } = buildManifest(devboxes, "my-box", WORKSPACE, values);
    expect(manifest).toBeDefined();
    const doc = manifest as {
      apiVersion: string;
      kind: string;
      metadata: { name: string; namespace: string };
      spec: Record<string, unknown>;
    };
    // The kubeport CRDs derive the namespace from metadata; a spec.workspace
    // key would be rejected as an unknown field by the API server.
    expect(doc.apiVersion).toBe("devbox.scclabs.dev/v1alpha1");
    expect(doc.kind).toBe("DevBox");
    expect(doc.metadata).toEqual({ name: "my-box", namespace: WORKSPACE });
    expect(doc.spec).not.toHaveProperty("workspace");
    expect(doc.spec.image).toBe("pytorch:24.10");
  });

  it("converts numeric, argv, csv and intcsv fields to their JSON types", () => {
    const boxValues = valuesFor(def("devboxes"));
    boxValues.image = "pytorch:24.10";
    boxValues.shmSizePercent = "50";
    expect(specOf(buildManifest(def("devboxes"), "my-box", WORKSPACE, boxValues)).shmSizePercent).toBe(50);

    const taskValues = valuesFor(def("traintasks"));
    taskValues.image = "pytorch:24.10";
    taskValues.command = "python train.py --epochs 10";
    const taskSpec = specOf(buildManifest(def("traintasks"), "my-job", WORKSPACE, taskValues));
    expect(taskSpec.command).toEqual(["python", "train.py", "--epochs", "10"]);
    expect(taskSpec.workers).toBe(1);

    const wsValues = valuesFor(def("workspaces"));
    wsValues.displayName = "AI Research";
    wsValues.resourcePools = "gpu-h20, cpu-shared";
    expect(specOf(buildManifest(def("workspaces"), "team-x", "", wsValues)).resourcePools).toEqual([
      "gpu-h20",
      "cpu-shared",
    ]);
  });

  it("writes a true boolean and omits a false one that defaults to false", () => {
    const values = valuesFor(def("traintasks"));
    values.image = "pytorch:24.10";
    values.command = "python train.py";
    values.rdma = true;
    values.suspend = false;
    const spec = specOf(buildManifest(def("traintasks"), "my-job", WORKSPACE, values));
    expect(spec.rdma).toBe(true);
    // Not sent, so the CRD default decides — false must not be spelled out.
    expect(spec.suspend).toBeUndefined();
  });

  it("parses JSON fields and reports invalid JSON by its label", () => {
    const values = valuesFor(def("inferenceroutes"));
    values.backends = '[{"deploymentRef":{"name":"svc-a"},"weight":100}]';
    const spec = specOf(buildManifest(def("inferenceroutes"), "route-1", WORKSPACE, values));
    expect(spec.backends).toEqual([{ deploymentRef: { name: "svc-a" }, weight: 100 }]);

    const broken = { ...values, backends: "{not json" };
    const result = buildManifest(def("inferenceroutes"), "route-2", WORKSPACE, broken);
    expect(result.manifest).toBeUndefined();
    expect(result.error).toBe("Backends (JSON) must be valid JSON.");
  });

  it("enforces EgressProxy reserved names and workload/external mutual exclusion", () => {
    const ep = def("egressproxies");
    const base = valuesFor(ep);
    expect(buildManifest(ep, "platform", WORKSPACE, base).error).toContain("reserved");
    expect(buildManifest(ep, "none", WORKSPACE, base).error).toContain("reserved");
    expect(
      buildManifest(ep, "corp", WORKSPACE, {
        ...base,
        external: '{"httpProxy":"http://proxy.corp.internal:3128"}',
      }).error,
    ).toContain("exactly one");
    expect(buildManifest(ep, "corp", WORKSPACE, { ...base, workload: "" }).error).toContain(
      "exactly one",
    );
    const extOnly = buildManifest(ep, "corp", WORKSPACE, {
      ...base,
      workload: "",
      external: '{"httpProxy":"http://proxy.corp.internal:3128"}',
    });
    expect(extOnly.error).toBeUndefined();
    expect((extOnly.manifest as { spec: Record<string, unknown> }).spec.external).toEqual({
      httpProxy: "http://proxy.corp.internal:3128",
    });
  });

  it("reports a missing required field by its label", () => {
    const values = valuesFor(def("traintasks"));
    values.image = "";
    const result = buildManifest(def("traintasks"), "my-job", WORKSPACE, values);
    expect(result.manifest).toBeUndefined();
    expect(result.error).toBe("Image is required.");
  });

  it("uses the chosen workspace, never a hardcoded default", () => {
    const values = valuesFor(def("traintasks"));
    values.image = "pytorch:24.10";
    values.command = "python train.py";
    const { manifest } = buildManifest(def("traintasks"), "job-1", "team-b", values);
    const doc = manifest as { metadata: { namespace: string }; spec: Record<string, unknown> };
    expect(doc.metadata.namespace).toBe("team-b");
    expect(JSON.stringify(manifest)).not.toContain('"team-a"');
    expect(JSON.stringify(manifest)).not.toContain('"demo"');
  });

  it("produces an API-server-shaped manifest for every namespaced resource", () => {
    for (const resource of RESOURCES) {
      if (!resource.namespaced) {
        continue;
      }
      const name =
        resource.singletonName ?? `smoke-${resource.singular}`.replace(/[^a-z0-9-]/g, "");
      const values = valuesFor(resource);
      const { manifest, error } = buildManifest(resource, name, WORKSPACE, values);
      expect(error).toBeUndefined();
      expect(manifest).toBeDefined();
      const doc = manifest as {
        apiVersion: string;
        kind: string;
        metadata: { name: string; namespace?: string };
        spec: Record<string, unknown>;
      };
      expect(doc.apiVersion).toBe(resource.apiVersion);
      expect(doc.kind).toBe(resource.kind);
      expect(doc.metadata.name).toBe(name);
      expect(doc.metadata.namespace).toBe(WORKSPACE);
      expect(doc.spec).toBeDefined();
      for (const field of resource.fields) {
        // A required field the form hides is not sent, and must not be: the
        // predicate keeps it out of the payload as well as off the screen, so
        // what the assertion is about is every required field the operator saw.
        if (!field.required || (field.showWhen && !field.showWhen(values))) {
          continue;
        }
        let node: unknown = doc.spec;
        for (const part of field.path.split(".")) {
          node = (node as Record<string, unknown> | undefined)?.[part];
        }
        expect(node).toBeDefined();
      }
    }
  });
});

describe("create form field labels", () => {
  it("has a Chinese description for every resource", () => {
    const missing = RESOURCES.filter(
      (resource) => translateDescription("zh", resource.id, resource.description) === resource.description,
    ).map((resource) => resource.id);
    expect(missing).toEqual([]);
    expect(translateDescription("en", "devboxes", "x")).toBe("x");
  });

  it("has a Chinese label for every guided-form field", () => {
    const missing: string[] = [];
    for (const resource of RESOURCES) {
      for (const f of resource.fields) {
        if (translateFieldLabel("zh", f.label) === f.label) {
          missing.push(`${resource.id}.${f.path}: ${f.label}`);
        }
      }
    }
    expect(missing).toEqual([]);
  });

  it("keeps the English label in the en locale", () => {
    expect(translateFieldLabel("en", "Resource pool (optional)")).toBe("Resource pool (optional)");
  });

  it("composes optional and CSV suffixes", () => {
    expect(translateFieldLabel("zh", "Queue (optional)")).toBe("队列（可选）");
    expect(translateFieldLabel("zh", "Scopes (CSV)")).toBe("作用范围（逗号分隔）");
  });

  it("has a Chinese label for every table column and lifecycle action", () => {
    const missingCols: string[] = [];
    const missingActs: string[] = [];
    for (const resource of RESOURCES) {
      for (const col of resource.columns) {
        if (translateColumnLabel("zh", col.label) === col.label) {
          missingCols.push(`${resource.id}.${col.label}`);
        }
      }
      for (const act of resource.actions ?? []) {
        if (translateActionLabel("zh", act.label) === act.label) {
          missingActs.push(`${resource.id}.${act.id}: ${act.label}`);
        }
      }
    }
    expect(missingCols).toEqual([]);
    expect(missingActs).toEqual([]);
    expect(translateColumnLabel("en", "Pool / Flavor")).toBe("Pool / Flavor");
    expect(translateActionLabel("en", "Scale")).toBe("Scale");
  });
});

describe("kp-apiserver /v1 payload & paths", () => {
  it("buildApiPayload returns a flat payload without K8s envelope fields", () => {
    const devboxes = def("devboxes");
    const values = valuesFor(devboxes);
    values.image = "nvcr.io/nvidia/pytorch:24.10-py3";
    const { payload, error } = buildApiPayload(devboxes, "my-devbox", WORKSPACE, values);
    expect(error).toBeUndefined();
    expect(payload).toBeDefined();
    expect(payload).not.toHaveProperty("apiVersion");
    expect(payload).not.toHaveProperty("kind");
    expect(payload).not.toHaveProperty("metadata");
    expect(payload).not.toHaveProperty("spec");
    expect(payload).not.toHaveProperty("workspace");
    expect(payload?.name).toBe("my-devbox");
    expect(payload?.image).toBe("nvcr.io/nvidia/pytorch:24.10-py3");
  });

  it("buildApiPayload reports the namespace requirement in the active locale", () => {
    const devboxes = def("devboxes");
    const values = valuesFor(devboxes);
    expect(buildApiPayload(devboxes, "my-devbox", "", values).error).toContain("workspace");
    expect(buildApiPayload(devboxes, "my-devbox", "", values, "zh").error).toContain("工作空间");
  });

  it("v1CollectionPath formats namespace-scoped and cluster-scoped /v1 routes", () => {
    expect(v1CollectionPath("devboxes", "team-a")).toBe("/v1/namespaces/team-a/devboxes");
    expect(v1CollectionPath("devboxes", "team-a", "box-1")).toBe("/v1/namespaces/team-a/devboxes/box-1");
    expect(v1CollectionPath("workspaces")).toBe("/v1/workspaces");
    expect(v1CollectionPath("resourcepools", undefined, "gpu-h20")).toBe("/v1/resourcepools/gpu-h20");
    // Cluster-scoped kinds ignore a workspace and never gain a namespaces segment.
    expect(v1CollectionPath("instancetypes", "team-a")).toBe("/v1/instancetypes");
  });
});

describe("categories, tab groups and RBAC", () => {
  it("groups SSH gateway resources and model routing under the network category", () => {
    expect(CATEGORIES.find((c) => c.id === "network")).toBeDefined();

    const networkGroup = RESOURCE_TAB_GROUPS.find((g) => g.id === "network");
    expect(networkGroup?.category).toBe("network");
    expect(networkGroup?.tabs).toEqual([
      "sshgateways",
      "sshgatewayclasses",
      "sshroutes",
      "sshaccesspolicies",
      "sshreferencegrants",
    ]);

    const gatewayEgressGroup = RESOURCE_TAB_GROUPS.find((g) => g.id === "gateway_egress");
    expect(gatewayEgressGroup?.category).toBe("network");
    expect(gatewayEgressGroup?.tabs).toEqual(["httpaccesspolicies", "egressproxies"]);

    const routingGroup = RESOURCE_TAB_GROUPS.find((g) => g.id === "routing");
    expect(routingGroup?.category).toBe("network");
    expect(routingGroup?.tabs).toEqual(["inferenceroutes"]);

    for (const id of [
      "sshgateways",
      "sshgatewayclasses",
      "sshroutes",
      "httpaccesspolicies",
      "egressproxies",
      "inferenceroutes",
    ]) {
      expect(def(id).category).toBe("network");
    }
  });

  it("ships all 38 whitelisted kubeport kinds in 1:1 parity with contracts/policy.go", () => {
    expect(RESOURCES.length).toBe(38);
    const policyGo = readFileSync(join(import.meta.dir, "..", "..", "contracts", "policy.go"), "utf8");
    const policyResources = [...policyGo.matchAll(/Resource:\s*"([^"]+)"/g)].map((m) => m[1]).sort();
    const consoleResources = RESOURCES.map((r) => r.id).sort();
    expect(consoleResources).toEqual(policyResources);

    for (const id of ["resourceusages", "resourceusagesummaries", "resourcemeters"]) {
      expect(def(id).readOnly).toBe(true);
    }
  });

  it("enforces four-tier workspace RBAC across viewer, runner, workspace-admin, and cluster-admin", () => {
    const adminCaps = getRoleCapabilities({ platformAdmin: true, role: "cluster-admin" });
    const wsAdminCaps = getRoleCapabilities({
      platformAdmin: false,
      role: "workspace-admin",
      workspaces: ["team-a"],
    });
    const userCaps = getRoleCapabilities({
      platformAdmin: false,
      role: "workspace-member",
      workspaces: ["team-a", "team-b"],
    });
    const viewerCaps = getRoleCapabilities({
      platformAdmin: false,
      role: "workspace-viewer",
      workspaces: ["team-a"],
    });

    // Namespaced workloads follow the selected workspace; viewers are strictly read-only.
    expect(canMutateResource(def("devboxes"), userCaps, "team-b")).toBe(true);
    expect(canMutateResource(def("devboxes"), userCaps, "")).toBe(false);
    expect(canMutateResource(def("devboxes"), viewerCaps, "team-a")).toBe(false);
    expect(canMutateResource(def("trashedvolumes"), viewerCaps, "team-a")).toBe(false);
    expect(canMutateResource(def("devboxes"), adminCaps)).toBe(true);

    // Admin-writable namespaced kinds allow workspace-admin, block runner/viewer.
    expect(canMutateResource(def("fileservers"), wsAdminCaps, "team-a")).toBe(true);
    expect(canMutateResource(def("metricstenants"), wsAdminCaps, "team-a")).toBe(true);
    expect(canMutateResource(def("fileservers"), userCaps, "team-a")).toBe(false);
    expect(canMutateResource(def("sshgateways"), wsAdminCaps, "team-a")).toBe(true);
    expect(canMutateResource(def("sshgateways"), userCaps, "team-a")).toBe(false);
    expect(canMutateResource(def("httpaccesspolicies"), wsAdminCaps, "team-a")).toBe(true);
    expect(canMutateResource(def("httpaccesspolicies"), userCaps, "team-a")).toBe(false);
    expect(canMutateResource(def("egressproxies"), wsAdminCaps, "team-a")).toBe(true);
    expect(canMutateResource(def("egressproxies"), userCaps, "team-a")).toBe(false);

    // Cluster-scoped kinds are cluster-admin only (even for workspace-admin).
    expect(canMutateResource(def("resourcepools"), adminCaps)).toBe(true);
    expect(canMutateResource(def("workspacetemplates"), adminCaps)).toBe(true);
    expect(canMutateResource(def("workspacetemplates"), wsAdminCaps, "team-a")).toBe(false);
    expect(canMutateResource(def("resourcepools"), userCaps, "team-a")).toBe(false);
    expect(canMutateResource(def("instancetypes"), userCaps, "team-a")).toBe(false);

    // Read-only metering stays read-only even for a cluster admin.
    expect(canMutateResource(def("resourceusages"), adminCaps, "team-a")).toBe(false);
    expect(canMutateResource(def("resourcemeters"), adminCaps, "team-a")).toBe(false);

    // Sidebar visibility.
    expect(isResourceTabVisible("devboxes", userCaps)).toBe(true);
    expect(isResourceTabVisible("devboxes", viewerCaps)).toBe(true);
    expect(isResourceTabVisible("resourcepools", userCaps)).toBe(false);
    expect(isResourceTabVisible("sshgateways", userCaps)).toBe(false);
    expect(isResourceTabVisible("sshgateways", wsAdminCaps)).toBe(true);
    expect(isResourceTabVisible("httpaccesspolicies", userCaps)).toBe(false);
    expect(isResourceTabVisible("httpaccesspolicies", wsAdminCaps)).toBe(true);
    expect(isResourceTabVisible("egressproxies", userCaps)).toBe(false);
    expect(isResourceTabVisible("egressproxies", wsAdminCaps)).toBe(true);
    expect(isResourceTabVisible("resourcepools", adminCaps)).toBe(true);
  });

  it("strips server-managed status and metadata fields for SSA writes", () => {
    const cleaned = stripServerFields({
      apiVersion: "devbox.scclabs.dev/v1alpha1",
      kind: "DevBox",
      metadata: {
        name: "dev-1",
        namespace: "kp-ws-team-a",
        labels: { app: "devbox" },
        annotations: { custom: "v" },
        managedFields: [{ manager: "kp" }],
        resourceVersion: "42",
        uid: "abc-123",
        generation: 3,
        creationTimestamp: "2026-01-01T00:00:00Z",
        selfLink: "/apis/...",
      },
      spec: { image: "ubuntu:22.04" },
      status: { phase: "Running" },
    });
    expect(cleaned).toEqual({
      apiVersion: "devbox.scclabs.dev/v1alpha1",
      kind: "DevBox",
      metadata: {
        name: "dev-1",
        namespace: "kp-ws-team-a",
        labels: { app: "devbox" },
        annotations: { custom: "v" },
      },
      spec: { image: "ubuntu:22.04" },
    });
  });
});

// TrainTask checkpoint contract. The server owns the default path and the
// console must not send a stale one; `keep` is not a field at all.
describe("TrainTask checkpoint payload", () => {
  it("sends no path when the operator leaves it empty, so the server names it after the job", () => {
    expect(buildCheckpointSpec("shared-vol", "", "1800")).toEqual({
      volume: "shared-vol",
      intervalSeconds: 1800,
    });
    expect(buildCheckpointSpec("shared-vol", "   ", "1800")).toEqual({
      volume: "shared-vol",
      intervalSeconds: 1800,
    });
  });

  it("never sends the old shared default path", () => {
    const spec = buildCheckpointSpec("shared-vol", "", "1800");
    expect(JSON.stringify(spec)).not.toContain("/mnt/shared/checkpoints\"");
  });

  it("passes through an explicit path, trimmed", () => {
    expect(buildCheckpointSpec("shared-vol", "  /mnt/shared/ckpt/llama  ", "600")).toEqual({
      volume: "shared-vol",
      path: "/mnt/shared/ckpt/llama",
      intervalSeconds: 600,
    });
  });

  it("omits keep entirely and drops a non-positive interval", () => {
    const spec = buildCheckpointSpec("shared-vol", "", "0");
    expect(spec).toEqual({ volume: "shared-vol" });
    expect(spec).not.toHaveProperty("keep");
  });

  it("returns nothing without a volume", () => {
    expect(buildCheckpointSpec("  ", "/mnt/shared/x", "1800")).toBeUndefined();
  });
});

describe("formatFlavorAvailability", () => {
  it("renders three-state instance type capacity, spot reclamation hint, fragmentation, and quota ceiling", async () => {
    const { formatFlavorAvailability } = await import("../src/resources/definitions");

    expect(
      formatFlavorAvailability(
        {
          startable: 3,
          state: "available",
          reclaimableStartable: 1,
        },
        undefined,
        1,
        true,
      ),
    ).toEqual({
      tone: "ok",
      badge: "可启动 3",
      disabled: false,
      hint: "含 1 台可通过抢占低优 Spot 任务立即释放",
    });

    expect(
      formatFlavorAvailability(
        {
          startable: 0,
          state: "queue_required",
          freeGPU: 8,
          quotaRemainingGPUs: 16,
        },
        undefined,
        8,
        true,
      ),
    ).toEqual({
      tone: "zero",
      badge: "需排队",
      disabled: false,
      hint: "集群共空闲 8 GPU，但分散在不同节点，无单机连续 8 卡槽位；提交后将在队列等待",
    });

    expect(
      formatFlavorAvailability(
        {
          startable: 0,
          state: "queue_required",
          freeGPU: 8,
          quotaRemainingGPUs: 2,
        },
        undefined,
        4,
        false,
      ),
    ).toEqual({
      tone: "zero",
      badge: "Queue required",
      disabled: false,
      hint: "Workspace has 2 remaining GPUs; will queue",
    });

    expect(
      formatFlavorAvailability(
        {
          startable: 0,
          state: "exceeds_quota",
          quotaCeilingGPUs: 4,
        },
        undefined,
        8,
        true,
      ),
    ).toEqual({
      tone: "muted",
      badge: "超出配额上限",
      disabled: true,
      hint: "单实例需 8 GPU，超出当前工作空间配额上限 (4 GPU)",
    });
  });
});
