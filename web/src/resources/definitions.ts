/**
 * Declarative schema definitions for all 36 whitelisted resources in
 * `contracts/policy.go` (35 `*.scclabs.dev` CRDs + core `PersistentVolumeClaim`).
 *
 * One typed table drives the sidebar, list columns, guided create forms,
 * and troubleshooting capabilities (`:logs`, `:exec`, `:diagnose`), keeping
 * the console 1:1 aligned with the pinned operator CRD contracts.
 */

export type ResourceCategory =
  | "compute"
  | "assets"
  | "network"
  | "resources"
  | "management";

export const CATEGORIES: Array<{
  id: ResourceCategory;
  label: string;
  subtitle: string;
  beta?: boolean;
}> = [
  { id: "compute", label: "Workloads", subtitle: "devboxes, training jobs, online serving" },
  { id: "assets", label: "Assets", subtitle: "images, models, datasets, volumes, recycle bin" },
  { id: "network", label: "Network", subtitle: "ssh gateways, http access policies, egress proxies" },
  { id: "resources", label: "Resources", subtitle: "resource pools and instance types" },
  { id: "management", label: "Management", subtitle: "workspaces, namespace policies, metering" },
];

export interface ResourceTabGroup {
  id: string;
  category: ResourceCategory;
  visualId: string;
  defaultTab: string;
  tabs: string[];
}

export const RESOURCE_TAB_GROUPS: ResourceTabGroup[] = [
  {
    id: "devbox_suite",
    category: "compute",
    visualId: "devboxes",
    defaultTab: "devboxes",
    tabs: ["devboxes", "devboxcommits", "devboxoperations", "devboxtemplates"],
  },
  {
    id: "training",
    category: "compute",
    visualId: "traintasks",
    defaultTab: "traintasks",
    tabs: ["traintasks"],
  },
  {
    id: "serving",
    category: "compute",
    visualId: "inferencedeployments",
    defaultTab: "inferencedeployments",
    tabs: ["inferencedeployments"],
  },
  {
    id: "builds",
    category: "assets",
    visualId: "imagebuilds",
    defaultTab: "imagebuilds",
    tabs: ["imagebuilds", "imageprewarms"],
  },
  {
    id: "models_data",
    category: "assets",
    visualId: "clustermodels",
    defaultTab: "clustermodels",
    tabs: [
      "clustermodels",
      "clustermodelpools",
      "models",
      "modelsyncjobs",
      "modelwarmups",
      "clusterdatasets",
      "clusterdatasetpools",
      "datasets",
    ],
  },
  {
    id: "storage",
    category: "assets",
    visualId: "persistentvolumeclaims",
    defaultTab: "persistentvolumeclaims",
    tabs: ["persistentvolumeclaims", "trashedvolumes", "fileservers"],
  },
  {
    id: "resources",
    category: "resources",
    visualId: "resourcepools",
    defaultTab: "resourcepools",
    tabs: ["resourcepools", "instancetypes"],
  },
  {
    id: "network",
    category: "network",
    visualId: "sshgateways",
    defaultTab: "sshgateways",
    tabs: ["sshgateways", "sshgatewayclasses", "sshroutes", "sshaccesspolicies", "sshreferencegrants"],
  },
  {
    id: "gateway_egress",
    category: "network",
    visualId: "httpaccesspolicies",
    defaultTab: "httpaccesspolicies",
    tabs: ["httpaccesspolicies", "egressproxies"],
  },
  {
    id: "management",
    category: "management",
    visualId: "workspaces",
    defaultTab: "workspaces",
    tabs: [
      "workspaces",
      "workspacetemplates",
      "metricstenants",
      "metricsviews",
      "tenantalertrules",
      "resourceusages",
      "resourceusagesummaries",
      "resourcemeters",
    ],
  },
];

export function findTabGroupForResource(resourceId: string): ResourceTabGroup | undefined {
  return RESOURCE_TAB_GROUPS.find((g) => g.tabs.includes(resourceId));
}

export type LookupSource =
  | "workspaces"
  | "resourcepools"
  | "instancetypes"
  | "clustermodelpools"
  | "clusterdatasetpools"
  | "sshgatewayclasses"
  | "storageclasses"
  | "devboxtemplates";

export type FieldType =
  | "text"
  | "number"
  | "boolean"
  | "select"
  | "csv"
  | "intcsv"
  | "argv"
  | "textarea"
  | "json"
  | "lookup";

export interface FieldDef {
  path: string;
  label: string;
  type: FieldType;
  required?: boolean;
  placeholder?: string;
  help?: string;
  options?: string[];
  defaultValue?: string | boolean | number;
  min?: number;
  max?: number;
  integer?: boolean;
  lookup?: LookupSource;
  /** Only show the field when the current form values satisfy this predicate. */
  showWhen?: (values: Record<string, string | boolean>) => boolean;
}

export type ActionModalKind = "scale" | "rollout" | "resize" | "commitImage";

export interface ActionDef {
  id: string;
  label: string;
  verb: string;
  modal?: ActionModalKind;
  tone?: "primary" | "danger";
  show?: (obj: Record<string, unknown>) => boolean;
}

export interface ColumnDef {
  label: string;
  mono?: boolean;
  value: (obj: Record<string, unknown>) => string;
}

export interface ResourceDef {
  id: string;
  kind: string;
  singular: string;
  apiVersion: string;
  label: string;
  category: ResourceCategory;
  namespaced: boolean;
  /** The gateway refuses writes (metering records). */
  readOnly?: boolean;
  /** Only a cluster admin (or workspace admin for namespaced kinds) may write. */
  adminOnly?: boolean;
  /** Whether `GET …/{name}:logs` is supported by the gateway. */
  hasLogs?: boolean;
  /** Whether `POST …/{name}:exec` is supported by the gateway. */
  hasExec?: boolean;
  /** Whether `GET …/{name}:diagnose` is supported by the gateway. */
  hasDiagnose?: boolean;
  /** Optional fixed metadata.name required by per-namespace singleton CRDs (e.g. "default"). */
  singletonName?: string;
  /** True when the CRD enforces immutable spec (`self == oldSelf`), so SSA spec edits are rejected. */
  immutableSpec?: boolean;
  /** Optional stricter maximum metadata.name length enforced by CRD CEL rules (defaults to 63). */
  maxNameLength?: number;
  /** Optional forbidden metadata.name suffix enforced by CRD CEL rules (e.g. "-build"). */
  forbidNameSuffix?: string;
  /** True when the CRD allows DNS-1123 subdomain dots in metadata.name (up to 253 chars). */
  allowDotsInName?: boolean;
  /** Legacy compatibility flag. */
  hasSandboxDebug?: boolean;
  description: string;
  columns: ColumnDef[];
  fields: FieldDef[];
  actions?: ActionDef[];
  /** Optional extra defaults merged into `spec` when building from form/template. */
  extraSpecDefaults?: (workspace: string) => Record<string, unknown>;
}

export function getPath(obj: unknown, path: string): unknown {
  let cur: unknown = obj;
  for (const part of path.split(".")) {
    if (cur == null || typeof cur !== "object") {
      return undefined;
    }
    cur = (cur as Record<string, unknown>)[part];
  }
  return cur;
}

export function setPath(target: Record<string, unknown>, path: string, value: unknown): void {
  const parts = path.split(".");
  let cur: Record<string, unknown> = target;
  for (let i = 0; i < parts.length - 1; i++) {
    const key = parts[i] as string;
    const next = cur[key];
    if (!next || typeof next !== "object" || Array.isArray(next)) {
      cur[key] = {};
    }
    cur = cur[key] as Record<string, unknown>;
  }
  cur[parts[parts.length - 1] as string] = value;
}

function str(obj: unknown, path: string): string {
  const v = getPath(obj, path);
  if (v === undefined || v === null || v === "") {
    return "—";
  }
  if (Array.isArray(v)) {
    if (v.length === 0) return "—";
    return v
      .map((item) => {
        if (item && typeof item === "object") {
          const rec = item as Record<string, unknown>;
          if (rec.kind && rec.namespace && !rec.name) {
            return `${String(rec.kind)} (${String(rec.namespace)})`;
          }
          if (rec.kind && rec.name) {
            return `${String(rec.kind)}/${String(rec.name)}`;
          }
          return String(rec.name ?? rec.version ?? rec.type ?? rec.address ?? JSON.stringify(rec));
        }
        return String(item);
      })
      .join(", ");
  }
  if (typeof v === "object") {
    return JSON.stringify(v);
  }
  return String(v);
}

function firstStr(obj: unknown, ...paths: string[]): string {
  for (const p of paths) {
    const s = str(obj, p);
    if (s !== "—") return s;
  }
  return "—";
}

function boolVal(obj: unknown, path: string): boolean {
  return getPath(obj, path) === true;
}

function countArr(obj: unknown, path: string): string {
  const v = getPath(obj, path);
  return Array.isArray(v) ? String(v.length) : "0";
}

function formatRolesSummary(obj: unknown): string {
  const raw = getPath(obj, "spec.roles") ?? getPath(obj, "status.roles");
  if (!Array.isArray(raw) || raw.length === 0) return "—";
  const parts = raw
    .filter((r): r is Record<string, unknown> => Boolean(r && typeof r === "object"))
    .map((r) => {
      const rName = String(r.name ?? "role");
      const rep = Number(r.replicas ?? r.desiredReplicas ?? 1);
      const gs = Number(r.groupSize ?? 1);
      const gsTag = Number.isFinite(gs) && gs > 1 ? `×${gs}n` : "";
      return `${rName}×${Number.isFinite(rep) ? rep : 1}${gsTag}`;
    });
  return parts.length > 0 ? parts.join(", ") : "—";
}

function sumRoleReplicas(obj: unknown): string {
  const raw = getPath(obj, "spec.roles");
  if (!Array.isArray(raw) || raw.length === 0) return "—";
  let sum = 0;
  for (const r of raw) {
    if (!r || typeof r !== "object") continue;
    const rep = Number((r as Record<string, unknown>).replicas ?? 1);
    if (Number.isFinite(rep) && rep >= 0) sum += rep;
  }
  return String(sum);
}

function extractRoleFlavor(obj: Record<string, unknown>): string {
  const readLabel = (container: unknown): string | undefined => {
    if (!container || typeof container !== "object") return undefined;
    const v = (container as Record<string, unknown>)["workspace.scclabs.dev/instance-type"];
    return typeof v === "string" && v.trim() ? v.trim() : undefined;
  };
  const roles = getPath(obj, "spec.roles");
  if (Array.isArray(roles)) {
    const flavors = Array.from(
      new Set(
        roles
          .map((r) => (r && typeof r === "object" ? readLabel((r as Record<string, unknown>).podLabels) : undefined))
          .filter((v): v is string => Boolean(v)),
      ),
    );
    if (flavors.length > 0) return flavors.join(", ");
  }
  const topPod = readLabel(getPath(obj, "spec.podLabels"));
  if (topPod) return topPod;
  const metaLabel = metaOf(obj).labels?.["workspace.scclabs.dev/instance-type"];
  if (metaLabel) return metaLabel;
  return firstStr(obj, "spec.instanceTypeRef", "status.roles.0.gpuType");
}

function extractInferenceEndpoint(obj: unknown): string {
  const epp = str(obj, "status.eppServiceEndpoint");
  if (epp !== "—") return epp;
  const eps = getPath(obj, "status.endpoints");
  if (Array.isArray(eps) && eps.length > 0) {
    const first = eps[0] as Record<string, unknown> | undefined;
    if (first && typeof first.url === "string" && first.url.trim()) {
      return first.url.trim();
    }
  }
  return firstStr(obj, "status.httpRouteName", "status.inferencePoolName");
}

export function metaOf(obj: Record<string, unknown>): {
  name: string;
  namespace?: string;
  creationTimestamp?: string;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
} {
  const m = (obj.metadata ?? {}) as {
    name?: string;
    namespace?: string;
    creationTimestamp?: string;
    labels?: Record<string, string>;
    annotations?: Record<string, string>;
  };
  return {
    name: m.name ?? "",
    namespace: m.namespace,
    creationTimestamp: m.creationTimestamp,
    ...(m.labels ? { labels: m.labels } : {}),
    ...(m.annotations ? { annotations: m.annotations } : {}),
  };
}

/** Strip status and server-managed metadata fields before Server-Side Apply. */
export function stripServerFields(obj: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = { ...obj };
  delete out.status;
  if (out.metadata && typeof out.metadata === "object" && !Array.isArray(out.metadata)) {
    const m = { ...(out.metadata as Record<string, unknown>) };
    delete m.managedFields;
    delete m.resourceVersion;
    delete m.uid;
    delete m.generation;
    delete m.creationTimestamp;
    delete m.selfLink;
    out.metadata = m;
  }
  return out;
}

export function phaseOf(obj: Record<string, unknown>): string {
  const st = (obj.status ?? {}) as {
    phase?: string;
    state?: string;
    availabilityState?: string;
    ready?: boolean;
    conditions?: Array<{ type?: string; status?: string }>;
    parents?: Array<{ conditions?: Array<{ type?: string; status?: string }> }>;
  };
  if (st.phase) {
    return String(st.phase);
  }
  if (st.state) {
    return String(st.state);
  }
  if (st.availabilityState) {
    return String(st.availabilityState);
  }
  if (typeof st.ready === "boolean") {
    return st.ready ? "Ready" : "Pending";
  }
  const pickConditionPhase = (conds: Array<{ type?: string; status?: string }>): string => {
    const readyCond =
      conds.find((c) => c.type === "Ready") ??
      conds.find((c) => c.type === "Accepted") ??
      conds.find((c) => c.type === "ResolvedRefs") ??
      conds.find((c) => c.type === "Available");
    if (readyCond?.status === "True") return "Ready";
    if (readyCond?.status === "False") return "Degraded";
    return "";
  };
  if (Array.isArray(st.conditions)) {
    const condPhase = pickConditionPhase(st.conditions);
    if (condPhase) return condPhase;
  }
  if (Array.isArray(st.parents)) {
    const parentConds = st.parents.flatMap((p) => (Array.isArray(p?.conditions) ? p.conditions : []));
    const parentPhase = pickConditionPhase(parentConds);
    if (parentPhase) return parentPhase;
  }
  return "";
}

/**
 * Extracts normalized GPU & node capacity metrics from a `ResourcePool` CRD.
 * Aligns with `workspace.scclabs.dev/v1alpha1` `ResourcePool.status` fields
 * (`totalGPU`, `freeGPU`, `allocatedGPU`, `schedulableGPU`, `schedulableNodes`,
 * `totalNodes`, `healthyNodes`, `hotSpareGPU`, `unhealthyNodes`, `nodeSlots`).
 */
export function poolMetrics(obj: unknown): {
  totalGPU: number;
  freeGPU: number;
  allocatedGPU: number;
  totalNodes: number;
  hotSpareGPU: number;
  reclaimableSpotGPU: number;
  unhealthyNodes: number;
} {
  const toNum = (v: unknown): number => {
    if (typeof v === "number" && Number.isFinite(v)) return v;
    if (typeof v === "string" && v.trim() !== "") {
      const n = Number(v);
      return Number.isFinite(n) ? n : 0;
    }
    return 0;
  };

  const slots = getPath(obj, "status.nodeSlots");
  const schedNodes = toNum(
    getPath(obj, "status.schedulableNodes") ??
      getPath(obj, "status.totalNodes") ??
      getPath(obj, "status.healthyNodes"),
  );

  let slotFreeGPU = 0;
  if (Array.isArray(slots) && slots.length > 0) {
    for (const raw of slots) {
      if (!raw || typeof raw !== "object") continue;
      const s = raw as Record<string, unknown>;
      slotFreeGPU += toNum(s.freeGPU);
    }
  }

  const rawTotal = getPath(obj, "status.totalGPU");
  const rawFree = getPath(obj, "status.freeGPU");
  const rawAlloc = getPath(obj, "status.allocatedGPU");
  const hotSpareGPU = toNum(getPath(obj, "status.hotSpareGPU"));
  const reclaimableSpotGPU = toNum(getPath(obj, "status.reclaimableSpotGPU"));
  const unhealthyNodes = toNum(getPath(obj, "status.unhealthyNodes"));

  const totalNodes = schedNodes > 0 ? schedNodes : Array.isArray(slots) ? slots.length : 0;
  const totalGPU =
    rawTotal !== undefined && rawTotal !== null && rawTotal !== ""
      ? toNum(rawTotal)
      : slotFreeGPU;
  const freeGPU =
    rawFree !== undefined && rawFree !== null && rawFree !== ""
      ? toNum(rawFree)
      : Array.isArray(slots) && slots.length > 0
        ? slotFreeGPU
        : 0;
  const allocatedGPU =
    rawAlloc !== undefined && rawAlloc !== null && rawAlloc !== ""
      ? toNum(rawAlloc)
      : Math.max(0, totalGPU - freeGPU);

  return {
    totalGPU,
    freeGPU,
    allocatedGPU,
    totalNodes,
    hotSpareGPU,
    reclaimableSpotGPU,
    unhealthyNodes,
  };
}

export const RESOURCES: ResourceDef[] = [
  // ==================== Workspace & Cluster Capacity (4) ====================
  {
    id: "workspaces",
    kind: "Workspace",
    singular: "workspace",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Workspaces",
    category: "management",
    namespaced: false,
    adminOnly: true,
    maxNameLength: 40,
    forbidNameSuffix: "-build",
    description:
      "Tenant isolation boundary owning a Kubernetes namespace, Kueue queues, quotas, network policy, and registry.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Namespace", mono: true, value: (o) => firstStr(o, "status.namespace", "spec.namespace") },
      { label: "Pools", mono: true, value: (o) => str(o, "spec.resourcePools") },
      {
        label: "Max GPUs",
        mono: true,
        value: (o) =>
          firstStr(
            o,
            "spec.quotas.compute.nvidia.com/gpu",
            "spec.quotas.compute.gpu",
            "spec.quota.maxGPUs",
          ),
      },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "AI Research Team" },
      { path: "namespace", label: "Target namespace", type: "text", placeholder: "Defaults to workspace name" },
      { path: "deletionPolicy", label: "Deletion policy", type: "select", options: ["Retain", "Delete"], defaultValue: "Retain" },
      { path: "resourcePools", label: "Resource pools (CSV)", type: "csv", placeholder: "pool-h20, pool-cpu" },
      { path: "quota.maxGPUs", label: "Max GPUs", type: "number", min: 0, integer: true },
      { path: "quota.maxCPU", label: "CPU (e.g. 128)", type: "text", placeholder: "128" },
      { path: "quota.maxMemory", label: "Memory (e.g. 1024Gi)", type: "text", placeholder: "1024Gi" },
      { path: "quota.maxStorage", label: "Max storage", type: "text", placeholder: "2Ti" },
      { path: "quota.maxPods", label: "Max pods", type: "number", min: 0, integer: true },
      { path: "network.isolateCrossWorkspace", label: "Isolate cross-workspace traffic", type: "boolean", defaultValue: true },
      {
        path: "network.egressMode",
        label: "Egress mode",
        type: "select",
        options: ["AllowAll", "Allowlist", "DenyAll"],
        defaultValue: "AllowAll",
      },
      { path: "registry.enabled", label: "Provision Harbor project", type: "boolean", defaultValue: false },
      {
        path: "agentAccess.mode",
        label: "Agent access mode",
        type: "select",
        options: ["", "Disabled", "ReadOnly", "Runner"],
        defaultValue: "",
      },
      { path: "trashRetention", label: "Trash retention", type: "text", placeholder: "168h" },
      { path: "suspend", label: "Suspend all workloads", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "metricstenants",
    kind: "MetricsTenant",
    singular: "metricstenant",
    apiVersion: "obs.scclabs.dev/v1alpha1",
    label: "Metrics tenants",
    category: "management",
    namespaced: true,
    adminOnly: true,
    singletonName: "default",
    description:
      "Per-namespace VictoriaMetrics credential issuer and isolated Managed Grafana Organization provisioning.",
    columns: [
      { label: "Metrics URL", mono: true, value: (o) => str(o, "status.metricsURL") },
      { label: "Secret", mono: true, value: (o) => str(o, "status.credentialsSecret") },
      { label: "Grafana Org", mono: true, value: (o) => str(o, "status.grafana.orgID") },
      { label: "Grafana URL", mono: true, value: (o) => str(o, "status.grafana.url") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      {
        path: "grafana.defaultRole",
        label: "Grafana default role",
        type: "select",
        options: ["Viewer", "Editor"],
        defaultValue: "Viewer",
      },
      {
        path: "grafana.deletionPolicy",
        label: "Deletion policy",
        type: "select",
        options: ["Retain", "Delete"],
        defaultValue: "Retain",
      },
      { path: "grafana.enabled", label: "Provision Grafana Org", type: "boolean" },
      { path: "grafana.localUser", label: "Provision local Grafana user", type: "boolean" },
      { path: "rotateID", label: "Credential rotate ID", type: "text", placeholder: "2026-12-06" },
      { path: "suspend", label: "Suspend", type: "boolean" },
    ],
  },
  {
    id: "resourcepools",
    kind: "ResourcePool",
    singular: "resourcepool",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Resource pools",
    category: "resources",
    namespaced: false,
    adminOnly: true,
    maxNameLength: 40,
    description: "Node pools grouping CPU or GPU capacity by nodeSelector, RDMA capability, topology, and hot spare reserve.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "RDMA", mono: true, value: (o) => (boolVal(o, "spec.rdma") ? "yes" : "no") },
      { label: "GPU model", mono: true, value: (o) => str(o, "spec.gpuModel") },
      {
        label: "GPUs (free/total)",
        mono: true,
        value: (o) => {
          const m = poolMetrics(o);
          return `${m.freeGPU}/${m.totalGPU}`;
        },
      },
      { label: "HotSpare GPU", mono: true, value: (o) => str(o, "status.hotSpareGPU") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "H20 Pool" },
      { path: "gpuModel", label: "GPU model", type: "text", placeholder: "H20" },
      { path: "rdma", label: "RDMA", type: "boolean", defaultValue: false },
      { path: "hotSpareNodes", label: "Hot spare nodes", type: "number", min: 0, integer: true },
      { path: "nodeSelector", label: "Node selector (JSON)", type: "json", placeholder: '{"gpu.scclabs.dev/pool":"h20"}' },
    ],
  },
  {
    id: "instancetypes",
    kind: "InstanceType",
    singular: "instancetype",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Instance types",
    category: "resources",
    namespaced: false,
    adminOnly: true,
    description: "Compute flavor catalog: CPU, memory, GPU count/model, ephemeral storage, and RDMA profile.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "CPU", mono: true, value: (o) => str(o, "spec.cpu") },
      { label: "Memory", mono: true, value: (o) => str(o, "spec.memory") },
      { label: "GPU", mono: true, value: (o) => firstStr(o, "spec.gpu") },
      { label: "GPU model", mono: true, value: (o) => str(o, "spec.gpuModel") },
      { label: "RDMA", mono: true, value: (o) => firstStr(o, "spec.rdma.mode") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "H20 x8" },
      { path: "cpu", label: "CPU (e.g. 128)", type: "text", required: true, defaultValue: "8", placeholder: "128" },
      { path: "memory", label: "Memory (e.g. 1024Gi)", type: "text", required: true, defaultValue: "32Gi", placeholder: "1024Gi" },
      { path: "gpu", label: "GPUs per node", type: "number", min: 0, integer: true, defaultValue: 0 },
      { path: "gpuModel", label: "GPU model", type: "text", placeholder: "H20" },
      { path: "ephemeralStorage", label: "Ephemeral storage", type: "text", placeholder: "500Gi" },
      { path: "rdma", label: "RDMA profile (JSON)", type: "json", placeholder: '{"mode":"IB","resources":{"rdma/ib":1}}' },
    ],
  },

  // ==================== DevBox (4) ====================
  {
    id: "devboxes",
    kind: "DevBox",
    singular: "devbox",
    apiVersion: "devbox.scclabs.dev/v1alpha1",
    label: "DevBoxes",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    hasExec: true,
    hasDiagnose: true,
    description: "Interactive GPU/CPU development container with persistent overlay root disk, SSH, and image commit.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      {
        label: "Flavor",
        mono: true,
        value: (o) => String(metaOf(o).labels?.["workspace.scclabs.dev/instance-type"] ?? "—"),
      },
      { label: "Image", mono: true, value: (o) => firstStr(o, "status.activeImage", "spec.image") },
      { label: "Endpoint", mono: true, value: (o) => str(o, "status.endpoints.ssh") },
      { label: "Desired", mono: true, value: (o) => firstStr(o, "spec.desiredState") },
    ],
    fields: [
      { path: "image", label: "Image", type: "text", required: true, placeholder: "nvcr.io/nvidia/pytorch:24.10-py3" },
      { path: "displayName", label: "Display name", type: "text" },
      { path: "desiredState", label: "Desired state", type: "select", options: ["Running", "Stopped"], defaultValue: "Running" },
      { path: "command", label: "Command", type: "argv", placeholder: "sleep infinity" },
      { path: "args", label: "Arguments", type: "argv" },
      { path: "rootDisk.size", label: "Root disk", type: "text", defaultValue: "100Gi", placeholder: "100Gi" },
      { path: "rootDisk.storageClassName", label: "Storage class", type: "lookup", lookup: "storageclasses", placeholder: "block-nvme" },
      { path: "shmSizePercent", label: "Shared memory %", type: "number", min: 1, max: 100, integer: true },
      { path: "lifecycle.idleShutdownMinutes", label: "Idle shutdown (min)", type: "number", min: 0, integer: true },
      {
        path: "kubernetesAccess.serviceAccountName",
        label: "Kubernetes ServiceAccount",
        type: "text",
        placeholder: "ws-agent-view",
      },
    ],
  },
  {
    id: "devboxcommits",
    kind: "DevBoxCommit",
    singular: "devboxcommit",
    apiVersion: "devbox.scclabs.dev/v1alpha1",
    label: "DevBox commits",
    category: "compute",
    namespaced: true,
    immutableSpec: true,
    description: "Snapshots a DevBox overlay upperdir into a reusable OCI container image.",
    columns: [
      { label: "DevBox", mono: true, value: (o) => str(o, "spec.devBoxName") },
      {
        label: "Destination",
        mono: true,
        value: (o) => {
          const repo = str(o, "spec.destination.repository");
          const tags = str(o, "spec.destination.tags");
          return repo === "—" ? "—" : tags !== "—" ? `${repo}:${tags}` : repo;
        },
      },
      { label: "Consistency", mono: true, value: (o) => str(o, "spec.consistency") },
      { label: "Compression", mono: true, value: (o) => str(o, "spec.compression") },
    ],
    fields: [
      { path: "devBoxName", label: "DevBox name", type: "text", required: true },
      { path: "destination.repository", label: "Destination repository", type: "text", required: true, placeholder: "registry.example.com/team-a/my-devbox" },
      { path: "destination.tags", label: "Tags (CSV)", type: "csv", required: true, defaultValue: "latest", placeholder: "v1, latest" },
      { path: "consistency", label: "Consistency mode", type: "select", options: ["Sync", "Freeze", "OfflineOnly"], defaultValue: "Sync" },
      { path: "compression", label: "Compression", type: "select", options: ["auto", "zstd", "gzip", "zstd:chunked"], defaultValue: "auto" },
      { path: "optimizeBaseLayers", label: "Optimize base layers", type: "boolean", defaultValue: false },
      { path: "rebaseDevBox", label: "Rebase DevBox after commit", type: "boolean", defaultValue: false },
      { path: "ttlSecondsAfterFinished", label: "TTL seconds", type: "number", min: 0, integer: true },
    ],
  },
  {
    id: "devboxoperations",
    kind: "DevBoxOperation",
    singular: "devboxoperation",
    apiVersion: "devbox.scclabs.dev/v1alpha1",
    label: "DevBox operations",
    category: "compute",
    namespaced: true,
    immutableSpec: true,
    description: "One-shot imperative DevBox maintenance operation: Restart, ResetRootDisk, Rebase, Snapshot, or RestoreRootDisk.",
    columns: [
      { label: "DevBox", mono: true, value: (o) => str(o, "spec.devBoxName") },
      { label: "Type", mono: true, value: (o) => str(o, "spec.type") },
      { label: "Image", mono: true, value: (o) => firstStr(o, "spec.targetImage", "spec.snapshotName") },
    ],
    fields: [
      { path: "devBoxName", label: "DevBox name", type: "text", required: true },
      {
        path: "type",
        label: "Operation",
        type: "select",
        required: true,
        options: ["Restart", "ResetRootDisk", "Rebase", "Snapshot", "RestoreRootDisk"],
        defaultValue: "Restart",
      },
      {
        path: "targetImage",
        label: "Target image",
        type: "text",
        placeholder: "registry.example.com/team-a/base:v2",
        showWhen: (v) => v.type === "Rebase",
      },
      {
        path: "snapshotName",
        label: "Snapshot name",
        type: "text",
        placeholder: "snap-before-upgrade",
        showWhen: (v) => v.type === "RestoreRootDisk" || v.type === "Snapshot",
      },
      {
        path: "consistency",
        label: "Consistency mode",
        type: "select",
        options: ["Sync", "Freeze", "OfflineOnly"],
        defaultValue: "Sync",
        showWhen: (v) => v.type === "Snapshot",
      },
      { path: "ttlSecondsAfterFinished", label: "TTL seconds", type: "number", min: 0, integer: true },
    ],
  },
  {
    id: "imageprewarms",
    kind: "ImagePrewarm",
    singular: "imageprewarm",
    apiVersion: "devbox.scclabs.dev/v1alpha1",
    label: "Image prewarms",
    category: "assets",
    namespaced: false,
    adminOnly: true,
    description: "Pre-pulls and optionally pins a container image across matching cluster nodes.",
    columns: [
      { label: "Image", mono: true, value: (o) => str(o, "spec.image") },
      {
        label: "Warmed",
        mono: true,
        value: (o) => `${firstStr(o, "status.warmedNodes")}/${firstStr(o, "status.desiredNodes")}`,
      },
      { label: "Concurrency", mono: true, value: (o) => str(o, "spec.maxConcurrency") },
      { label: "Pinned", mono: true, value: (o) => (boolVal(o, "spec.pinImage") ? "yes" : "no") },
    ],
    fields: [
      { path: "image", label: "Image", type: "text", required: true },
      { path: "maxConcurrency", label: "Max concurrency", type: "number", min: 1, max: 200, integer: true, defaultValue: 5 },
      { path: "pinImage", label: "Pin image", type: "boolean", defaultValue: false },
      { path: "ttlHoursAfterComplete", label: "TTL hours after complete", type: "number", min: 0, integer: true },
      { path: "nodeSelector", label: "Node selector (JSON)", type: "json", placeholder: '{"gpu.scclabs.dev/pool":"h20"}' },
    ],
  },

  // ==================== Image Builds (1) ====================
  {
    id: "imagebuilds",
    kind: "ImageBuild",
    singular: "imagebuild",
    apiVersion: "imgbuild.scclabs.dev/v1alpha1",
    label: "Image builds",
    category: "assets",
    namespaced: true,
    immutableSpec: true,
    hasLogs: true,
    hasExec: true,
    hasDiagnose: true,
    description: "Rootless BuildKit image build from Git context, inline Dockerfile, or base image + script.",
    columns: [
      {
        label: "Destination",
        mono: true,
        value: (o) => {
          const repo = str(o, "spec.destination.repository");
          const tags = str(o, "spec.destination.tags");
          return repo === "—" ? "—" : tags !== "—" ? `${repo}:${tags}` : repo;
        },
      },
      {
        label: "Source",
        mono: true,
        value: (o) => {
          if (getPath(o, "spec.source.git.url")) return `git: ${String(getPath(o, "spec.source.git.url"))}`;
          if (getPath(o, "spec.source.baseImage")) return `script: ${String(getPath(o, "spec.source.baseImage"))}`;
          if (getPath(o, "spec.source.dockerfile")) return "inline Dockerfile";
          return "—";
        },
      },
      {
        label: "Image ref",
        mono: true,
        value: (o) => firstStr(o, "status.images", "status.digest"),
      },
    ],
    fields: [
      { path: "destination.repository", label: "Destination repository", type: "text", required: true, placeholder: "pytorch-env" },
      { path: "destination.tags", label: "Tags (CSV)", type: "csv", required: true, defaultValue: "latest", placeholder: "v1, latest" },
      { path: "destination.registry", label: "Registry host", type: "text", placeholder: "harbor.example.com" },
      {
        path: "source",
        label: "Source (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"dockerfile":"FROM ubuntu:24.04\\nRUN echo ok"}',
        placeholder: '{"git":{"url":"https://github.com/org/repo.git","revision":"main","dockerfilePath":"Dockerfile"}}',
      },
    ],
  },

  // ==================== Training (1) ====================
  {
    id: "traintasks",
    kind: "TrainTask",
    singular: "traintask",
    apiVersion: "training.scclabs.dev/v1alpha1",
    label: "Training jobs",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    hasExec: true,
    hasDiagnose: true,
    description: "Framework-agnostic distributed training task with unified spec.roles[] topology, JobSet execution, and Kueue gang scheduling.",
    columns: [
      { label: "Roles", mono: true, value: (o) => formatRolesSummary(o) },
      {
        label: "Workers",
        mono: true,
        value: (o) => {
          const cur = firstStr(o, "status.currentWorkers");
          return cur !== "—" ? cur : sumRoleReplicas(o);
        },
      },
      { label: "GPUs", mono: true, value: (o) => firstStr(o, "status.resolvedTotalGPUs") },
      { label: "Flavor", mono: true, value: (o) => extractRoleFlavor(o) },
      { label: "Restarts", mono: true, value: (o) => firstStr(o, "status.restartCount") },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
    ],
    fields: [
      { path: "image", label: "Image", type: "text", required: true, placeholder: "nvcr.io/nvidia/pytorch:25.08-py3" },
      {
        path: "roles",
        label: "Roles (JSON)",
        type: "json",
        required: true,
        defaultValue:
          '[{"name":"worker","replicas":1,"script":"torchrun --nnodes=$PET_NNODES --nproc_per_node=$PET_NPROC_PER_NODE --node_rank=$PET_NODE_RANK --master_addr=$PET_MASTER_ADDR --master_port=$PET_MASTER_PORT train.py"}]',
      },
      { path: "workingDir", label: "Working directory", type: "text", placeholder: "/workspace" },
      { path: "description", label: "Description", type: "textarea" },
      { path: "preStopCommand", label: "Pre-stop command", type: "text", placeholder: "kill -USR1 1 && sleep 10" },
      { path: "rdma", label: "RDMA", type: "boolean", defaultValue: false },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
    ],
  },

  // ==================== Inference & AI Gateway (1) ====================
  {
    id: "inferencedeployments",
    kind: "InferenceDeployment",
    singular: "inferencedeployment",
    apiVersion: "inference.scclabs.dev/v1alpha1",
    label: "Inference deployments",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    hasExec: true,
    hasDiagnose: true,
    description: "Role-based distributed LLM serving (Deployment / LeaderWorkerSet / PD disaggregation) with GAIE EPP, KEDA autoscaling, and declarative HTTPRoute exposure.",
    columns: [
      { label: "Roles", mono: true, value: (o) => formatRolesSummary(o) },
      {
        label: "Replicas",
        mono: true,
        value: (o) => {
          const ready = firstStr(o, "status.readyReplicas");
          const desired = firstStr(o, "status.desiredReplicas");
          const statusRoles = getPath(o, "status.roles");
          const roleReady = Array.isArray(statusRoles)
            ? String(
                statusRoles.reduce(
                  (acc, r) => acc + (Number((r as Record<string, unknown>)?.readyReplicas ?? 0) || 0),
                  0,
                ),
              )
            : "0";
          const roleDesired = Array.isArray(statusRoles)
            ? String(
                statusRoles.reduce(
                  (acc, r) => acc + (Number((r as Record<string, unknown>)?.desiredReplicas ?? 0) || 0),
                  0,
                ),
              )
            : sumRoleReplicas(o);
          return `${ready !== "—" ? ready : roleReady}/${desired !== "—" ? desired : roleDesired}`;
        },
      },
      { label: "GPUs", mono: true, value: (o) => firstStr(o, "status.resolvedTotalGPUs") },
      { label: "Exposed", mono: true, value: (o) => firstStr(o, "spec.expose.modelNames", "spec.expose.hostnames") },
      { label: "Endpoint", mono: true, value: (o) => extractInferenceEndpoint(o) },
    ],
    fields: [
      {
        path: "roles",
        label: "Roles (JSON)",
        type: "json",
        required: true,
        defaultValue:
          '[{"name":"serving","replicas":1,"image":"vllm/vllm-openai:v0.9.2","args":["--model=/models","--served-model-name=qwen3-8b"]}]',
      },
      { path: "servingPorts", label: "Serving ports (CSV)", type: "intcsv", defaultValue: "8000" },
      {
        path: "volumes",
        label: "Volumes (JSON)",
        type: "json",
        placeholder: '[{"name":"model","mountPath":"/models","readOnly":true,"persistentVolumeClaim":{"claimName":"qwen3-8b-weights"}}]',
      },
      {
        path: "expose",
        label: "Expose (JSON)",
        type: "json",
        placeholder: '{"modelNames":["qwen3-8b"],"hostnames":["qwen3-8b.example.com"]}',
      },
      {
        path: "epp",
        label: "EPP (JSON)",
        type: "json",
        placeholder: '{"enabled":true,"replicas":1,"failureMode":"FailOpen"}',
      },
      { path: "headlessService", label: "Headless service", type: "boolean", defaultValue: false },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
    ],
  },

  // ==================== Models & Datasets (4) ====================
  {
    id: "clustermodels",
    kind: "ClusterModel",
    singular: "clustermodel",
    apiVersion: "modeldock.scclabs.dev/v1alpha1",
    label: "Cluster models",
    category: "assets",
    namespaced: false,
    adminOnly: true,
    description: "Public model catalog entry stored in a ClusterModelPool (FullWeight, LoRAAdapter, or DraftModel).",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Pool", mono: true, value: (o) => str(o, "spec.poolRef") },
      { label: "Type", mono: true, value: (o) => str(o, "spec.artifactType") },
      { label: "Category", mono: true, value: (o) => str(o, "spec.category") },
      { label: "Versions", mono: true, value: (o) => firstStr(o, "status.readyVersions") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true },
      { path: "poolRef", label: "Model pool", type: "lookup", lookup: "clustermodelpools", required: true },
      { path: "artifactType", label: "Artifact type", type: "select", options: ["FullWeight", "LoRAAdapter", "DraftModel"], defaultValue: "FullWeight" },
      {
        path: "baseModelRef",
        label: "Base model (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"name":"qwen3-8b","version":"v1"}',
        showWhen: (v) => v.artifactType === "LoRAAdapter" || v.artifactType === "DraftModel",
      },
      { path: "category", label: "Category", type: "select", options: ["LLM", "VLM", "Embedding", "Reranker", "Audio", "Custom"], defaultValue: "LLM" },
      { path: "defaultVersion", label: "Default version", type: "text", placeholder: "v1" },
      {
        path: "versions",
        label: "Versions (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"version":"v1","state":"Ready"}]',
      },
      { path: "description", label: "Description", type: "textarea" },
    ],
  },
  {
    id: "clustermodelpools",
    kind: "ClusterModelPool",
    singular: "clustermodelpool",
    apiVersion: "modeldock.scclabs.dev/v1alpha1",
    label: "Cluster model pools",
    category: "assets",
    namespaced: false,
    adminOnly: true,
    maxNameLength: 48,
    description: "Shared read-only CSI/NFS storage root projected into tenant namespaces for ClusterModels.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Purpose", mono: true, value: (o) => str(o, "spec.purpose") },
      { label: "Capacity", mono: true, value: (o) => str(o, "spec.capacity") },
      { label: "Projected", mono: true, value: (o) => str(o, "status.projectedNamespaces") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text" },
      { path: "purpose", label: "Purpose", type: "select", options: ["Public", "TenantManaged"], defaultValue: "Public" },
      { path: "capacity", label: "Capacity", type: "text", required: true, defaultValue: "10Ti", placeholder: "10Ti" },
      { path: "storageClassName", label: "Storage class", type: "text", defaultValue: "modeldock-static" },
      { path: "namespaceSelector", label: "Namespace selector (JSON)", type: "json", required: true, defaultValue: "{}" },
      {
        path: "source",
        label: "Source (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"nfs":{"server":"10.0.0.10","path":"/models/published"}}',
      },
    ],
  },
  {
    id: "clusterdatasets",
    kind: "ClusterDataset",
    singular: "clusterdataset",
    apiVersion: "datadock.scclabs.dev/v1alpha1",
    label: "Cluster datasets",
    category: "assets",
    namespaced: false,
    adminOnly: true,
    description: "Public dataset catalog entry stored in a ClusterDatasetPool for read-only pod projection.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Pool", mono: true, value: (o) => str(o, "spec.poolRef") },
      { label: "Category", mono: true, value: (o) => str(o, "spec.category") },
      { label: "Versions", mono: true, value: (o) => firstStr(o, "status.readyVersions") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true },
      { path: "poolRef", label: "Dataset pool", type: "lookup", lookup: "clusterdatasetpools", required: true },
      { path: "category", label: "Category", type: "text", placeholder: "SFT" },
      { path: "defaultVersion", label: "Default version", type: "text", placeholder: "v1" },
      {
        path: "versions",
        label: "Versions (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"version":"v1","state":"Ready"}]',
      },
      { path: "description", label: "Description", type: "textarea" },
    ],
  },
  {
    id: "clusterdatasetpools",
    kind: "ClusterDatasetPool",
    singular: "clusterdatasetpool",
    apiVersion: "datadock.scclabs.dev/v1alpha1",
    label: "Cluster dataset pools",
    category: "assets",
    namespaced: false,
    adminOnly: true,
    maxNameLength: 49,
    description: "Shared read-only CSI/NFS storage root projected into tenant namespaces for ClusterDatasets.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Purpose", mono: true, value: (o) => str(o, "spec.purpose") },
      { label: "Capacity", mono: true, value: (o) => str(o, "spec.capacity") },
      { label: "Projected", mono: true, value: (o) => str(o, "status.projectedNamespaces") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text" },
      { path: "purpose", label: "Purpose", type: "select", options: ["Public", "TenantManaged"], defaultValue: "Public" },
      { path: "capacity", label: "Capacity", type: "text", required: true, defaultValue: "20Ti", placeholder: "20Ti" },
      { path: "storageClassName", label: "Storage class", type: "text", defaultValue: "datadock-static" },
      { path: "namespaceSelector", label: "Namespace selector (JSON)", type: "json", required: true, defaultValue: "{}" },
      {
        path: "source",
        label: "Source (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"nfs":{"server":"10.0.0.11","path":"/datasets/published"}}',
      },
      { path: "paused", label: "Pause projection", type: "boolean", defaultValue: false },
    ],
  },

  // ==================== Storage & Recycle Bin (3) ====================
  {
    id: "persistentvolumeclaims",
    kind: "PersistentVolumeClaim",
    singular: "volume",
    apiVersion: "v1",
    label: "Volumes",
    category: "assets",
    namespaced: true,
    hasDiagnose: true,
    description: "Namespace PersistentVolumeClaims with `:diagnose` and on-demand `:file-session` HTTP file access.",
    columns: [
      { label: "Storage class", mono: true, value: (o) => str(o, "spec.storageClassName") },
      { label: "Size", mono: true, value: (o) => formatPvcSizeSummary(o) },
      { label: "Access", mono: true, value: (o) => formatPvcAccessMode(getPath(o, "spec.accessModes"), "en") },
    ],
    fields: [
      { path: "storageClassName", label: "Storage class", type: "lookup", lookup: "storageclasses", placeholder: "block-nvme" },
      { path: "resources.requests.storage", label: "Size", type: "text", required: true, defaultValue: "100Gi", placeholder: "100Gi" },
      { path: "accessModes", label: "Access modes (CSV)", type: "csv", required: true, defaultValue: "ReadWriteOnce" },
    ],
  },
  {
    id: "trashedvolumes",
    kind: "TrashedVolume",
    singular: "trashedvolume",
    apiVersion: "voltrash.scclabs.dev/v1alpha1",
    label: "Recycle bin",
    category: "assets",
    namespaced: true,
    description: "Deleted PVCs held in the voltrash recycle bin until expiration; flip `spec.restore=true` to recover.",
    columns: [
      { label: "Claim", mono: true, value: (o) => str(o, "spec.claimName") },
      { label: "Size", mono: true, value: (o) => str(o, "spec.capacity") },
      { label: "Storage class", mono: true, value: (o) => str(o, "spec.storageClassName") },
      { label: "Expires", mono: true, value: (o) => firstStr(o, "status.expireAt", "spec.expireAt") },
    ],
    fields: [
      { path: "claimName", label: "Original claim name", type: "text", required: true },
      { path: "volumeName", label: "PV name", type: "text", required: true },
      { path: "capacity", label: "Capacity", type: "text", required: true, defaultValue: "100Gi", placeholder: "100Gi" },
      { path: "accessModes", label: "Access modes (CSV)", type: "csv", required: true, defaultValue: "ReadWriteOnce", placeholder: "ReadWriteOnce" },
      { path: "storageClassName", label: "Storage class", type: "lookup", lookup: "storageclasses" },
      { path: "trashedAt", label: "Trashed at (RFC3339)", type: "text", required: true, defaultValue: "2026-01-01T00:00:00Z" },
      { path: "expireAt", label: "Expires at (RFC3339)", type: "text", required: true, defaultValue: "2026-01-08T00:00:00Z" },
      { path: "extendUntil", label: "Extend until (RFC3339)", type: "text", placeholder: "2026-01-15T00:00:00Z" },
      { path: "restore", label: "Restore immediately", type: "boolean", defaultValue: false },
      { path: "restoreClaimName", label: "Restore as claim name", type: "text" },
      { path: "purge", label: "Purge permanently", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "fileservers",
    kind: "FileServer",
    singular: "fileserver",
    apiVersion: "fileserver.scclabs.dev/v1alpha1",
    label: "File servers",
    category: "assets",
    namespaced: true,
    adminOnly: true,
    description: "On-demand HTTP+JSON file service (Shared / IsolatedPod) mounting namespace PVCs with idle auto-sleep.",
    columns: [
      { label: "Auth", mono: true, value: (o) => str(o, "spec.authMode") },
      { label: "Mode", mono: true, value: (o) => firstStr(o, "status.executionMode", "spec.executionMode") },
      { label: "Idle timeout", mono: true, value: (o) => str(o, "spec.idleTimeout") },
      { label: "Endpoint", mono: true, value: (o) => str(o, "status.url") },
    ],
    fields: [
      {
        path: "authMode",
        label: "Auth mode",
        type: "select",
        options: ["External", "Basic", "Kubernetes"],
        defaultValue: "External",
      },
      {
        path: "executionMode",
        label: "Execution mode",
        type: "select",
        options: ["", "Auto", "Shared", "IsolatedPod"],
        defaultValue: "",
      },
      { path: "idleTimeout", label: "Idle timeout", type: "text", defaultValue: "30m", placeholder: "30m" },
      {
        path: "mounts",
        label: "Mounts (JSON)",
        type: "json",
        placeholder: '[{"claimName":"shared"},{"name":"inputs","claimName":"datasets","readOnly":true}]',
      },
      { path: "hostname", label: "Hostname", type: "text", placeholder: "files.example.com" },
      { path: "mountAtRoot", label: "Mount at root", type: "boolean", defaultValue: false },
      { path: "alwaysOn", label: "Always on", type: "boolean", defaultValue: false },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
    ],
  },

  // ==================== SSH Gateway (3) ====================
  {
    id: "sshgateways",
    kind: "SSHGateway",
    singular: "sshgateway",
    apiVersion: "sshgw.scclabs.dev/v1alpha1",
    label: "SSH gateways",
    category: "network",
    namespaced: true,
    adminOnly: true,
    maxNameLength: 49,
    description: "sshpiper-based SSH reverse proxy gateway reconciling Deployment, Service, and host keys.",
    columns: [
      { label: "Class", mono: true, value: (o) => str(o, "spec.gatewayClassName") },
      { label: "Service", mono: true, value: (o) => str(o, "spec.serviceType") },
      { label: "Host", mono: true, value: (o) => firstStr(o, "spec.externalHost", "status.addresses") },
    ],
    fields: [
      { path: "gatewayClassName", label: "Gateway class", type: "lookup", lookup: "sshgatewayclasses", required: true, defaultValue: "sshgw" },
      { path: "listeners", label: "Listeners (JSON)", type: "json", required: true, defaultValue: '[{"name":"ssh","port":2222}]' },
      { path: "replicas", label: "Replicas", type: "number", min: 1, integer: true },
      { path: "serviceType", label: "Service type", type: "select", options: ["LoadBalancer", "NodePort", "ClusterIP"], defaultValue: "LoadBalancer" },
      { path: "externalHost", label: "External host", type: "text", placeholder: "ssh.example.com" },
      {
        path: "externalTrafficPolicy",
        label: "External traffic policy",
        type: "select",
        options: ["Local", "Cluster"],
        defaultValue: "Local",
        showWhen: (v) => v.serviceType !== "ClusterIP",
      },
      {
        path: "loadBalancerSourceRanges",
        label: "LoadBalancer source ranges (CSV)",
        type: "csv",
        showWhen: (v) => v.serviceType === "LoadBalancer",
      },
    ],
  },
  {
    id: "sshgatewayclasses",
    kind: "SSHGatewayClass",
    singular: "sshgatewayclass",
    apiVersion: "sshgw.scclabs.dev/v1alpha1",
    label: "SSH gateway classes",
    category: "network",
    namespaced: false,
    adminOnly: true,
    description: "Cluster-scoped SSHGatewayClass binding SSHGateways to the sshgw controller.",
    columns: [
      { label: "Controller", mono: true, value: (o) => str(o, "spec.controllerName") },
      { label: "Description", value: (o) => str(o, "spec.description") },
    ],
    fields: [
      { path: "controllerName", label: "Controller name", type: "text", required: true, defaultValue: "sshgw.scclabs.dev/ssh-gateway" },
      { path: "description", label: "Description", type: "text" },
    ],
  },
  {
    id: "sshroutes",
    kind: "SSHRoute",
    singular: "sshroute",
    apiVersion: "sshgw.scclabs.dev/v1alpha1",
    label: "SSH routes",
    category: "network",
    namespaced: true,
    description: "Binds an SSH username, authorized keys, and optional client CIDRs on an SSHGateway to a backend Service.",
    columns: [
      { label: "Gateway", mono: true, value: (o) => str(o, "spec.parentRefs") },
      { label: "Endpoint", mono: true, value: (o) => str(o, "status.endpoint") },
      { label: "Disabled", mono: true, value: (o) => (boolVal(o, "spec.disabled") ? "yes" : "no") },
    ],
    fields: [
      { path: "parentRefs", label: "Parent refs (JSON)", type: "json", required: true, defaultValue: '[{"name":"default"}]' },
      {
        path: "rules",
        label: "Rules (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"matches":[{"username":"dev"}],"authorizedKeys":["ssh-ed25519 AAAA... dev@host"],"backendRefs":[{"name":"my-devbox","port":22,"username":"root"}]}]',
      },
      { path: "disabled", label: "Disable route", type: "boolean", defaultValue: false },
    ],
  },

  // ==================== Metering (3, read-only) ====================
  {
    id: "resourceusages",
    kind: "ResourceUsage",
    singular: "resourceusage",
    apiVersion: "metering.scclabs.dev/v1alpha1",
    label: "Usage records",
    category: "management",
    namespaced: true,
    readOnly: true,
    description: "Immutable metered usage windows produced by ResourceMeters.",
    columns: [
      {
        label: "Workload",
        mono: true,
        value: (o) => {
          const wk = firstStr(o, "spec.workloadRef.kind", "spec.resourceRef.kind");
          const wn = firstStr(o, "spec.workloadRef.name", "spec.resourceRef.name");
          if (wk !== "—" && wn !== "—") return `${wk}/${wn}`;
          return wk !== "—" ? wk : wn;
        },
      },
      { label: "Meter", mono: true, value: (o) => str(o, "spec.meterRef") },
      {
        label: "Active",
        mono: true,
        value: (o) => {
          const sec = firstStr(o, "status.activeSeconds");
          return sec !== "—" ? `${sec}s` : "—";
        },
      },
      { label: "Window start", mono: true, value: (o) => str(o, "spec.windowStart") },
      { label: "Window end", mono: true, value: (o) => str(o, "spec.windowEnd") },
    ],
    fields: [],
  },
  {
    id: "resourcemeters",
    kind: "ResourceMeter",
    singular: "resourcemeter",
    apiVersion: "metering.scclabs.dev/v1alpha1",
    label: "Resource meters",
    category: "management",
    namespaced: false,
    readOnly: true,
    description: "Metering rule: which resources are measured, window granularity, ledger mode, and retention.",
    columns: [
      { label: "Resource types", mono: true, value: (o) => str(o, "spec.selector.resourceTypes") },
      { label: "Namespaces", mono: true, value: (o) => str(o, "status.observedNamespaces") },
      { label: "Window", mono: true, value: (o) => str(o, "spec.windowDuration") },
      { label: "Mode", mono: true, value: (o) => str(o, "spec.ledgerMode") },
      { label: "Retention", mono: true, value: (o) => str(o, "spec.retentionPeriod") },
    ],
    fields: [],
  },
  {
    id: "resourceusagesummaries",
    kind: "ResourceUsageSummary",
    singular: "resourceusagesummary",
    apiVersion: "metering.scclabs.dev/v1alpha1",
    label: "Usage summaries",
    category: "management",
    namespaced: true,
    readOnly: true,
    description: "Immutable rollup usage summaries grouped by workload or resource kind.",
    columns: [
      { label: "Meter", mono: true, value: (o) => str(o, "spec.meterRef") },
      { label: "Records", mono: true, value: (o) => str(o, "status.recordCount") },
      {
        label: "Active",
        mono: true,
        value: (o) => {
          const sec = firstStr(o, "status.activeSeconds");
          return sec !== "—" ? `${sec}s` : "—";
        },
      },
      { label: "Window start", mono: true, value: (o) => str(o, "spec.windowStart") },
      { label: "Window end", mono: true, value: (o) => str(o, "spec.windowEnd") },
    ],
    fields: [],
  },
  {
    id: "datasets",
    kind: "Dataset",
    singular: "dataset",
    apiVersion: "datadock.scclabs.dev/v1alpha1",
    label: "Datasets",
    category: "assets",
    namespaced: true,
    description: "Namespace-scoped tenant dataset stored in a ClusterDatasetPool.",
    columns: [
      { label: "Pool", mono: true, value: (o) => str(o, "spec.poolRef") },
      { label: "Version", mono: true, value: (o) => str(o, "spec.defaultVersion") },
      { label: "Category", value: (o) => str(o, "spec.category") },
      { label: "Versions", mono: true, value: (o) => firstStr(o, "status.readyVersions") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "Fine-tune Corpus" },
      { path: "poolRef", label: "Dataset pool", type: "lookup", lookup: "clusterdatasetpools", required: true },
      { path: "category", label: "Category", type: "text", placeholder: "SFT" },
      { path: "defaultVersion", label: "Default version", type: "text", placeholder: "v1" },
      {
        path: "versions",
        label: "Versions (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"version":"v1","state":"Ready"}]',
      },
      { path: "description", label: "Description", type: "textarea" },
    ],
  },
  {
    id: "devboxtemplates",
    kind: "DevBoxTemplate",
    singular: "devboxtemplate",
    apiVersion: "devbox.scclabs.dev/v1alpha1",
    label: "DevBox templates",
    category: "compute",
    namespaced: false,
    adminOnly: true,
    description: "Cluster-scoped reusable defaults template for DevBox workloads.",
    columns: [
      { label: "Description", value: (o) => firstStr(o, "spec.displayName", "spec.description") },
      { label: "Default image", mono: true, value: (o) => str(o, "spec.defaults.image") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "PyTorch GPU Standard" },
      { path: "description", label: "Description", type: "text" },
      { path: "defaults.image", label: "Image", type: "text", placeholder: "nvcr.io/nvidia/pytorch:25.08-py3" },
      { path: "defaults.rootDisk.size", label: "Root disk", type: "text", placeholder: "100Gi" },
      { path: "defaults.lifecycle.idleShutdownMinutes", label: "Idle shutdown (min)", type: "number", min: 0, integer: true },
    ],
  },
  {
    id: "models",
    kind: "Model",
    singular: "model",
    apiVersion: "modeldock.scclabs.dev/v1alpha1",
    label: "Models",
    category: "assets",
    namespaced: true,
    description: "Tenant-managed private model or LoRA adapter registered in a namespace.",
    columns: [
      { label: "Pool", mono: true, value: (o) => str(o, "spec.poolRef") },
      { label: "Type", mono: true, value: (o) => str(o, "spec.artifactType") },
      { label: "Category", value: (o) => str(o, "spec.category") },
      { label: "Version", mono: true, value: (o) => str(o, "spec.defaultVersion") },
      { label: "Versions", mono: true, value: (o) => firstStr(o, "status.readyVersions") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "Team Qwen LoRA" },
      { path: "poolRef", label: "Model pool", type: "lookup", lookup: "clustermodelpools", required: true },
      {
        path: "artifactType",
        label: "Artifact type",
        type: "select",
        options: ["FullWeight", "LoRAAdapter", "DraftModel"],
        defaultValue: "FullWeight",
      },
      {
        path: "baseModelRef",
        label: "Base model (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"name":"qwen3-8b","version":"v1"}',
        showWhen: (v) => v.artifactType === "LoRAAdapter" || v.artifactType === "DraftModel",
      },
      { path: "category", label: "Category", type: "select", options: ["LLM", "VLM", "Embedding", "Reranker", "Audio", "Custom"], defaultValue: "LLM" },
      { path: "defaultVersion", label: "Default version", type: "text", placeholder: "v1.0" },
      {
        path: "versions",
        label: "Versions (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"version":"v1.0","state":"Ready"}]',
      },
      { path: "description", label: "Description", type: "textarea" },
    ],
  },
  {
    id: "modelsyncjobs",
    kind: "ModelSyncJob",
    singular: "modelsyncjob",
    apiVersion: "modeldock.scclabs.dev/v1alpha1",
    label: "Model sync jobs",
    category: "assets",
    namespaced: true,
    adminOnly: true,
    description: "Declaratively downloads and publishes a model version into a ClusterModelPool.",
    columns: [
      { label: "Model", mono: true, value: (o) => str(o, "spec.modelName") },
      { label: "Version", mono: true, value: (o) => str(o, "spec.version") },
      { label: "Provider", value: (o) => str(o, "spec.source.provider") },
    ],
    fields: [
      { path: "modelName", label: "Model name", type: "text", required: true, placeholder: "qwen3-8b" },
      { path: "poolRef", label: "Model pool", type: "lookup", lookup: "clustermodelpools", required: true },
      { path: "version", label: "Model version", type: "text", required: true, placeholder: "v1.0" },
      {
        path: "source",
        label: "Source (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"provider":"HuggingFace","repoID":"Qwen/Qwen3-8B"}',
      },
      {
        path: "rwVolumeSource",
        label: "RW volume source (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"nfs":{"server":"10.0.0.10","path":"/exports/models/published"}}',
      },
    ],
  },
  {
    id: "modelwarmups",
    kind: "ModelWarmup",
    singular: "modelwarmup",
    apiVersion: "modeldock.scclabs.dev/v1alpha1",
    label: "Model warmups",
    category: "assets",
    namespaced: false,
    adminOnly: true,
    description: "Pre-reads a ClusterModel version into node page cache or CSI client cache.",
    columns: [
      { label: "Model", mono: true, value: (o) => str(o, "spec.modelRef.name") },
      { label: "Version", mono: true, value: (o) => str(o, "spec.modelRef.version") },
      { label: "Namespace", mono: true, value: (o) => str(o, "spec.namespace") },
      {
        label: "Warmed",
        mono: true,
        value: (o) => `${firstStr(o, "status.warmedNodes")}/${firstStr(o, "status.desiredNodes")}`,
      },
    ],
    fields: [
      { path: "namespace", label: "Target namespace", type: "text", required: true, defaultValue: "kubeport-system" },
      { path: "mode", label: "Mode", type: "select", options: ["PageCache", "CustomCommand"], defaultValue: "PageCache" },
      {
        path: "command",
        label: "Command",
        type: "argv",
        placeholder: "/bin/sh -c 'find /models -type f -exec cat {} + >/dev/null'",
        showWhen: (v) => v.mode === "CustomCommand",
      },
      {
        path: "modelRef",
        label: "Model ref (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"kind":"ClusterModel","name":"qwen3-8b","version":"v1.0"}',
      },
    ],
  },
  {
    id: "metricsviews",
    kind: "MetricsView",
    singular: "metricsview",
    apiVersion: "obs.scclabs.dev/v1alpha1",
    label: "Metrics views",
    category: "management",
    namespaced: true,
    adminOnly: true,
    description: "Platform-controlled multi-namespace read-only metrics endpoint and optional Grafana Org.",
    columns: [
      { label: "Namespaces", mono: true, value: (o) => firstStr(o, "status.resolvedNamespaces", "spec.namespaces") },
      { label: "Metrics URL", mono: true, value: (o) => str(o, "status.metricsURL") },
      { label: "Grafana URL", mono: true, value: (o) => str(o, "status.grafana.url") },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
    ],
    fields: [
      { path: "namespaces", label: "Namespaces (CSV)", type: "csv", placeholder: "team-a, team-b" },
      { path: "grafana.enabled", label: "Provision Grafana Org", type: "boolean" },
      { path: "grafana.defaultRole", label: "Grafana default role", type: "select", options: ["Viewer", "Editor"], defaultValue: "Viewer" },
      { path: "rotateID", label: "Credential rotate ID", type: "text", placeholder: "2026-12-06" },
      { path: "suspend", label: "Suspend", type: "boolean" },
    ],
  },
  {
    id: "tenantalertrules",
    kind: "TenantAlertRule",
    singular: "tenantalertrule",
    apiVersion: "obs.scclabs.dev/v1alpha1",
    label: "Tenant alert rules",
    category: "management",
    namespaced: true,
    description: "Namespace-isolated Prometheus/VictoriaMetrics alerting rules.",
    columns: [
      { label: "Interval", mono: true, value: (o) => str(o, "spec.interval") },
      { label: "Groups", value: (o) => str(o, "spec.groups") },
      { label: "Rules", mono: true, value: (o) => str(o, "status.ruleCount") },
      { label: "Compiled", mono: true, value: (o) => str(o, "status.compiledResource") },
    ],
    fields: [
      { path: "interval", label: "Interval", type: "text", placeholder: "1m" },
      {
        path: "groups",
        label: "Alert groups (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"name":"gpu-health","rules":[{"alert":"GPUHighTemperature","expr":"DCGM_FI_DEV_GPU_TEMP > 85"}]}]',
      },
    ],
  },
  {
    id: "sshaccesspolicies",
    kind: "SSHAccessPolicy",
    singular: "sshaccesspolicy",
    apiVersion: "sshgw.scclabs.dev/v1alpha1",
    label: "SSH access policies",
    category: "network",
    namespaced: true,
    adminOnly: true,
    description: "Namespace-level client source IP allow/deny policies for SSH connections.",
    columns: [
      { label: "Mode", value: (o) => str(o, "spec.mode") },
      { label: "Allow CIDRs", mono: true, value: (o) => firstStr(o, "status.activeAllowedCIDRs", "spec.allowedCIDRs") },
      { label: "Disabled", mono: true, value: (o) => (boolVal(o, "spec.disabled") ? "yes" : "no") },
    ],
    fields: [
      { path: "mode", label: "Mode", type: "select", options: ["AllowList", "DenyOnly"], defaultValue: "AllowList" },
      {
        path: "allowedCIDRs",
        label: "Allowed CIDRs (JSON)",
        type: "json",
        defaultValue: '[{"cidr":"10.0.0.0/8","comment":"Corporate VPN"}]',
        showWhen: (v) => v.mode !== "DenyOnly",
      },
      {
        path: "deniedCIDRs",
        label: "Denied CIDRs (JSON)",
        type: "json",
        placeholder: '[{"cidr":"203.0.113.0/24","comment":"Blocked scanner"}]',
      },
      { path: "disabled", label: "Disable policy", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "sshreferencegrants",
    kind: "SSHReferenceGrant",
    singular: "sshreferencegrant",
    apiVersion: "sshgw.scclabs.dev/v1alpha1",
    label: "SSH reference grants",
    category: "network",
    namespaced: true,
    adminOnly: true,
    description: "Permits SSHRoutes in other namespaces to reference backend Services in this namespace.",
    columns: [
      { label: "From", mono: true, value: (o) => str(o, "spec.from") },
      { label: "To", mono: true, value: (o) => str(o, "spec.to") },
    ],
    fields: [
      {
        path: "from",
        label: "From rules (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"group":"sshgw.scclabs.dev","kind":"SSHRoute","namespace":"team-ops"}]',
      },
      {
        path: "to",
        label: "To rules (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"group":"","kind":"Service","name":"pytorch-dev"}]',
      },
    ],
  },
  {
    id: "httpaccesspolicies",
    kind: "HTTPAccessPolicy",
    singular: "httpaccesspolicy",
    apiVersion: "auth.scclabs.dev/v1alpha1",
    label: "HTTP access policies",
    category: "network",
    namespaced: true,
    adminOnly: true,
    description: "Namespace, route, or service IP CIDR allow/deny access control policies for Gateway API HTTPRoute and GRPCRoute.",
    columns: [
      { label: "Mode", value: (o) => str(o, "spec.mode") },
      { label: "Target routes", mono: true, value: (o) => str(o, "spec.targetRouteNames") },
      { label: "Allow CIDRs", mono: true, value: (o) => countArr(o, "spec.allowedCIDRs") },
      { label: "Disabled", mono: true, value: (o) => (boolVal(o, "spec.disabled") ? "yes" : "no") },
    ],
    fields: [
      { path: "mode", label: "Mode", type: "select", options: ["AllowList", "DenyOnly"], defaultValue: "AllowList" },
      { path: "targetRouteNames", label: "Target routes (CSV)", type: "csv", placeholder: "api-route, web-route" },
      { path: "targetServiceNames", label: "Target services (CSV)", type: "csv", placeholder: "inference-svc" },
      {
        path: "allowedCIDRs",
        label: "Allowed CIDRs (JSON)",
        type: "json",
        defaultValue: '[{"cidr":"10.0.0.0/8","comment":"Corporate VPN"}]',
        showWhen: (v) => v.mode !== "DenyOnly",
      },
      {
        path: "deniedCIDRs",
        label: "Denied CIDRs (JSON)",
        type: "json",
        placeholder: '[{"cidr":"203.0.113.0/24","comment":"Blocked scanner"}]',
      },
      { path: "disabled", label: "Disable policy", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "egressproxies",
    kind: "EgressProxy",
    singular: "egressproxy",
    apiVersion: "egress-proxy.scclabs.dev/v1alpha1",
    label: "Egress proxies",
    category: "network",
    namespaced: true,
    adminOnly: true,
    maxNameLength: 49,
    description: "Tenant-owned HTTP/HTTPS egress proxy (managed unprivileged CPU Deployment or external endpoint) with orthogonal Pod injection.",
    columns: [
      {
        label: "Mode",
        value: (o) => {
          const m = str(o, "status.mode");
          if (m !== "—") return m;
          return getPath(o, "spec.external") ? "External" : "Workload";
        },
      },
      { label: "Default proxy", mono: true, value: (o) => (boolVal(o, "spec.default") ? "yes" : "no") },
      { label: "Auto inject", mono: true, value: (o) => (boolVal(o, "spec.autoInject") ? "yes" : "no") },
      { label: "Endpoint", mono: true, value: (o) => firstStr(o, "status.httpProxyURL", "spec.external.httpProxy") },
      {
        label: "Replicas",
        mono: true,
        value: (o) =>
          getPath(o, "status.readyReplicas") != null
            ? `${firstStr(o, "status.readyReplicas")}/${firstStr(o, "status.replicas", "spec.workload.replicas")}`
            : firstStr(o, "spec.workload.replicas"),
      },
    ],
    fields: [
      { path: "default", label: "Default proxy", type: "boolean", defaultValue: false },
      {
        path: "autoInject",
        label: "Auto inject",
        type: "boolean",
        defaultValue: false,
        showWhen: (v) => v.default === true,
      },
      { path: "extraNoProxy", label: "Extra NO_PROXY (CSV)", type: "csv", placeholder: ".corp.internal, mirror.local" },
      {
        path: "workload",
        label: "Managed workload (JSON)",
        type: "json",
        defaultValue: '{"image":"ubuntu/squid:7.2-26.04_stable","proxyPort":3128,"replicas":1}',
        placeholder: '{"image":"ubuntu/squid:7.2-26.04_stable","proxyPort":3128,"replicas":2}',
      },
      {
        path: "external",
        label: "External endpoint (JSON)",
        type: "json",
        placeholder: '{"httpProxy":"http://proxy.corp.internal:3128"}',
      },
    ],
  },
  {
    id: "workspacetemplates",
    kind: "WorkspaceTemplate",
    singular: "workspacetemplate",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Workspace templates",
    category: "management",
    namespaced: false,
    adminOnly: true,
    allowDotsInName: true,
    description: "Reusable Workspace tier defining default network, quota, and compute policies.",
    columns: [
      { label: "Description", value: (o) => firstStr(o, "spec.displayName", "spec.description") },
      { label: "Defaults", mono: true, value: (o) => str(o, "spec.defaults.compute.defaultInstanceType") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "GPU Standard Tier" },
      { path: "description", label: "Description", type: "text" },
      {
        path: "defaults",
        label: "Defaults (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"quota":{"maxCPU":"64","maxMemory":"256Gi","maxGPUs":8}}',
      },
    ],
  },
];

export const RESOURCE_BY_ID: Record<string, ResourceDef> = Object.fromEntries(RESOURCES.map((r) => [r.id, r]));

export function findResource(id?: string): ResourceDef {
  if (id && RESOURCE_BY_ID[id]) {
    return RESOURCE_BY_ID[id];
  }
  return RESOURCES[0] as ResourceDef;
}

/**
 * Resolves the target workspace and whether a resource create form should
 * display an inline workspace picker.
 *
 * When the top-left global workspace selector already provides a concrete
 * workspace, namespaced create forms inherit it automatically and hide the
 * redundant field; when a cluster admin enters from "All workspaces"
 * (`contextWorkspace === ""`), the form displays a required target workspace
 * picker populated from `fallbackWorkspace`.
 */
export function resolveCreateWorkspace(
  namespaced: boolean,
  contextWorkspace: string,
  fallbackWorkspace: string,
): { workspace: string; showPicker: boolean } {
  if (!namespaced) {
    return { workspace: "", showPicker: false };
  }
  const ctx = contextWorkspace.trim();
  if (ctx) {
    return { workspace: ctx, showPicker: false };
  }
  return { workspace: fallbackWorkspace.trim(), showPicker: true };
}

/**
 * Legacy helper kept for compatibility tests.
 */
export function buildCheckpointSpec(
  volume: string,
  path: string,
  intervalSeconds: string,
): Record<string, unknown> | undefined {
  const vol = volume.trim();
  if (!vol) return undefined;
  const interval = Number(intervalSeconds);
  return {
    volume: vol,
    ...(path.trim() ? { path: path.trim() } : {}),
    ...(interval > 0 ? { intervalSeconds: interval } : {}),
  };
}

/** Parse a command string into argv tokens respecting basic quotes. */
export function parseArgv(raw: string): string[] {
  const out: string[] = [];
  let cur = "";
  let quote: "'" | '"' | null = null;
  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i] as string;
    if (quote) {
      if (ch === quote) {
        quote = null;
      } else {
        cur += ch;
      }
    } else if (ch === "'" || ch === '"') {
      quote = ch;
    } else if (/\s/.test(ch)) {
      if (cur) {
        out.push(cur);
        cur = "";
      }
    } else {
      cur += ch;
    }
  }
  if (cur) {
    out.push(cur);
  }
  return out;
}

/** Build initial form values from field defaults. */
export function initialFormValues(def: ResourceDef, clusterName = ""): Record<string, string | boolean> {
  const out: Record<string, string | boolean> = {};
  for (const f of def.fields) {
    if (f.type === "boolean") {
      out[f.path] = Boolean(f.defaultValue);
    } else if (f.path === "cluster" && !f.defaultValue) {
      out[f.path] = clusterName;
    } else if (f.path === "windowStart") {
      out[f.path] = new Date().toISOString();
    } else if (f.defaultValue !== undefined) {
      out[f.path] = String(f.defaultValue);
    } else {
      out[f.path] = "";
    }
  }
  return out;
}

/**
 * validateName checks a resource name against Kubernetes DNS-1123 rules
 * and optional per-CRD CEL constraints (max length, forbidden suffix, dots).
 */
export function validateName(
  name: string,
  locale: "en" | "zh" = "en",
  def?: Pick<ResourceDef, "maxNameLength" | "forbidNameSuffix" | "allowDotsInName" | "singletonName">,
): string | undefined {
  const trimmed = name.trim();
  if (!trimmed) {
    return locale === "zh" ? "名称不能为空。" : "Name is required.";
  }
  if (def?.singletonName && trimmed !== def.singletonName) {
    return locale === "zh"
      ? `该资源为命名空间单例，名称必须为 "${def.singletonName}"。`
      : `Per-namespace singleton resource; name must be "${def.singletonName}".`;
  }
  const maxLen = def?.maxNameLength ?? (def?.allowDotsInName ? 253 : 63);
  const pattern = def?.allowDotsInName
    ? /^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/
    : /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
  if (trimmed.length > maxLen || !pattern.test(trimmed)) {
    return locale === "zh"
      ? `名称需为 1–${maxLen} 位小写字母、数字${def?.allowDotsInName ? "、点号" : ""}或短横线，且以字母或数字开头和结尾。`
      : `Name must be 1–${maxLen} lowercase letters, digits${def?.allowDotsInName ? ", '.'" : ""} or '-', starting and ending with a letter or digit.`;
  }
  if (def?.forbidNameSuffix && trimmed.endsWith(def.forbidNameSuffix)) {
    return locale === "zh"
      ? `名称不能以 "${def.forbidNameSuffix}" 结尾。`
      : `Name cannot end with "${def.forbidNameSuffix}".`;
  }
  return undefined;
}

/** Build a clean flat kp-apiserver `/v1` REST JSON payload from guided form state. */
export function buildApiPayload(
  def: ResourceDef,
  name: string,
  workspace: string,
  values: Record<string, string | boolean>,
  locale: "en" | "zh" = "en",
): { payload?: Record<string, unknown>; error?: string } {
  const zh = locale === "zh";
  const trimmedName = name.trim();
  const nameError = validateName(trimmedName, locale, def);
  if (nameError) {
    return { error: nameError };
  }
  if (def.namespaced && !workspace.trim()) {
    return {
      error: zh
        ? `请选择工作空间：${def.kind} 为命名空间级资源。`
        : `Select a workspace: ${def.kind} is namespaced.`,
    };
  }

  const payload: Record<string, unknown> = {
    name: trimmedName,
    ...(def.extraSpecDefaults ? def.extraSpecDefaults(workspace.trim()) : {}),
  };

  for (const f of def.fields) {
    if (f.showWhen && !f.showWhen(values)) {
      continue;
    }
    const raw = values[f.path];
    if (f.type === "boolean") {
      if (raw === true || f.defaultValue === true) {
        setPath(payload, f.path, Boolean(raw));
      }
      continue;
    }
    const text = typeof raw === "string" ? raw.trim() : "";
    if (!text) {
      if (f.required) {
        return {
          error: zh ? `${f.label} 不能为空。` : `${f.label} is required.`,
        };
      }
      continue;
    }
    if (f.type === "number") {
      const n = Number(text);
      if (Number.isNaN(n)) {
        return {
          error: zh ? `${f.label} 必须为有效数字。` : `${f.label} must be a valid number.`,
        };
      }
      if (f.integer && !Number.isInteger(n)) {
        return {
          error: zh ? `${f.label} 必须为整数。` : `${f.label} must be an integer.`,
        };
      }
      if (f.min !== undefined && n < f.min) {
        return {
          error: zh ? `${f.label} 不能小于 ${f.min}。` : `${f.label} must be >= ${f.min}.`,
        };
      }
      if (f.max !== undefined && n > f.max) {
        return {
          error: zh ? `${f.label} 不能大于 ${f.max}。` : `${f.label} must be <= ${f.max}.`,
        };
      }
      setPath(payload, f.path, n);
    } else if (f.type === "csv") {
      const list = text
        .split(/[\n,]+/)
        .map((s) => s.trim())
        .filter(Boolean);
      if (list.length > 0) {
        setPath(payload, f.path, list);
      }
    } else if (f.type === "intcsv") {
      const parts = text
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      const nums = parts.map((s) => Number(s));
      if (parts.length === 0 || nums.some((n) => !Number.isInteger(n))) {
        return {
          error: zh
            ? `${f.label} 必须为逗号分隔的整数列表。`
            : `${f.label} must be a comma-separated list of integers.`,
        };
      }
      setPath(payload, f.path, nums);
    } else if (f.type === "argv") {
      const argv = parseArgv(text);
      if (argv.length === 0 && f.required) {
        return {
          error: zh ? `${f.label} 不能为空。` : `${f.label} is required.`,
        };
      }
      if (argv.length > 0) {
        setPath(payload, f.path, argv);
      }
    } else if (f.type === "json") {
      try {
        setPath(payload, f.path, JSON.parse(text) as unknown);
      } catch {
        return {
          error: zh ? `${f.label} 不是合法 JSON。` : `${f.label} must be valid JSON.`,
        };
      }
    } else {
      setPath(payload, f.path, text);
    }
  }

  if (def.id === "devboxoperations" && payload.type === "RestoreRootDisk" && !payload.snapshotName) {
    return {
      error: zh ? "RestoreRootDisk 操作必须指定快照名称 (snapshotName)。" : "Snapshot name is required for RestoreRootDisk.",
    };
  }
  if (def.id === "devboxcommits" && payload.rebaseDevBox === true && payload.consistency === "Freeze") {
    return {
      error: zh
        ? "一致性模式为 Freeze 时不能同时开启 Rebase。"
        : "rebaseDevBox cannot be enabled when consistency is Freeze.",
    };
  }
  if (
    def.id === "devboxcommits" &&
    payload.optimizeBaseLayers === true &&
    payload.compression !== undefined &&
    payload.compression !== "auto" &&
    payload.compression !== "zstd:chunked"
  ) {
    return {
      error: zh
        ? "优化基础镜像层 (optimizeBaseLayers) 要求压缩格式为 auto 或 zstd:chunked。"
        : "optimizeBaseLayers requires compression to be auto or zstd:chunked.",
    };
  }
  if (def.id === "fileservers" && payload.suspend === true && payload.alwaysOn === true) {
    return {
      error: zh
        ? "暂停服务 (suspend) 与常驻后端 (alwaysOn) 不能同时开启。"
        : "suspend and alwaysOn cannot both be true.",
    };
  }
  if (def.id === "trashedvolumes" && payload.restore === true && payload.purge === true) {
    return {
      error: zh
        ? "恢复 (restore) 与彻底清理 (purge) 不能同时开启。"
        : "restore and purge cannot both be true.",
    };
  }
  if (def.id === "egressproxies") {
    if (trimmedName === "platform" || trimmedName === "none") {
      return {
        error: zh
          ? `名称不能使用保留字 "${trimmedName}"。`
          : `Name cannot be reserved name "${trimmedName}".`,
      };
    }
    const hasWorkload = payload.workload !== undefined;
    const hasExternal = payload.external !== undefined;
    if (hasWorkload === hasExternal) {
      return {
        error: zh
          ? "托管代理工作负载 (workload) 与外部代理端点 (external) 必须二选一。"
          : "Specify exactly one of Managed workload (workload) or External endpoint (external).",
      };
    }
    if (payload.autoInject === true && payload.default !== true) {
      return {
        error: zh
          ? "仅当设为默认代理 (default=true) 时才可开启自动注入 (autoInject)。"
          : "autoInject may only be enabled when default is true.",
      };
    }
  }
  if (def.id === "instancetypes") {
    const gpuCount = typeof payload.gpu === "number" ? payload.gpu : 0;
    const hasModel = typeof payload.gpuModel === "string" && payload.gpuModel.trim() !== "";
    if (gpuCount > 0 && !hasModel) {
      return {
        error: zh ? "GPU 数量大于 0 时必须填写 GPU 型号 (gpuModel)。" : "GPU model is required when GPU count > 0.",
      };
    }
    if (gpuCount === 0 && hasModel) {
      return {
        error: zh ? "GPU 数量为 0 时不能填写 GPU 型号 (gpuModel)。" : "GPU model must be empty when GPU count is 0.",
      };
    }
  }

  return { payload };
}

/** Build a clean K8s manifest from guided form state. */
export function buildManifest(
  def: ResourceDef,
  name: string,
  workspace: string,
  values: Record<string, string | boolean>,
): { manifest?: Record<string, unknown>; error?: string } {
  const { payload, error } = buildApiPayload(def, name, workspace, values);
  if (error || !payload) {
    return { error };
  }
  const { name: objName, ...spec } = payload;
  const metadata: Record<string, unknown> = { name: objName };
  if (def.namespaced && workspace.trim()) {
    metadata.namespace = workspace.trim();
  }
  return {
    manifest: {
      apiVersion: def.apiVersion,
      kind: def.kind,
      metadata,
      spec,
    },
  };
}

export interface FormattedFlavorAvailability {
  tone: "ok" | "zero" | "muted";
  badge: string;
  disabled: boolean;
  hint?: string;
}

/**
 * Formats discrete InstanceType / ResourcePool startable capacity into
 * consistent three-state UI badges, disabled guards, and explanatory hints.
 */
export function formatFlavorAvailability(
  instAvail:
    | {
        startable: number;
        state?: string;
        reason?: string;
        reclaimableStartable?: number;
        quotaRemainingGPUs?: number;
        quotaCeilingGPUs?: number;
        freeGPU?: number;
      }
    | undefined,
  poolAvail: { startable: number; freeGPU?: number } | undefined,
  gpuCount: number,
  zh: boolean,
): FormattedFlavorAvailability | undefined {
  if (instAvail) {
    if (instAvail.state === "exceeds_quota") {
      const ceilingHint =
        instAvail.quotaCeilingGPUs !== undefined
          ? zh
            ? `单实例需 ${gpuCount} GPU，超出当前工作空间配额上限 (${instAvail.quotaCeilingGPUs} GPU)`
            : `Requires ${gpuCount} GPUs, above workspace ceiling (${instAvail.quotaCeilingGPUs} GPUs)`
          : instAvail.reason;
      return {
        tone: "muted",
        badge: zh ? "超出配额上限" : "Exceeds quota",
        disabled: true,
        hint: ceilingHint,
      };
    }
    if (instAvail.startable > 0) {
      const reclaim = instAvail.reclaimableStartable ?? 0;
      return {
        tone: "ok",
        badge: zh ? `可启动 ${instAvail.startable}` : `${instAvail.startable} startable`,
        disabled: false,
        hint:
          reclaim > 0
            ? zh
              ? `含 ${reclaim} 台可通过抢占低优 Spot 任务立即释放`
              : `Includes ${reclaim} via Spot preemption`
            : undefined,
      };
    }
    let hint = instAvail.reason;
    if (
      gpuCount > 0 &&
      instAvail.quotaRemainingGPUs !== undefined &&
      instAvail.quotaRemainingGPUs < gpuCount
    ) {
      hint = zh
        ? `工作空间当前剩余配额 ${instAvail.quotaRemainingGPUs} GPU，提交后将在队列等待配额释放`
        : `Workspace has ${instAvail.quotaRemainingGPUs} remaining GPUs; will queue`;
    } else if (gpuCount > 1 && (instAvail.freeGPU ?? 0) >= gpuCount) {
      hint = zh
        ? `集群共空闲 ${instAvail.freeGPU} GPU，但分散在不同节点，无单机连续 ${gpuCount} 卡槽位；提交后将在队列等待`
        : `${instAvail.freeGPU} free GPUs fragmented across nodes; will queue`;
    } else if (!hint) {
      hint = zh
        ? "当前无空闲槽位，提交后将在队列中排队等待"
        : "Cluster busy; workload will wait in queue";
    }
    return {
      tone: "zero",
      badge: zh ? "需排队" : "Queue required",
      disabled: false,
      hint,
    };
  }
  if (!poolAvail) {
    return undefined;
  }
  if (poolAvail.startable > 0) {
    return {
      tone: "ok",
      badge: zh ? `可启动 ${poolAvail.startable}` : `${poolAvail.startable} startable`,
      disabled: false,
    };
  }
  return {
    tone: "zero",
    badge: zh ? "需排队" : "Queue required",
    disabled: false,
  };
}

export const STORAGE_UNITS = ["Mi", "Gi", "Ti"] as const;
export type StorageUnit = (typeof STORAGE_UNITS)[number];

export interface StorageClassExpansionInfo {
  name: string;
  isDefault?: boolean;
  allowVolumeExpansion?: boolean;
}

const STORAGE_UNIT_BYTES: Record<string, number> = {
  "": 1,
  Ki: 1024,
  Mi: 1024 ** 2,
  Gi: 1024 ** 3,
  Ti: 1024 ** 4,
  Pi: 1024 ** 5,
  Ei: 1024 ** 6,
  k: 1000,
  M: 1000 ** 2,
  G: 1000 ** 3,
  T: 1000 ** 4,
  P: 1000 ** 5,
  E: 1000 ** 6,
};

const MIB = 1024 ** 2;
const GIB = 1024 ** 3;
const TIB = 1024 ** 4;
const MAX_PVC_BYTES = 1024 ** 5; // 1 PiB (stays within exact JS safe integers)

/**
 * Parses a positive Kubernetes storage ResourceQuantity string (e.g. "100Gi",
 * "2Ti", "512Mi", "50G") into bytes, or returns null when invalid / non-positive.
 */
export function parseStorageQuantityBytes(raw: unknown): number | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const m = trimmed.match(/^(\d+(?:\.\d+)?)(Ki|Mi|Gi|Ti|Pi|Ei|k|M|G|T|P|E)?$/);
  if (!m) return null;
  const num = Number(m[1]);
  const mult = STORAGE_UNIT_BYTES[m[2] ?? ""];
  if (!Number.isFinite(num) || num <= 0 || !mult) return null;
  const bytes = num * mult;
  if (!Number.isFinite(bytes) || bytes <= 0) return null;
  return bytes;
}

/**
 * Splits a Kubernetes storage quantity into an integer amount + unit pair for
 * the PVC expansion numeric input (`Mi` / `Gi` / `Ti`).
 */
export function splitStorageQuantity(raw: unknown): { amount: string; unit: StorageUnit } {
  if (typeof raw === "string") {
    const trimmed = raw.trim();
    const direct = trimmed.match(/^(\d+)(Mi|Gi|Ti)$/);
    if (direct) {
      return { amount: direct[1], unit: direct[2] as StorageUnit };
    }
  }
  const bytes = parseStorageQuantityBytes(raw);
  if (bytes === null) {
    return { amount: "", unit: "Gi" };
  }
  if (bytes >= TIB && bytes % TIB === 0) {
    return { amount: String(bytes / TIB), unit: "Ti" };
  }
  if (bytes >= GIB) {
    return { amount: String(Math.ceil(bytes / GIB)), unit: "Gi" };
  }
  return { amount: String(Math.max(1, Math.ceil(bytes / MIB))), unit: "Mi" };
}

/** Formats a positive byte increment concisely using binary Kubernetes units. */
export function formatStorageDelta(deltaBytes: number): string {
  if (!Number.isFinite(deltaBytes) || deltaBytes <= 0) return "0Gi";
  if (deltaBytes >= TIB && deltaBytes % TIB === 0) {
    return `${deltaBytes / TIB}Ti`;
  }
  if (deltaBytes >= GIB && deltaBytes % GIB === 0) {
    return `${deltaBytes / GIB}Gi`;
  }
  if (deltaBytes >= TIB) {
    return `${(deltaBytes / TIB).toFixed(deltaBytes >= 10 * TIB ? 1 : 2).replace(/\.?0+$/, "")}Ti`;
  }
  if (deltaBytes >= GIB) {
    return `${(deltaBytes / GIB).toFixed(deltaBytes >= 10 * GIB ? 1 : 2).replace(/\.?0+$/, "")}Gi`;
  }
  return `${Math.max(1, Math.round(deltaBytes / MIB))}Mi`;
}

/** Computes a quick-step target size from the current PVC size (`+50Gi`, `×2`, etc.). */
export function stepStorageQuantity(
  currentRaw: string,
  mode: { addGiB: number } | { multiply: number },
): { amount: string; unit: StorageUnit } {
  const currentBytes = parseStorageQuantityBytes(currentRaw) ?? 0;
  let nextBytes: number;
  if ("addGiB" in mode) {
    nextBytes = currentBytes + mode.addGiB * GIB;
  } else {
    nextBytes = Math.max(GIB, currentBytes * mode.multiply);
  }
  if (nextBytes >= TIB && nextBytes % TIB === 0) {
    return { amount: String(nextBytes / TIB), unit: "Ti" };
  }
  if (nextBytes >= GIB) {
    return { amount: String(Math.ceil(nextBytes / GIB)), unit: "Gi" };
  }
  return { amount: String(Math.max(1, Math.ceil(nextBytes / MIB))), unit: "Mi" };
}

export type PvcExpandValidation =
  | {
      ok: true;
      targetQuantity: string;
      targetBytes: number;
      currentBytes: number | null;
      deltaBytes: number | null;
      deltaLabel: string;
    }
  | { ok: false; error: string };

/**
 * Validates that a PVC expansion target is a positive integer quantity strictly
 * greater than the PVC's current capacity/request (Kubernetes forbids shrinking).
 */
export function validatePvcExpandTarget(
  currentRaw: string,
  amountStr: string,
  unit: StorageUnit,
  locale: "zh" | "en",
): PvcExpandValidation {
  const zh = locale === "zh";
  const trimmed = amountStr.trim();
  if (!trimmed) {
    return {
      ok: false,
      error: zh ? "请输入扩容后的目标容量。" : "Enter a target capacity.",
    };
  }
  if (!/^\d+$/.test(trimmed)) {
    return {
      ok: false,
      error: zh
        ? "请输入正整数容量（如需更细粒度，可将单位切换为 Gi 或 Mi）。"
        : "Enter a positive whole number (switch unit to Gi or Mi for finer granularity).",
    };
  }
  const n = Number(trimmed);
  if (!Number.isSafeInteger(n) || n <= 0) {
    return {
      ok: false,
      error: zh ? "目标容量必须为正整数。" : "Target capacity must be a positive integer.",
    };
  }
  const targetQuantity = `${n}${unit}`;
  const targetBytes = parseStorageQuantityBytes(targetQuantity);
  if (targetBytes === null || targetBytes > MAX_PVC_BYTES) {
    return {
      ok: false,
      error: zh ? "目标容量超出允许范围（最大 1Pi）。" : "Target capacity exceeds the maximum supported size (1Pi).",
    };
  }
  const currentBytes = parseStorageQuantityBytes(currentRaw);
  if (currentBytes !== null && targetBytes <= currentBytes) {
    return {
      ok: false,
      error: zh
        ? `目标容量必须大于当前容量 ${currentRaw}（存储卷不支持缩容）。`
        : `Target size must be larger than current size ${currentRaw} (volumes cannot be shrunk).`,
    };
  }
  const deltaBytes = currentBytes !== null ? targetBytes - currentBytes : null;
  return {
    ok: true,
    targetQuantity,
    targetBytes,
    currentBytes,
    deltaBytes,
    deltaLabel: deltaBytes !== null ? formatStorageDelta(deltaBytes) : targetQuantity,
  };
}

export interface PvcExpansionState {
  phase: string;
  storageClassName: string;
  requested: string;
  capacity: string;
  effectiveCurrent: string;
  allowVolumeExpansion: boolean | null;
  isResizing: boolean;
  isFileSystemResizePending: boolean;
  isPendingApply: boolean;
  canExpand: boolean;
  disabledReason?: { zh: string; en: string };
}

/**
 * Inspects a PersistentVolumeClaim manifest together with the curated
 * StorageClass catalog to determine expansion eligibility and live progress.
 */
export function getPvcExpansionState(
  obj: Record<string, unknown>,
  storageClasses?: StorageClassExpansionInfo[] | null,
): PvcExpansionState {
  const phase = phaseOf(obj);
  const storageClassName = String(getPath(obj, "spec.storageClassName") ?? "").trim();
  const requested = String(getPath(obj, "spec.resources.requests.storage") ?? "").trim();
  const capacity = String(getPath(obj, "status.capacity.storage") ?? "").trim();

  const requestedBytes = parseStorageQuantityBytes(requested);
  const capacityBytes = parseStorageQuantityBytes(capacity);
  let effectiveCurrent = requested || capacity;
  if (requestedBytes !== null && capacityBytes !== null) {
    effectiveCurrent = requestedBytes >= capacityBytes ? requested : capacity;
  }

  const matchedClass = storageClasses
    ? storageClassName
      ? storageClasses.find((sc) => sc.name === storageClassName)
      : storageClasses.find((sc) => sc.isDefault)
    : undefined;
  const allowVolumeExpansion = matchedClass ? Boolean(matchedClass.allowVolumeExpansion) : null;

  const rawConds = getPath(obj, "status.conditions");
  const conds = Array.isArray(rawConds)
    ? (rawConds as Array<{ type?: string; status?: string }>)
    : [];
  const isResizing = conds.some((c) => c?.type === "Resizing" && c?.status === "True");
  const isFileSystemResizePending = conds.some(
    (c) => c?.type === "FileSystemResizePending" && c?.status === "True",
  );
  const isPendingApply =
    requestedBytes !== null && capacityBytes !== null && requestedBytes > capacityBytes;

  let canExpand = true;
  let disabledReason: { zh: string; en: string } | undefined;
  if (phase && phase !== "Bound") {
    canExpand = false;
    disabledReason = {
      zh: `当前 PVC 状态为 ${phase}，仅已绑定 (Bound) 的存储卷支持扩容。`,
      en: `PVC is currently ${phase}; only Bound volumes can be expanded.`,
    };
  } else if (allowVolumeExpansion === false) {
    const scLabel = matchedClass?.name || storageClassName || "default";
    canExpand = false;
    disabledReason = {
      zh: `存储类「${scLabel}」未开启在线扩容 (allowVolumeExpansion=false)。`,
      en: `StorageClass "${scLabel}" does not enable volume expansion (allowVolumeExpansion=false).`,
    };
  }

  return {
    phase,
    storageClassName,
    requested,
    capacity,
    effectiveCurrent,
    allowVolumeExpansion,
    isResizing,
    isFileSystemResizePending,
    isPendingApply,
    canExpand,
    disabledReason,
  };
}

export interface PvcWorkloadConsumer {
  kind: "DevBox" | "TrainTask" | "InferenceDeployment" | "FileServer";
  resourceId: "devboxes" | "traintasks" | "inferencedeployments" | "fileservers";
  name: string;
  namespace: string;
  phase: string;
  mountPath?: string;
  readOnly?: boolean;
  note?: string;
}

/**
 * Extracts every namespace workload (DevBox, TrainTask, InferenceDeployment,
 * FileServer) referencing the given PersistentVolumeClaim name so the detail
 * page can render live mount consumers and pre-delete safety warnings.
 */
export function findPvcWorkloadConsumers(
  pvcName: string,
  sources: {
    devboxes?: Array<Record<string, unknown>>;
    traintasks?: Array<Record<string, unknown>>;
    inferencedeployments?: Array<Record<string, unknown>>;
    fileservers?: Array<Record<string, unknown>>;
  },
): PvcWorkloadConsumer[] {
  const target = pvcName.trim();
  if (!target) return [];
  const out: PvcWorkloadConsumer[] = [];
  const seen = new Set<string>();
  const push = (c: PvcWorkloadConsumer) => {
    const key = `${c.resourceId}/${c.name}/${c.mountPath ?? ""}`;
    if (seen.has(key)) return;
    seen.add(key);
    out.push(c);
  };

  const scanSpecVolumes = (
    items: Array<Record<string, unknown>> | undefined,
    kind: "DevBox" | "TrainTask" | "InferenceDeployment",
    resourceId: "devboxes" | "traintasks" | "inferencedeployments",
  ) => {
    for (const obj of items ?? []) {
      const m = metaOf(obj);
      const objNs = m.namespace ?? "";
      const ph = phaseOf(obj);
      if (kind === "DevBox") {
        if (target === `${m.name}-rootdisk`) {
          push({
            kind,
            resourceId,
            name: m.name,
            namespace: objNs,
            phase: ph,
            mountPath: "/",
            note: "rootDisk",
          });
        } else if (target === `${m.name}-docker`) {
          push({
            kind,
            resourceId,
            name: m.name,
            namespace: objNs,
            phase: ph,
            mountPath: "/var/lib/docker",
            note: "dockerDataDisk",
          });
        }
      }
      const rawVols = getPath(obj, "spec.volumes");
      if (Array.isArray(rawVols)) {
        for (const v of rawVols as Array<Record<string, unknown>>) {
          const claim = String(
            getPath(v, "persistentVolumeClaim.claimName") ?? v?.claimName ?? "",
          ).trim();
          if (claim !== target) continue;
          const ro =
            v?.readOnly === true || getPath(v, "persistentVolumeClaim.readOnly") === true;
          const roles = Array.isArray(v?.roles)
            ? (v.roles as unknown[]).map(String).filter(Boolean)
            : [];
          push({
            kind,
            resourceId,
            name: m.name,
            namespace: objNs,
            phase: ph,
            mountPath: typeof v?.mountPath === "string" ? v.mountPath : undefined,
            readOnly: ro,
            note: roles.length > 0 ? roles.join(", ") : undefined,
          });
        }
      }
      if (kind === "InferenceDeployment") {
        const modelClaim = String(
          getPath(obj, "spec.model.pvc.claimName") ??
            getPath(obj, "spec.modelSource.pvc.claimName") ??
            "",
        ).trim();
        if (modelClaim === target) {
          const mountPath = String(
            getPath(obj, "spec.model.mountPath") ??
              getPath(obj, "spec.modelSource.mountPath") ??
              "/models",
          );
          push({
            kind,
            resourceId,
            name: m.name,
            namespace: objNs,
            phase: ph,
            mountPath,
            readOnly: true,
            note: "model",
          });
        }
      }
    }
  };

  scanSpecVolumes(sources.devboxes, "DevBox", "devboxes");
  scanSpecVolumes(sources.traintasks, "TrainTask", "traintasks");
  scanSpecVolumes(sources.inferencedeployments, "InferenceDeployment", "inferencedeployments");

  for (const fsObj of sources.fileservers ?? []) {
    const m = metaOf(fsObj);
    const fsNs = m.namespace ?? "";
    const ph = phaseOf(fsObj);
    let matched = false;
    const rawMounts =
      (Array.isArray(getPath(fsObj, "spec.mounts"))
        ? (getPath(fsObj, "spec.mounts") as Array<Record<string, unknown>>)
        : null) ??
      (Array.isArray(getPath(fsObj, "spec.volumeMounts"))
        ? (getPath(fsObj, "spec.volumeMounts") as Array<Record<string, unknown>>)
        : null);
    if (rawMounts) {
      for (const rm of rawMounts) {
        const claim = String(rm?.claimName ?? "").trim();
        if (claim !== target) continue;
        matched = true;
        const mountName = String(rm?.name ?? claim).trim();
        push({
          kind: "FileServer",
          resourceId: "fileservers",
          name: m.name,
          namespace: fsNs,
          phase: ph,
          mountPath: `/${mountName}`,
          readOnly: rm?.readOnly === true,
        });
      }
    }
    if (!matched) {
      const statusVols = getPath(fsObj, "status.volumes");
      const specVols = getPath(fsObj, "spec.volumes");
      const list = [
        ...(Array.isArray(statusVols) ? statusVols : []),
        ...(Array.isArray(specVols) ? specVols : []),
      ]
        .map((v) => String(v ?? "").trim())
        .filter(Boolean);
      if (list.includes(target)) {
        push({
          kind: "FileServer",
          resourceId: "fileservers",
          name: m.name,
          namespace: fsNs,
          phase: ph,
          mountPath: `/${target}`,
        });
      }
    }
  }

  return out;
}

/** Formats Kubernetes PVC access modes into concise bilingual labels. */
export function formatPvcAccessMode(raw: unknown, locale: "zh" | "en"): string {
  const modes = Array.isArray(raw)
    ? raw.map((x) => String(x ?? "").trim()).filter(Boolean)
    : typeof raw === "string"
      ? raw.split(",").map((x) => x.trim()).filter(Boolean)
      : [];
  if (modes.length === 0) return "—";
  const zh = locale === "zh";
  return modes
    .map((mode) => {
      switch (mode) {
        case "ReadWriteOnce":
          return zh ? "RWO 单机读写" : "RWO";
        case "ReadWriteMany":
          return zh ? "RWX 多机共享" : "RWX";
        case "ReadOnlyMany":
          return zh ? "ROX 多机只读" : "ROX";
        case "ReadWriteOncePod":
          return zh ? "RWOP 单 Pod" : "RWOP";
        default:
          return mode;
      }
    })
    .join(" · ");
}

/** Formats a PVC size cell, showing `actual → requested` while expansion is syncing. */
export function formatPvcSizeSummary(obj: Record<string, unknown>): string {
  const capacity = String(getPath(obj, "status.capacity.storage") ?? "").trim();
  const requested = String(getPath(obj, "spec.resources.requests.storage") ?? "").trim();
  if (!capacity && !requested) return "—";
  if (!capacity) return requested;
  if (!requested) return capacity;
  const capB = parseStorageQuantityBytes(capacity);
  const reqB = parseStorageQuantityBytes(requested);
  if (capB !== null && reqB !== null && reqB > capB) {
    return `${capacity} → ${requested}`;
  }
  return capacity;
}

export interface PvcInventorySummary {
  total: number;
  bound: number;
  pending: number;
  terminating: number;
  resizing: number;
  totalBytes: number;
  totalLabel: string;
  quotaMaxBytes: number | null;
  quotaMaxLabel: string | null;
}

/** Summarizes PVC counts, total allocated storage, and optional workspace quota. */
export function summarizePvcInventory(
  items: Array<Record<string, unknown>>,
  workspaceSummary?: Record<string, unknown> | null,
): PvcInventorySummary {
  let bound = 0;
  let pending = 0;
  let terminating = 0;
  let resizing = 0;
  let totalBytes = 0;

  for (const obj of items) {
    const ph = phaseOf(obj);
    const meta = (obj.metadata ?? {}) as Record<string, unknown>;
    if (meta.deletionTimestamp) {
      terminating += 1;
    } else if (ph === "Bound") {
      bound += 1;
    } else if (ph === "Pending") {
      pending += 1;
    }
    const state = getPvcExpansionState(obj);
    if (state.isResizing || state.isFileSystemResizePending || state.isPendingApply) {
      resizing += 1;
    }
    const bytes = parseStorageQuantityBytes(state.effectiveCurrent);
    if (bytes !== null) {
      totalBytes += bytes;
    }
  }

  const maxStorageRaw = workspaceSummary
    ? getPath(workspaceSummary, "spec.quota.maxStorage")
    : undefined;
  const quotaMaxBytes = parseStorageQuantityBytes(maxStorageRaw);
  const quotaMaxLabel =
    quotaMaxBytes !== null
      ? typeof maxStorageRaw === "string" && maxStorageRaw.trim()
        ? maxStorageRaw.trim()
        : formatStorageDelta(quotaMaxBytes)
      : null;

  return {
    total: items.length,
    bound,
    pending,
    terminating,
    resizing,
    totalBytes,
    totalLabel: totalBytes > 0 ? formatStorageDelta(totalBytes) : "0Gi",
    quotaMaxBytes,
    quotaMaxLabel,
  };
}
