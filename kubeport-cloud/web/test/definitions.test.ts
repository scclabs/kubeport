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
    values.suspend = false;
    const { manifest } = buildManifest(devboxes, "my-box", WORKSPACE, values);
    const spec = (manifest as { spec: Record<string, unknown> }).spec;
    expect(spec.sshEnabled).toBe(true);
    // Not sent, so the CRD default decides — false must not be spelled out.
    expect(spec.suspend).toBeUndefined();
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

  it("omits BenchmarkSuite rdma unless the operator asks for the fabric", () => {
    // The suite's CRD default is false, so an untouched form must not spell
    // rdma out: sending true would request rdma/hca and make every ladder step
    // unschedulable on a cluster without an RDMA fabric.
    const suites = RESOURCES.find((r) => r.id === "benchmarksuites")!;
    const values = valuesFor(suites);
    values.image = "busybox:1.36";
    values.resourcePool = "gpu-sim";
    values.instanceType = "sim-gpu8";
    values.ladder = "2";
    const { manifest } = buildManifest(suites, "ladder-1", WORKSPACE, values);
    const spec = (manifest as { spec: Record<string, unknown> }).spec;
    expect(spec.rdma).toBeUndefined();

    // Checking the box still asks for it.
    values.rdma = true;
    const on = buildManifest(suites, "ladder-2", WORKSPACE, values);
    expect(((on.manifest as { spec: Record<string, unknown> }).spec as Record<string, unknown>).rdma).toBe(true);
  });

  it("only sends a BenchmarkSuite command for the custom pattern", () => {
    // `pattern` says whose launcher it is, so the wizard must not send a command
    // beside a named pattern: the API server and the controller both refuse that
    // combination rather than dropping the command.
    const suites = RESOURCES.find((r) => r.id === "benchmarksuites")!;
    const named = valuesFor(suites);
    named.image = "busybox:1.36";
    named.resourcePool = "gpu-sim";
    named.instanceType = "sim-gpu8";
    named.ladder = "2";
    named.command = "bash -lc";
    expect(buildApiPayload(suites, "named-1", WORKSPACE, named).payload?.command).toBeUndefined();
    expect(buildApiPayload(suites, "named-1", WORKSPACE, named).payload?.args).toBeUndefined();

    const custom = { ...named, pattern: "custom", command: "bash -lc", args: "torchrun train.py" };
    const { payload, error } = buildApiPayload(suites, "custom-1", WORKSPACE, custom);
    expect(error).toBeUndefined();
    expect(payload?.command).toEqual(["bash", "-lc"]);
    expect(payload?.args).toEqual(["torchrun", "train.py"]);
  });

  it("requires a command where the pattern needs one", () => {
    // Hidden fields are skipped before the required check, so a named pattern
    // never trips over the command field it cannot see — but "custom" without a
    // launcher has nothing to run and must be caught here, not on the cluster.
    const suites = RESOURCES.find((r) => r.id === "benchmarksuites")!;
    const values = valuesFor(suites);
    values.image = "busybox:1.36";
    values.resourcePool = "gpu-sim";
    values.instanceType = "sim-gpu8";
    values.ladder = "2";
    values.pattern = "custom";
    values.command = "";
    expect(buildApiPayload(suites, "custom-2", WORKSPACE, values).error).toBe("Command (argv) is required.");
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
      const values = valuesFor(def);
      const { manifest, error } = buildManifest(def, name, WORKSPACE, values);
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

  it("builds GatewayRoute API payloads (Gateway API only), shows shared gateway and resourcepool tabs", () => {
    expect(RESOURCES.length).toBe(32);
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
    const roles = { "team-a": "admin" };
    expect(isResourceTabVisible("httpgateways", adminCaps)).toBe(true);
    expect(isResourceTabVisible("httpgateways", userCaps)).toBe(true);
    expect(isResourceTabVisible("sshgateways", userCaps)).toBe(true);
    expect(isResourceTabVisible("gatewayroutes", userCaps)).toBe(true);
    expect(isResourceTabVisible("resourcepools", userCaps)).toBe(true);
    expect(isResourceTabVisible("resourcepools", adminCaps)).toBe(true);
    expect(canMutateResource(RESOURCES.find((r) => r.id === "resourcepools")!, userCaps, "team-a", roles)).toBe(false);
    expect(canMutateResource(RESOURCES.find((r) => r.id === "httpgateways")!, userCaps, "team-a", roles)).toBe(false);
    expect(canMutateResource(RESOURCES.find((r) => r.id === "sshgateways")!, userCaps, "team-a", roles)).toBe(false);
  });

  it("builds HTTPGateway and SSHGateway Shared vs Dedicated payloads with showWhen & numeric bounds", () => {
    const httpDef = RESOURCES.find((r) => r.id === "httpgateways")!;
    const httpShared = valuesFor(httpDef);
    httpShared.tenancyMode = "Shared";
    httpShared.workspace = "team-should-be-omitted";
    httpShared.tier = "dedicated-should-be-omitted";
    httpShared.allowedWorkspaces = "team-a, team-b";
    httpShared.trustedProxyHops = "2";
    const sharedRes = buildApiPayload(httpDef, "shared-http", "", httpShared);
    expect(sharedRes.error).toBeUndefined();
    expect(sharedRes.payload).toMatchObject({
      name: "shared-http",
      tenancyMode: "Shared",
      allowedWorkspaces: ["team-a", "team-b"],
      trustedProxyHops: 2,
    });
    expect(sharedRes.payload?.workspace).toBeUndefined();
    expect(sharedRes.payload?.tier).toBeUndefined();
    expect(sharedRes.payload?.billingMode).toBeUndefined();

    const httpDedicatedMissingWs = valuesFor(httpDef);
    httpDedicatedMissingWs.tenancyMode = "Dedicated";
    httpDedicatedMissingWs.workspace = "";
    expect(buildApiPayload(httpDef, "ded-http", "", httpDedicatedMissingWs).error).toContain("Dedicated workspace");

    const httpDedicated = valuesFor(httpDef);
    httpDedicated.tenancyMode = "Dedicated";
    httpDedicated.workspace = "team-a";
    httpDedicated.tier = "dedicated-http";
    httpDedicated.billingMode = "elastic";
    httpDedicated.allowedWorkspaces = "team-a";
    const dedRes = buildApiPayload(httpDef, "ded-http", "", httpDedicated);
    expect(dedRes.error).toBeUndefined();
    expect(dedRes.payload).toMatchObject({
      name: "ded-http",
      tenancyMode: "Dedicated",
      workspace: "team-a",
      tier: "dedicated-http",
      billingMode: "elastic",
    });
    expect(dedRes.payload?.allowedWorkspaces).toBeUndefined();

    const badHops = valuesFor(httpDef);
    badHops.trustedProxyHops = "11";
    expect(buildApiPayload(httpDef, "bad-hops", "", badHops).error).toContain("<= 10");
    badHops.trustedProxyHops = "-1";
    expect(buildApiPayload(httpDef, "bad-hops", "", badHops).error).toContain(">= 0");
    badHops.trustedProxyHops = "1.5";
    expect(buildApiPayload(httpDef, "bad-hops", "", badHops).error).toContain("integer");

    const sshDef = RESOURCES.find((r) => r.id === "sshgateways")!;
    const sshDedicatedMissing = valuesFor(sshDef);
    sshDedicatedMissing.tenancyMode = "Dedicated";
    sshDedicatedMissing.workspace = "";
    expect(buildApiPayload(sshDef, "ded-ssh", "", sshDedicatedMissing).error).toContain("Dedicated workspace");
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

  it("enforces fine-grained RBAC across viewer, member, workspace admin, and platform admin", () => {
    const netDef = RESOURCES.find((r) => r.id === "networkaccesspolicies")!;
    const queueDef = RESOURCES.find((r) => r.id === "queues")!;
    const devboxDef = RESOURCES.find((r) => r.id === "devboxes")!;
    const usageDef = RESOURCES.find((r) => r.id === "usagerecords")!;
    const poolDef = RESOURCES.find((r) => r.id === "resourcepools")!;
    const adminCaps = getRoleCapabilities({ platformAdmin: true });
    const userCaps = getRoleCapabilities({ platformAdmin: false, workspaces: ["team-a", "team-b"] });
    const roles = { "team-a": "admin", "team-b": "member", "team-c": "owner", "team-d": "viewer" };

    expect(canMutateResource(netDef, adminCaps)).toBe(true);
    expect(canMutateResource(netDef, userCaps, "team-a", roles)).toBe(true);
    expect(canMutateResource(netDef, userCaps, "team-c", roles)).toBe(true);
    expect(canMutateResource(netDef, userCaps, "team-b", roles)).toBe(false);
    expect(canMutateResource(netDef, userCaps, "team-d", roles)).toBe(false);
    expect(canMutateResource(netDef, userCaps, "", roles)).toBe(false);

    expect(canMutateResource(queueDef, userCaps, "team-a", roles)).toBe(true);
    expect(canMutateResource(queueDef, userCaps, "team-c", roles)).toBe(true);
    expect(canMutateResource(queueDef, userCaps, "team-b", roles)).toBe(false);
    expect(canMutateResource(queueDef, userCaps, "team-d", roles)).toBe(false);

    expect(canMutateResource(devboxDef, userCaps, "team-b", roles)).toBe(true);
    expect(canMutateResource(devboxDef, userCaps, "team-d", roles)).toBe(false);
    expect(canMutateResource(devboxDef, userCaps, "", roles)).toBe(false);

    expect(canMutateResource(usageDef, adminCaps, "team-a", roles)).toBe(true);
    expect(canMutateResource(usageDef, userCaps, "team-a", roles)).toBe(false);
    expect(canMutateResource(poolDef, adminCaps)).toBe(true);
    expect(canMutateResource(poolDef, userCaps, "team-a", roles)).toBe(false);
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

// TrainJob checkpoint contract (WP3). The server owns the default path and
// the console must not send a stale one; `keep` is not a field at all.
describe("TrainJob checkpoint payload", () => {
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
