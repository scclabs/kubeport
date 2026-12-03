/**
 * Curated resource catalog.
 *
 * The gateway's `contracts/policy.go` remains the single source of truth for
 * what is exposed. This file only adds presentation metadata (nav grouping,
 * operator module, troubleshooting actions). Shapes the server already knows
 * (namespaced, writable, cluster-scoped) are verified against
 * `/v1/openapi.json?installed=true` at runtime, so a CRD added to the policy
 * table still appears here as a generic Tier-2 resource even before this list
 * is updated.
 */

import type { Capabilities, OpenAPIDocument, Whoami } from "./api";

export interface ResourceMeta {
  plural: string;
  kind: string;
  /** Namespace-scoped (true) or cluster-scoped (false). */
  namespaced: boolean;
  /** Operator module reported by /v1/capabilities.modules. */
  module?: string;
  /** Feature flag reported by /v1/capabilities.features. */
  feature?: string;
  /** Write is restricted to cluster admins even for namespaced resources. */
  adminOnly?: boolean;
  /** Read-only resources (metering records). */
  readOnly?: boolean;
  /** Troubleshooting actions such as diagnose/logs/exec. */
  actions?: Array<"diagnose" | "logs" | "exec">;
  /** Sidebar group. */
  group: NavGroupId;
  /** i18n label key; falls back to kind. */
  labelKey?: string;
  /** Optional short description key. */
  descriptionKey?: string;
}

export type NavGroupId = "workloads" | "data" | "network" | "governance" | "other";

export const CURATED: ResourceMeta[] = [
  { plural: "devboxes", kind: "DevBox", namespaced: true, module: "devbox", feature: "devboxes", group: "workloads", labelKey: "nav.devboxes", actions: ["diagnose", "logs", "exec"] },
  { plural: "traintasks", kind: "TrainTask", namespaced: true, module: "trainjob", feature: "trainTasks", group: "workloads", labelKey: "nav.traintasks", actions: ["diagnose", "logs", "exec"] },
  { plural: "traintaskgroups", kind: "TrainTaskGroup", namespaced: true, module: "trainjob", feature: "trainTaskGroups", group: "workloads", labelKey: "nav.traintaskgroups", actions: ["diagnose", "logs", "exec"] },
  { plural: "benchmarksuites", kind: "BenchmarkSuite", namespaced: true, module: "trainjob", feature: "benchmarks", group: "workloads", labelKey: "nav.benchmarksuites", actions: ["diagnose", "logs", "exec"] },
  { plural: "inferenceservices", kind: "InferenceService", namespaced: true, module: "infersvc", feature: "inferences", group: "workloads", labelKey: "nav.inferenceservices", actions: ["diagnose", "logs", "exec"] },
  { plural: "imagebuilds", kind: "ImageBuild", namespaced: true, module: "imgbuild", feature: "imageBuilds", group: "workloads", labelKey: "nav.imagebuilds", actions: ["diagnose", "logs", "exec"] },
  { plural: "imageprewarms", kind: "ImagePrewarm", namespaced: false, module: "imgbuild", feature: "imageBuilds", adminOnly: true, group: "workloads", labelKey: "nav.imageprewarms" },

  { plural: "persistentvolumeclaims", kind: "PersistentVolumeClaim", namespaced: true, feature: "volumes", group: "data", labelKey: "nav.volumes", actions: ["diagnose"] },
  { plural: "fileservers", kind: "FileServer", namespaced: true, module: "fileserver", feature: "fileSession", adminOnly: true, group: "data" },
  { plural: "clustermodels", kind: "ClusterModel", namespaced: false, module: "modelhub", feature: "models", adminOnly: true, group: "data", labelKey: "nav.clustermodels" },
  { plural: "clustermodelpools", kind: "ClusterModelPool", namespaced: false, module: "modelhub", feature: "models", adminOnly: true, group: "data" },
  { plural: "clusterdatasets", kind: "ClusterDataset", namespaced: false, module: "datadock", feature: "datasets", adminOnly: true, group: "data", labelKey: "nav.clusterdatasets" },
  { plural: "clusterdatasetpools", kind: "ClusterDatasetPool", namespaced: false, module: "datadock", feature: "datasets", adminOnly: true, group: "data" },
  { plural: "devboxcommits", kind: "DevBoxCommit", namespaced: true, module: "devbox", group: "data" },
  { plural: "devboxoperations", kind: "DevBoxOperation", namespaced: true, module: "devbox", group: "data" },

  { plural: "sshroutes", kind: "SSHRoute", namespaced: true, module: "sshgw", feature: "sshRoutes", group: "network", labelKey: "nav.sshroutes" },
  { plural: "sshgateways", kind: "SSHGateway", namespaced: true, module: "sshgw", adminOnly: true, group: "network" },
  { plural: "sshgatewayclasses", kind: "SSHGatewayClass", namespaced: false, module: "sshgw", adminOnly: true, group: "network" },

  { plural: "workspaces", kind: "Workspace", namespaced: false, module: "workspace", feature: "workspaces", adminOnly: true, group: "governance", labelKey: "nav.workspaces" },
  { plural: "resourcepools", kind: "ResourcePool", namespaced: false, module: "workspace", adminOnly: true, group: "governance", labelKey: "nav.resourcepools" },
  { plural: "instancetypes", kind: "InstanceType", namespaced: false, module: "workspace", feature: "instanceTypes", adminOnly: true, group: "governance", labelKey: "nav.instancetypes" },
  { plural: "resourceusages", kind: "ResourceUsage", namespaced: true, module: "metering", feature: "usage", readOnly: true, group: "governance" },
  { plural: "resourcemeters", kind: "ResourceMeter", namespaced: true, module: "metering", feature: "usage", readOnly: true, group: "governance" },

  { plural: "modelroutes", kind: "ModelRoute", namespaced: true, module: "infersvc", feature: "inferences", group: "other" },
  { plural: "lorabindings", kind: "LoRABinding", namespaced: true, module: "infersvc", feature: "inferences", group: "other" },
  { plural: "rolloutchannels", kind: "RolloutChannel", namespaced: true, module: "infersvc", feature: "inferences", group: "other" },
  { plural: "tokenratelimitpolicies", kind: "TokenRateLimitPolicy", namespaced: true, module: "infersvc", feature: "inferences", adminOnly: true, group: "other" },
];

const BY_PLURAL = new Map(CURATED.map((item) => [item.plural, item]));

export function curatedMeta(plural: string): ResourceMeta | undefined {
  return BY_PLURAL.get(plural);
}

export function metaForPlural(plural: string, openapi?: OpenAPIDocument): ResourceMeta | undefined {
  const known = BY_PLURAL.get(plural);
  const fromSchema = openapi ? inferenceFromOpenAPI(plural, openapi) : undefined;
  if (known && fromSchema) {
    return {
      ...known,
      namespaced: fromSchema.namespaced,
      readOnly: known.readOnly ?? fromSchema.readOnly,
      adminOnly: known.adminOnly ?? (!fromSchema.namespaced && !fromSchema.readOnly),
      actions: known.actions ?? fromSchema.actions,
    };
  }
  return known ?? fromSchema;
}

export interface InferredMeta extends ResourceMeta {
  group: NavGroupId;
}

function inferenceFromOpenAPI(plural: string, doc: OpenAPIDocument): InferredMeta | undefined {
  const paths = doc.paths ?? {};
  const namespacedPath = `/v1/namespaces/{namespace}/${plural}`;
  const clusterPath = `/v1/${plural}`;
  const namespaced = Boolean(paths[namespacedPath]);
  const cluster = Boolean(paths[clusterPath]);
  if (!namespaced && !cluster) {
    return undefined;
  }
  const collection = paths[namespaced ? namespacedPath : clusterPath] ?? {};
  const item = paths[`${namespaced ? namespacedPath : clusterPath}/{name}`] ?? {};
  const writes = Boolean(collection.post || item.put || item.patch || item.delete);
  const actions: Array<"diagnose" | "logs" | "exec"> = [];
  if (item.get && paths[`${namespaced ? namespacedPath : clusterPath}/{name}:logs`]) {
    actions.push("logs");
  }
  if (paths[`${namespaced ? namespacedPath : clusterPath}/{name}:diagnose`]) {
    actions.push("diagnose");
  }
  if (paths[`${namespaced ? namespacedPath : clusterPath}/{name}:exec`]) {
    actions.push("exec");
  }
  const kind = collection.get?.tags?.[0] || plural;
  return {
    plural,
    kind,
    namespaced,
    readOnly: !writes,
    adminOnly: !namespaced && writes,
    actions: actions.length ? actions : undefined,
    group: "other",
  };
}

/** Every plural exposed by the filtered OpenAPI document. */
export function pluralsFromOpenAPI(doc: OpenAPIDocument | undefined): string[] {
  if (!doc?.paths) {
    return [];
  }
  const found = new Set<string>();
  const pattern = /^\/v1\/namespaces\/\{namespace\}\/([^/{:]+)$/;
  const clusterPattern = /^\/v1\/([^/{:]+)$/;
  for (const path of Object.keys(doc.paths)) {
    const ns = pattern.exec(path);
    if (ns) {
      found.add(ns[1]);
      continue;
    }
    const cluster = clusterPattern.exec(path);
    if (cluster && !["version", "whoami", "overview", "capabilities", "openapi.json", "instancetypes", "storageclasses"].includes(cluster[1])) {
      found.add(cluster[1]);
    }
  }
  return [...found].sort();
}

export interface NavItem {
  meta: ResourceMeta;
  path: string;
}

/** Resolve the collection path for a resource in the current scope. */
export function collectionPath(meta: ResourceMeta, namespace?: string): string {
  if (meta.namespaced) {
    if (!namespace) {
      return `/v1/${meta.plural}`;
    }
    return `/v1/namespaces/${encodeURIComponent(namespace)}/${meta.plural}`;
  }
  return `/v1/${meta.plural}`;
}

export function itemPath(meta: ResourceMeta, name: string, namespace?: string): string {
  return `${collectionPath(meta, namespace)}/${encodeURIComponent(name)}`;
}

/** Whether the current principal may write the resource. */
export function canWrite(meta: ResourceMeta, whoami: Whoami | undefined, namespace?: string): boolean {
  if (!whoami || meta.readOnly) {
    return false;
  }
  if (!meta.namespaced) {
    return whoami.isClusterAdmin;
  }
  if (meta.adminOnly) {
    return whoami.isClusterAdmin;
  }
  return whoami.isClusterAdmin || Boolean(namespace);
}

export function canDelete(meta: ResourceMeta, whoami: Whoami | undefined, namespace?: string): boolean {
  return canWrite(meta, whoami, namespace);
}

export function moduleVisible(meta: ResourceMeta, caps: Capabilities | undefined): boolean {
  if (!caps) {
    return true;
  }
  if (meta.module && caps.modules[meta.module] === false) {
    return false;
  }
  if (meta.feature && caps.features[meta.feature] === false) {
    return false;
  }
  return true;
}

export interface NavSection {
  id: NavGroupId;
  labelKey: string;
  items: ResourceMeta[];
}

export function buildNav(
  openapi: OpenAPIDocument | undefined,
  caps: Capabilities | undefined,
  whoami: Whoami | undefined,
): NavSection[] {
  const visible = new Map<string, ResourceMeta>();
  for (const plural of pluralsFromOpenAPI(openapi)) {
    const meta = metaForPlural(plural, openapi);
    if (meta) {
      visible.set(plural, meta);
    }
  }
  for (const meta of CURATED) {
    if (!visible.has(meta.plural) && (!meta.module || caps?.modules[meta.module] !== false)) {
      visible.set(meta.plural, meta);
    }
  }

  const sections: NavSection[] = [
    { id: "workloads", labelKey: "nav.workloads", items: [] },
    { id: "data", labelKey: "nav.data", items: [] },
    { id: "network", labelKey: "nav.network", items: [] },
    { id: "governance", labelKey: "nav.governance", items: [] },
    { id: "other", labelKey: "nav.other", items: [] },
  ];
  const byId = new Map(sections.map((section) => [section.id, section]));

  for (const meta of visible.values()) {
    if (!moduleVisible(meta, caps)) {
      continue;
    }
    // Cluster-scoped management is admin-only on the server; hide it entirely
    // from restricted callers rather than rendering guaranteed 403 pages.
    if (!meta.namespaced && !whoami?.isClusterAdmin) {
      continue;
    }
    // Write-only-infrastructure resources that are admin-scoped but namespaced
    // stay visible to tenants read-only (FileServer, SSHGateway).
    const section = byId.get(meta.group);
    section?.items.push(meta);
  }

  for (const section of sections) {
    section.items.sort((a, b) => a.kind.localeCompare(b.kind));
  }
  return sections.filter((section) => section.items.length > 0);
}

/** The workspace/namespace choices available to the caller. */
export function namespaceChoices(whoami: Whoami | undefined, workspaces: Array<{ metadata: { name: string }; status?: Record<string, unknown> }>): string[] {
  const fromWhoami = (whoami?.namespaces ?? []).filter((ns) => ns !== "*");
  if (fromWhoami.length > 0) {
    return [...new Set(fromWhoami)].sort();
  }
  const fromWorkspaces: string[] = [];
  for (const ws of workspaces) {
    const status = ws.status as { namespace?: unknown } | undefined;
    const ns = typeof status?.namespace === "string" ? status.namespace : ws.metadata.name;
    if (ns) {
      fromWorkspaces.push(ns);
    }
  }
  return [...new Set(fromWorkspaces)].sort();
}

export const WORKLOAD_PLURALS = new Set([
  "devboxes",
  "traintasks",
  "traintaskgroups",
  "benchmarksuites",
  "inferenceservices",
  "imagebuilds",
]);

export const MUTABLE_LABELS: Record<string, string> = {
  DevBox: "DevBox",
  TrainTask: "TrainTask",
  TrainTaskGroup: "TrainTaskGroup",
  BenchmarkSuite: "BenchmarkSuite",
  InferenceService: "InferenceService",
  ImageBuild: "ImageBuild",
};
