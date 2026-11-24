/**
 * Regression tests for the console's guided-create contract.
 *
 * These pin the manifest a create drawer produces for every KubePort resource,
 * because that manifest is the only thing kp-apiserver sees: a wrong nested key
 * (TrainJobGroup's `trainJob`, say) fails at the API server, where nobody is
 * watching a unit test. `bun test` runs this from `make test-web`.
 */
import { describe, expect, it } from "bun:test";
import {
  CATEGORIES,
  RESOURCES,
  RESOURCE_TAB_GROUPS,
  buildApiPayload,
  buildManifest,
  initialFormValues,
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
    const devboxes = RESOURCES.find((r) => r.id === "devboxes")!;
    const result = buildManifest(devboxes, "Bad_Name", WORKSPACE, valuesFor(devboxes));
    expect(result.manifest).toBeUndefined();
    expect(result.error).toContain("lowercase");
  });

  it("requires a workspace for a namespaced kind", () => {
    const devboxes = RESOURCES.find((r) => r.id === "devboxes")!;
    const result = buildManifest(devboxes, "my-box", "", valuesFor(devboxes));
    expect(result.manifest).toBeUndefined();
    expect(result.error).toContain("workspace");
  });

  it("sets metadata.namespace and spec.workspace from the chosen workspace", () => {
    const devboxes = RESOURCES.find((r) => r.id === "devboxes")!;
    const values = valuesFor(devboxes);
    values.image = "pytorch:24.10";
    values.resourcePool = "gpu-a100";
    values.instanceType = "a100-1";
    const { manifest } = buildManifest(devboxes, "my-box", WORKSPACE, values);
    expect(manifest).toBeDefined();
    const doc = manifest as {
      metadata: { name: string; namespace: string };
      spec: Record<string, unknown>;
    };
    expect(doc.metadata).toEqual({ name: "my-box", namespace: WORKSPACE });
    expect(doc.spec.workspace).toBe(WORKSPACE);
    expect(doc.spec.image).toBe("pytorch:24.10");
  });

  it("converts numeric, argv, csv and intcsv fields to their JSON types", () => {
    const devboxes = RESOURCES.find((r) => r.id === "devboxes")!;
    const values = valuesFor(devboxes);
    values.image = "pytorch:24.10";
    values.resourcePool = "gpu-a100";
    values.instanceType = "a100-1";
    values.systemDiskGiB = "120";
    const { manifest } = buildManifest(devboxes, "my-box", WORKSPACE, values);
    const spec = (manifest as { spec: Record<string, unknown> }).spec;
    expect(spec.systemDiskGiB).toBe(120);
  });

  it("writes a true boolean and omits a false one that defaults to false", () => {
    const devboxes = RESOURCES.find((r) => r.id === "devboxes")!;
    const values = valuesFor(devboxes);
    values.image = "pytorch:24.10";
    values.resourcePool = "gpu-a100";
    values.instanceType = "a100-1";
    values.sshEnabled = true;
    values.startSuspended = false;
    const { manifest } = buildManifest(devboxes, "my-box", WORKSPACE, values);
    const spec = (manifest as { spec: Record<string, unknown> }).spec;
    expect(spec.sshEnabled).toBe(true);
    // Not sent, so the CRD default decides — false must not be spelled out.
    expect(spec.startSuspended).toBeUndefined();
  });

  it("writes an explicit false when the field defaults to true", () => {
    const devboxes = RESOURCES.find((r) => r.id === "devboxes")!;
    const values = valuesFor(devboxes);
    values.image = "pytorch:24.10";
    values.resourcePool = "gpu-a100";
    values.instanceType = "a100-1";
    values.sshEnabled = false;
    const { manifest } = buildManifest(devboxes, "my-box", WORKSPACE, values);
    const spec = (manifest as { spec: Record<string, unknown> }).spec;
    expect(spec.sshEnabled).toBe(false);
  });

  it("reports a missing required field by its label", () => {
    const trainjobs = RESOURCES.find((r) => r.id === "trainjobs")!;
    const values = valuesFor(trainjobs);
    values.image = "";
    const result = buildManifest(trainjobs, "my-job", WORKSPACE, values);
    expect(result.manifest).toBeUndefined();
    expect(result.error).toBe("Image is required.");
  });

  it("builds a TrainJobGroup whose members carry `trainJob`, not `spec`", () => {
    const groups = RESOURCES.find((r) => r.id === "trainjobgroups")!;
    const { manifest } = buildManifest(groups, "sweep-1", WORKSPACE, valuesFor(groups));
    const spec = (manifest as { spec: Record<string, unknown> }).spec;
    const jobs = spec.jobs as Array<Record<string, unknown>>;
    expect(Array.isArray(jobs)).toBe(true);
    expect(jobs).toHaveLength(1);
    expect(jobs[0].name).toBe("stage-1");
    const member = jobs[0].trainJob as Record<string, unknown>;
    expect(member).toBeDefined();
    expect(member).not.toHaveProperty("spec");
    expect(member.workspace).toBe(WORKSPACE);
    expect(member.image).toBe("python:3.11-slim");
    expect(member.command).toEqual(["python3", "-c", "print('stage-1')"]);
  });

  it("uses the chosen workspace, never a hardcoded default, in spec defaults", () => {
    const groups = RESOURCES.find((r) => r.id === "trainjobgroups")!;
    const { manifest } = buildManifest(groups, "sweep-1", "team-b", valuesFor(groups));
    const spec = (manifest as { spec: Record<string, unknown> }).spec;
    const jobs = spec.jobs as Array<{ trainJob: { workspace: string } }>;
    expect(jobs[0].trainJob.workspace).toBe("team-b");
    expect(JSON.stringify(manifest)).not.toContain('"demo"');
  });

  it("produces an API-server-shaped manifest for every namespaced resource", () => {
    for (const def of RESOURCES) {
      if (!def.namespaced) {
        continue;
      }
      const name = `smoke-${def.singular}`.replace(/[^a-z0-9-]/g, "");
      const { manifest, error } = buildManifest(def, name, WORKSPACE, valuesFor(def));
      expect(error).toBeUndefined();
      expect(manifest).toBeDefined();
      const doc = manifest as {
        apiVersion: string;
        kind: string;
        metadata: { name: string; namespace?: string };
        spec: Record<string, unknown>;
      };
      expect(doc.apiVersion).toBe(def.apiVersion);
      expect(doc.kind).toBe(def.kind);
      expect(doc.metadata.name).toBe(name);
      expect(doc.metadata.namespace).toBe(WORKSPACE);
      expect(doc.spec).toBeDefined();
      for (const field of def.fields) {
        if (!field.required) {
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
      (def) => translateDescription("zh", def.id, def.description) === def.description,
    ).map((def) => def.id);
    expect(missing).toEqual([]);
    expect(translateDescription("en", "devboxes", "x")).toBe("x");
  });

  it("has a Chinese label for every guided-form field", () => {
    const missing: string[] = [];
    for (const def of RESOURCES) {
      for (const f of def.fields) {
        if (translateFieldLabel("zh", f.label) === f.label) {
          missing.push(`${def.id}.${f.path}: ${f.label}`);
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
    for (const def of RESOURCES) {
      for (const col of def.columns) {
        if (translateColumnLabel("zh", col.label) === col.label) {
          missingCols.push(`${def.id}.${col.label}`);
        }
      }
      for (const act of def.actions ?? []) {
        if (translateActionLabel("zh", act.label) === act.label) {
          missingActs.push(`${def.id}.${act.id}: ${act.label}`);
        }
      }
    }
    expect(missingCols).toEqual([]);
    expect(missingActs).toEqual([]);
    expect(translateColumnLabel("en", "Pool / Flavor")).toBe("Pool / Flavor");
    expect(translateActionLabel("en", "Scale")).toBe("Scale");
  });
});

describe("kp-apiserver /v1 semantic REST payload & paths", () => {
  it("buildApiPayload returns flat semantic JSON without K8s envelope fields", () => {
    const devboxes = RESOURCES.find((r) => r.id === "devboxes")!;
    const values = valuesFor(devboxes);
    values.image = "nvcr.io/nvidia/pytorch:24.10-py3";
    values.resourcePool = "gpu-h100";
    values.instanceType = "h100-1";
    const { payload, error } = buildApiPayload(devboxes, "my-devbox", WORKSPACE, values);
    expect(error).toBeUndefined();
    expect(payload).toBeDefined();
    expect(payload).not.toHaveProperty("apiVersion");
    expect(payload).not.toHaveProperty("kind");
    expect(payload).not.toHaveProperty("metadata");
    expect(payload).not.toHaveProperty("spec");
    expect(payload?.name).toBe("my-devbox");
    expect(payload?.workspace).toBe(WORKSPACE);
    expect(payload?.image).toBe("nvcr.io/nvidia/pytorch:24.10-py3");
    expect(payload?.resourcePool).toBe("gpu-h100");
    expect(payload?.instanceType).toBe("h100-1");
  });

  it("buildApiPayload includes preemptible on TrainJob when enabled", () => {
    const trainjobs = RESOURCES.find((r) => r.id === "trainjobs")!;
    const values = valuesFor(trainjobs);
    values.image = "pytorch:24.10";
    values.resourcePool = "elastic-h800";
    values.instanceType = "gpu-h800-8x";
    values.preemptible = true;
    const { payload, error } = buildApiPayload(trainjobs, "spot-run", WORKSPACE, values);
    expect(error).toBeUndefined();
    expect(payload?.preemptible).toBe(true);
    expect(translateFieldLabel("zh", "Preemptible (Spot)")).toBe("抢占式运行 (Spot)");
  });

  it("v1CollectionPath formats workspace-scoped and cluster-scoped /v1 routes", () => {
    expect(v1CollectionPath("devboxes", "team-a")).toBe("/v1/workspaces/team-a/devboxes");
    expect(v1CollectionPath("devboxes", "team-a", "box-1")).toBe("/v1/workspaces/team-a/devboxes/box-1");
    expect(v1CollectionPath("workspaces")).toBe("/v1/workspaces");
    expect(v1CollectionPath("resourcepools", undefined, "gpu-h100")).toBe("/v1/resourcepools/gpu-h100");
    expect(v1CollectionPath("networkaccesspolicies", "team-a")).toBe(
      "/v1/workspaces/team-a/networkaccesspolicies",
    );
  });
});

describe("network category, SSH gateway placement, and NetworkAccessPolicy RBAC", () => {
  it("groups SSH gateway resources and networkaccesspolicies under the network category", () => {
    const netCat = CATEGORIES.find((c) => c.id === "network");
    expect(netCat).toBeDefined();

    const gwGroup = RESOURCE_TAB_GROUPS.find((g) => g.id === "gateway");
    expect(gwGroup).toBeDefined();
    expect(gwGroup?.category).toBe("network");
    expect(gwGroup?.tabs).toEqual(["sshgateways", "sshroutes", "sshkeys"]);

    const gwRouteGroup = RESOURCE_TAB_GROUPS.find((g) => g.id === "httpgateway");
    expect(gwRouteGroup).toBeDefined();
    expect(gwRouteGroup?.category).toBe("network");
    expect(gwRouteGroup?.tabs).toEqual(["gatewayroutes", "httpgateways"]);

    for (const id of [
      "sshgateways",
      "sshroutes",
      "sshkeys",
      "httpgateways",
      "gatewayroutes",
      "networkaccesspolicies",
    ]) {
      const def = RESOURCES.find((r) => r.id === id);
      expect(def?.category).toBe("network");
    }
  });

  it("builds GatewayRoute API payloads (Gateway API only) and hides HTTPGateway from regular users", () => {
    const def = RESOURCES.find((r) => r.id === "gatewayroutes")!;
    const values = valuesFor(def);
    values.targetKind = "infer";
    values.targetName = "qwen-serving";
    values.targetPort = "8000";
    values.host = "qwen.apps.example.com";
    values.tlsEnabled = true;
    values.allowedCIDRs = "203.0.113.0/24";

    const { payload, error } = buildApiPayload(def, "qwen-api", WORKSPACE, values);
    expect(error).toBeUndefined();
    expect(payload).toEqual({
      name: "qwen-api",
      workspace: WORKSPACE,
      host: "qwen.apps.example.com",
      path: "/",
      pathType: "Prefix",
      targetKind: "infer",
      targetName: "qwen-serving",
      targetPort: 8000,
      tlsEnabled: true,
      authMode: "none",
      allowedCIDRs: ["203.0.113.0/24"],
    });

    const adminCaps = getRoleCapabilities({ platformAdmin: true });
    const userCaps = getRoleCapabilities({ platformAdmin: false, workspaces: ["team-a"] });
    expect(isResourceTabVisible("httpgateways", adminCaps)).toBe(true);
    expect(isResourceTabVisible("httpgateways", userCaps)).toBe(false);
    expect(isResourceTabVisible("gatewayroutes", userCaps)).toBe(true);
  });

  it("builds NetworkAccessPolicy API payloads with comma and newline CIDRs", () => {
    const def = RESOURCES.find((r) => r.id === "networkaccesspolicies")!;
    const values = valuesFor(def);
    values.mode = "Allowlist";
    values.direction = "Both";
    values.scope = "All";
    values.cidrs = "10.0.0.0/8,\n203.0.113.10";
    values.domains = "pypi.org, *.huggingface.co";
    values.ports = "80, 443";
    values.protocol = "TCP";

    const { payload, error } = buildApiPayload(def, "corp-allow", WORKSPACE, values);
    expect(error).toBeUndefined();
    expect(payload).toEqual({
      name: "corp-allow",
      workspace: WORKSPACE,
      mode: "Allowlist",
      direction: "Both",
      scope: "All",
      cidrs: ["10.0.0.0/8", "203.0.113.10"],
      domains: ["pypi.org", "*.huggingface.co"],
      ports: [80, 443],
      protocol: "TCP",
    });
  });

  it("gates NetworkAccessPolicy mutations to platform admins and workspace admins/owners", () => {
    const netDef = RESOURCES.find((r) => r.id === "networkaccesspolicies")!;
    const adminCaps = getRoleCapabilities({ platformAdmin: true });
    const userCaps = getRoleCapabilities({ platformAdmin: false, workspaces: ["team-a", "team-b"] });
    const roles = { "team-a": "admin", "team-b": "member", "team-c": "owner", "team-d": "viewer" };

    expect(canMutateResource(netDef, adminCaps)).toBe(true);
    expect(canMutateResource(netDef, userCaps, "team-a", roles)).toBe(true);
    expect(canMutateResource(netDef, userCaps, "team-c", roles)).toBe(true);
    expect(canMutateResource(netDef, userCaps, "team-b", roles)).toBe(false);
    expect(canMutateResource(netDef, userCaps, "team-d", roles)).toBe(false);
    expect(canMutateResource(netDef, userCaps, "", roles)).toBe(false);
  });
});
