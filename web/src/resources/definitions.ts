/**
 * Declarative schema definitions for all 47 whitelisted resources in
 * `contracts/policy.go` (46 `*.scclabs.dev` CRDs + core `PersistentVolumeClaim`).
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
  { id: "network", label: "Network", subtitle: "ssh gateways, ssh routes, model routing" },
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
    tabs: ["traintasks", "traintaskgroups", "benchmarksuites"],
  },
  {
    id: "serving",
    category: "compute",
    visualId: "inferenceservices",
    defaultTab: "inferenceservices",
    tabs: ["inferenceservices"],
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
    tabs: ["workspaces", "resourcepools", "instancetypes"],
  },
  {
    id: "network",
    category: "network",
    visualId: "sshgateways",
    defaultTab: "sshgateways",
    tabs: ["sshgateways", "sshgatewayclasses", "sshroutes", "sshaccesspolicies", "sshreferencegrants"],
  },
  {
    id: "routing",
    category: "network",
    visualId: "modelroutes",
    defaultTab: "modelroutes",
    tabs: ["modelroutes", "lorabindings", "rolloutchannels", "tokenratelimitpolicies"],
  },
  {
    id: "management",
    category: "management",
    visualId: "workspaces",
    defaultTab: "workspaces",
    tabs: [
      "workspaces",
      "workspacetemplates",
      "namespaceaccesses",
      "namespacequotas",
      "namespacequeues",
      "namespacestorages",
      "namespacenetworks",
      "namespaceregistries",
      "namespaceobservabilities",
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
  | "sshgatewayclasses";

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
  if (Array.isArray(st.conditions)) {
    const readyCond =
      st.conditions.find((c) => c.type === "Ready") ??
      st.conditions.find((c) => c.type === "Accepted") ??
      st.conditions.find((c) => c.type === "Available");
    if (readyCond?.status === "True") return "Ready";
    if (readyCond?.status === "False") return "Degraded";
  }
  return "";
}

/**
 * Extracts normalized GPU & node capacity metrics from a `ResourcePool` CRD.
 * Supports `workspace.scclabs.dev` fields (`status.nodeSlots`,
 * `status.schedulableNodes`, `spec.gpusPerNode`, `status.hotSpareGPU`) as well
 * as direct `status.totalGPU` / `status.freeGPU` summaries.
 */
export function poolMetrics(obj: unknown): {
  totalGPU: number;
  freeGPU: number;
  allocatedGPU: number;
  totalNodes: number;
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
  const gpusPerNode = toNum(getPath(obj, "spec.gpusPerNode"));
  const schedNodes = toNum(
    getPath(obj, "status.schedulableNodes") ??
      getPath(obj, "status.totalNodes") ??
      getPath(obj, "status.healthyNodes") ??
      getPath(obj, "status.nodeCount"),
  );

  let slotTotalGPU = 0;
  let slotFreeGPU = 0;
  if (Array.isArray(slots) && slots.length > 0) {
    for (const raw of slots) {
      if (!raw || typeof raw !== "object") continue;
      const s = raw as Record<string, unknown>;
      const free = toNum(s.freeGPU);
      slotFreeGPU += free;
      slotTotalGPU += gpusPerNode > 0 ? gpusPerNode : free;
    }
  }

  const rawTotal = getPath(obj, "status.totalGPU") ?? getPath(obj, "status.totalGPUs");
  const rawFree = getPath(obj, "status.freeGPU") ?? getPath(obj, "status.availableGPUs");
  const rawAlloc = getPath(obj, "status.allocatedGPU");

  const totalNodes = schedNodes > 0 ? schedNodes : Array.isArray(slots) ? slots.length : 0;
  const totalGPU =
    rawTotal !== undefined && rawTotal !== null && rawTotal !== ""
      ? toNum(rawTotal)
      : slotTotalGPU > 0
        ? slotTotalGPU
        : totalNodes * gpusPerNode;
  const freeGPU =
    rawFree !== undefined && rawFree !== null && rawFree !== ""
      ? toNum(rawFree)
      : Array.isArray(slots) && slots.length > 0
        ? slotFreeGPU
        : toNum(getPath(obj, "status.hotSpareGPU"));
  const allocatedGPU =
    rawAlloc !== undefined && rawAlloc !== null && rawAlloc !== ""
      ? toNum(rawAlloc)
      : Math.max(0, totalGPU - freeGPU);

  return { totalGPU, freeGPU, allocatedGPU, totalNodes };
}

export const RESOURCES: ResourceDef[] = [
  // ==================== Workspace & Cluster Capacity (9) ====================
  {
    id: "workspaces",
    kind: "Workspace",
    singular: "workspace",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Workspaces",
    category: "management",
    namespaced: false,
    adminOnly: true,
    description:
      "Tenant isolation boundary owning a Kubernetes namespace, Kueue queues, quotas, network policy, and registry.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Namespace", mono: true, value: (o) => firstStr(o, "status.namespace", "spec.namespace") },
      { label: "Pools", mono: true, value: (o) => str(o, "spec.resourcePools") },
      { label: "Max GPUs", mono: true, value: (o) => str(o, "spec.quota.maxGPUs") },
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
        options: ["AllowAll", "Allowlist"],
        defaultValue: "AllowAll",
      },
      { path: "registry.enabled", label: "Provision Harbor project", type: "boolean", defaultValue: false },
      { path: "trashRetention", label: "Trash retention", type: "text", placeholder: "168h" },
      { path: "suspend", label: "Suspend all workloads", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "namespaceaccesses",
    kind: "NamespaceAccess",
    singular: "namespaceaccess",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Namespace access",
    category: "management",
    namespaced: false,
    adminOnly: true,
    description:
      "Declarative workspace user access: reconciles Tier-2 ServiceAccounts and RoleBindings (admin, runner, view).",
    columns: [
      { label: "Subjects", mono: true, value: (o) => countArr(o, "spec.subjects") },
      { label: "Accounts", mono: true, value: (o) => countArr(o, "status.accounts") },
      { label: "Delegate issuance", mono: true, value: (o) => (boolVal(o, "spec.delegateIssuance") ? "yes" : "no") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "delegateIssuance", label: "Delegate token issuance", type: "boolean", defaultValue: false },
      {
        path: "subjects",
        label: "Subjects (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"name":"alice","role":"runner"}]',
        placeholder: '[{"name":"alice","role":"admin"},{"name":"bob","role":"runner"}]',
      },
    ],
  },
  {
    id: "namespacequotas",
    kind: "NamespaceQuota",
    singular: "namespacequota",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Namespace quotas",
    category: "management",
    namespaced: false,
    adminOnly: true,
    description:
      "Standalone namespace ResourceQuota, LimitRange, and freeze controller for namespaces with or without a Workspace.",
    columns: [
      { label: "Max GPUs", mono: true, value: (o) => str(o, "spec.quota.maxGPUs") },
      { label: "CPU", mono: true, value: (o) => str(o, "spec.quota.maxCPU") },
      { label: "Memory", mono: true, value: (o) => str(o, "spec.quota.maxMemory") },
      { label: "Max storage", mono: true, value: (o) => str(o, "spec.quota.maxStorage") },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
    ],
    fields: [
      { path: "quota.maxGPUs", label: "Max GPUs", type: "number", min: 0, integer: true },
      { path: "quota.maxCPU", label: "CPU (e.g. 128)", type: "text", placeholder: "64" },
      { path: "quota.maxMemory", label: "Memory (e.g. 1024Gi)", type: "text", placeholder: "256Gi" },
      { path: "quota.maxStorage", label: "Max storage", type: "text", placeholder: "1Ti" },
      { path: "quota.maxPods", label: "Max pods", type: "number", min: 0, integer: true },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "namespacequeues",
    kind: "NamespaceQueue",
    singular: "namespacequeue",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Namespace queues",
    category: "management",
    namespaced: false,
    adminOnly: true,
    description:
      "Standalone namespace Kueue queues, ResourcePool allowlist, and default queue/instance-type projection.",
    columns: [
      { label: "Default queue", mono: true, value: (o) => firstStr(o, "status.localQueue", "spec.defaultQueue") },
      { label: "Default flavor", mono: true, value: (o) => str(o, "spec.defaultInstanceType") },
      { label: "Pools", mono: true, value: (o) => str(o, "spec.resourcePools") },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
    ],
    fields: [
      {
        path: "defaultQueue",
        label: "Default queue",
        type: "select",
        options: ["ondemand", "spot"],
        defaultValue: "ondemand",
      },
      { path: "defaultInstanceType", label: "Default instance type", type: "text", placeholder: "gpu-5090-1x" },
      {
        path: "instanceTypePolicy",
        label: "Instance type policy",
        type: "select",
        options: ["Optional", "Strict"],
        defaultValue: "Optional",
      },
      { path: "resourcePools", label: "Resource pools (CSV)", type: "csv", placeholder: "pool-5090, pool-cpu" },
      { path: "ondemandEnabled", label: "Enable OnDemand queue", type: "boolean", defaultValue: true },
      { path: "spot.enabled", label: "Enable Spot queue", type: "boolean", defaultValue: true },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "namespacenetworks",
    kind: "NamespaceNetwork",
    singular: "namespacenetwork",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Namespace networks",
    category: "management",
    namespaced: false,
    adminOnly: true,
    description:
      "Standalone namespace NetworkPolicy and Cilium FQDN egress allowlist policy.",
    columns: [
      { label: "Cross-WS isolation", mono: true, value: (o) => (boolVal(o, "spec.isolateCrossWorkspace") ? "yes" : "no") },
      { label: "Egress mode", mono: true, value: (o) => str(o, "spec.egressMode") },
      { label: "Allow CIDRs", mono: true, value: (o) => str(o, "spec.egressAllowCIDRs") },
      { label: "Domains", mono: true, value: (o) => str(o, "spec.egressAllowDomains") },
    ],
    fields: [
      { path: "isolateCrossWorkspace", label: "Isolate cross-workspace traffic", type: "boolean", defaultValue: true },
      {
        path: "egressMode",
        label: "Egress mode",
        type: "select",
        options: ["AllowAll", "Allowlist"],
        defaultValue: "AllowAll",
      },
      { path: "egressAllowCIDRs", label: "Egress allowlist (CSV)", type: "csv", placeholder: "10.0.0.0/8, 1.1.1.1/32" },
      { path: "egressAllowDomains", label: "Domains (CSV)", type: "csv", placeholder: "*.huggingface.co, pypi.org" },
    ],
  },
  {
    id: "namespaceregistries",
    kind: "NamespaceRegistry",
    singular: "namespaceregistry",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Namespace registries",
    category: "management",
    namespaced: true,
    adminOnly: true,
    description:
      "Per-namespace Harbor OCI registry project, pull secret, and optional push credentials.",
    columns: [
      { label: "OCI prefix", mono: true, value: (o) => str(o, "status.ociPrefix") },
      { label: "Push secret", mono: true, value: (o) => str(o, "spec.pushSecret") },
      { label: "Deletion policy", mono: true, value: (o) => str(o, "spec.deletionPolicy") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "attachToDefaultSA", label: "Attach pull secret to default SA", type: "boolean", defaultValue: true },
      {
        path: "pushSecret",
        label: "Push secret mode",
        type: "select",
        options: ["None", "SameNamespace"],
        defaultValue: "None",
      },
      {
        path: "deletionPolicy",
        label: "Deletion policy",
        type: "select",
        options: ["Retain", "Delete"],
        defaultValue: "Retain",
      },
    ],
  },
  {
    id: "namespaceobservabilities",
    kind: "NamespaceObservability",
    singular: "namespaceobservability",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Namespace observability",
    category: "management",
    namespaced: true,
    adminOnly: true,
    description:
      "Per-namespace Prometheus/VictoriaMetrics query endpoint and Managed Grafana role/credential projection.",
    columns: [
      { label: "Metrics URL", mono: true, value: (o) => str(o, "status.metricsURL") },
      { label: "Grafana URL", mono: true, value: (o) => str(o, "status.grafanaURL") },
      { label: "Secret", mono: true, value: (o) => str(o, "status.credentialsSecret") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      {
        path: "grafanaRole",
        label: "Grafana default role",
        type: "select",
        options: ["Viewer", "Editor"],
        defaultValue: "Viewer",
      },
      { path: "rotateID", label: "Credential rotate ID", type: "text", placeholder: "2026-12-06" },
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
    description: "Node pools grouping CPU or GPU capacity with provisioning tier (ondemand, tidal, iaas-spot) and hot spare.",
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
      { path: "rootDisk.storageClassName", label: "Storage class", type: "text", placeholder: "block-nvme" },
      { path: "shmSizePercent", label: "Shared memory %", type: "number", min: 1, max: 100, integer: true },
      { path: "lifecycle.idleShutdownMinutes", label: "Idle shutdown (min)", type: "number", min: 0, integer: true },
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
      { path: "compression", label: "Compression", type: "select", options: ["zstd", "gzip", "zstd:chunked"], defaultValue: "zstd" },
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
    description: "One-shot imperative DevBox maintenance operation: Restart, ResetRootDisk, or Rebase.",
    columns: [
      { label: "DevBox", mono: true, value: (o) => str(o, "spec.devBoxName") },
      { label: "Type", mono: true, value: (o) => str(o, "spec.type") },
      { label: "Image", mono: true, value: (o) => str(o, "spec.targetImage") },
    ],
    fields: [
      { path: "devBoxName", label: "DevBox name", type: "text", required: true },
      {
        path: "type",
        label: "Operation",
        type: "select",
        required: true,
        options: ["Restart", "ResetRootDisk", "Rebase"],
        defaultValue: "Restart",
      },
      {
        path: "targetImage",
        label: "Target image",
        type: "text",
        required: true,
        placeholder: "registry.example.com/team-a/base:v2",
        showWhen: (v) => v.type === "Rebase",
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

  // ==================== TrainJob (3) ====================
  {
    id: "traintasks",
    kind: "TrainTask",
    singular: "traintask",
    apiVersion: "trainjob.scclabs.dev/v1alpha1",
    label: "Training jobs",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    hasExec: true,
    hasDiagnose: true,
    description: "Distributed PyTorch training job backed by Kubeflow Trainer v2 and Kueue gang scheduling.",
    columns: [
      { label: "Workers", mono: true, value: (o) => firstStr(o, "spec.workers") },
      { label: "Flavor", mono: true, value: (o) => firstStr(o, "spec.instanceTypeRef") },
      {
        label: "Queue",
        mono: true,
        value: (o) =>
          String(
            metaOf(o).labels?.["kueue.x-k8s.io/queue-name"] ??
              getPath(o, "spec.queueName") ??
              "—",
          ),
      },
      { label: "Image", mono: true, value: (o) => str(o, "spec.image") },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
    ],
    fields: [
      { path: "image", label: "Image", type: "text", required: true, placeholder: "nvcr.io/nvidia/pytorch:24.10-py3" },
      { path: "command", label: "Command", type: "argv", required: true, placeholder: "torchrun train.py --epochs 10" },
      { path: "workers", label: "Workers", type: "number", min: 1, integer: true, defaultValue: 1 },
      { path: "instanceTypeRef", label: "Instance type", type: "lookup", lookup: "instancetypes" },
      { path: "workingDir", label: "Working directory", type: "text", placeholder: "/workspace" },
      { path: "description", label: "Description", type: "textarea" },
      { path: "rdma", label: "RDMA", type: "boolean", defaultValue: false },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "traintaskgroups",
    kind: "TrainTaskGroup",
    singular: "traintaskgroup",
    apiVersion: "trainjob.scclabs.dev/v1alpha1",
    label: "Train task groups",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    hasExec: true,
    hasDiagnose: true,
    description: "Batch hyperparameter sweep or multi-run TrainTask group with bounded concurrency.",
    columns: [
      { label: "Max parallel", mono: true, value: (o) => firstStr(o, "spec.maxParallelism") },
      {
        label: "Jobs",
        mono: true,
        value: (o) =>
          `${firstStr(o, "status.succeededTasks")}/${firstStr(o, "status.totalTasks")} (run ${firstStr(o, "status.runningTasks")})`,
      },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
    ],
    fields: [
      { path: "maxParallelism", label: "Max parallelism", type: "number", min: 1, integer: true, defaultValue: 2 },
      {
        path: "template",
        label: "Template (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"image":"nvcr.io/nvidia/pytorch:24.10-py3","command":["python3","train.py"],"workers":1}',
      },
      {
        path: "sweep",
        label: "Sweep (JSON)",
        type: "json",
        defaultValue: '{"envKeys":["LR"],"values":{"LR":["1e-4","5e-5"]}}',
      },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "benchmarksuites",
    kind: "BenchmarkSuite",
    singular: "benchmarksuite",
    apiVersion: "trainjob.scclabs.dev/v1alpha1",
    label: "Benchmarks",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    hasExec: true,
    hasDiagnose: true,
    description: "Sequential multi-scale cluster benchmark suite sweeping across worker counts.",
    columns: [
      { label: "Ladder", mono: true, value: (o) => str(o, "spec.workerCounts") },
      {
        label: "Step",
        mono: true,
        value: (o) => {
          const results = getPath(o, "status.results");
          const ladder = getPath(o, "spec.workerCounts");
          const done = Array.isArray(results) ? results.length : "—";
          const total = Array.isArray(ladder) ? ladder.length : "—";
          return `${done}/${total}`;
        },
      },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
    ],
    fields: [
      { path: "workerCounts", label: "Worker counts (CSV)", type: "intcsv", required: true, defaultValue: "1,2,4" },
      {
        path: "template",
        label: "Template (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"image":"nvcr.io/nvidia/pytorch:24.10-py3","command":["torchrun","bench.py"]}',
      },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
    ],
  },

  // ==================== Inference & AI Gateway (5) ====================
  {
    id: "inferenceservices",
    kind: "InferenceService",
    singular: "inferenceservice",
    apiVersion: "infer.scclabs.dev/v1alpha1",
    label: "Inference services",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    hasExec: true,
    hasDiagnose: true,
    description: "Distributed LLM serving (vLLM / SGLang / Triton) with SingleNode, MultiNodeTPPP, and PDDisaggregated topologies.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Engine", mono: true, value: (o) => str(o, "spec.engine.type") },
      { label: "Mode", mono: true, value: (o) => str(o, "spec.topology.mode") },
      {
        label: "Replicas",
        mono: true,
        value: (o) => `${firstStr(o, "status.readyReplicas")}/${firstStr(o, "spec.topology.replicas")}`,
      },
      { label: "Endpoint", mono: true, value: (o) => firstStr(o, "status.eppServiceEndpoint", "status.endpoint", "status.inferencePoolName") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text" },
      { path: "desiredState", label: "Desired state", type: "select", options: ["Running", "Stopped"], defaultValue: "Running" },
      { path: "instanceTypeRef", label: "Instance type", type: "lookup", lookup: "instancetypes" },
      {
        path: "poolMode",
        label: "Pool mode",
        type: "select",
        options: ["DedicatedTenant", "PublicMaaS", "SharedMultiLoRA", "RLRollout"],
        defaultValue: "DedicatedTenant",
      },
      {
        path: "engine",
        label: "Engine (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"type":"vllm","image":"vllm/vllm-openai:latest"}',
      },
      {
        path: "modelRef",
        label: "Model reference (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"name":"qwen3-8b","mountPath":"/models"}',
      },
      {
        path: "topology",
        label: "Topology (JSON)",
        type: "json",
        defaultValue: '{"mode":"SingleNode","replicas":1,"tensorParallelSize":1}',
      },
    ],
  },
  {
    id: "modelroutes",
    kind: "ModelRoute",
    singular: "modelroute",
    apiVersion: "infer.scclabs.dev/v1alpha1",
    label: "Model routes",
    category: "network",
    namespaced: true,
    description: "Routes an OpenAI model name across weighted InferenceService backends with Public or TenantPrivate visibility.",
    columns: [
      { label: "Model", mono: true, value: (o) => str(o, "spec.modelName") },
      { label: "Visibility", mono: true, value: (o) => str(o, "spec.visibility") },
      { label: "Endpoint", mono: true, value: (o) => firstStr(o, "status.httpRouteName", "status.externalEndpoint", "status.clusterEndpoint") },
    ],
    fields: [
      { path: "modelName", label: "Model name", type: "text", required: true, placeholder: "qwen3-32b" },
      { path: "visibility", label: "Visibility", type: "select", options: ["TenantPrivate", "Public"], defaultValue: "TenantPrivate" },
      {
        path: "backends",
        label: "Backends (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"serviceRef":{"name":"qwen3-svc"},"weight":100}]',
      },
    ],
  },
  {
    id: "lorabindings",
    kind: "LoRABinding",
    singular: "lorabinding",
    apiVersion: "infer.scclabs.dev/v1alpha1",
    label: "LoRA bindings",
    category: "network",
    namespaced: true,
    description: "Hot-loads a LoRAAdapter ClusterModel onto a running base InferenceService without restarting GPUs.",
    columns: [
      { label: "Exposed model", mono: true, value: (o) => str(o, "spec.exposedModelName") },
      { label: "Adapter", mono: true, value: (o) => str(o, "spec.adapterArtifactRef.name") },
      { label: "Base service", mono: true, value: (o) => str(o, "spec.targetBaseServiceRef.name") },
    ],
    fields: [
      { path: "exposedModelName", label: "Exposed model name", type: "text", required: true },
      {
        path: "adapterArtifactRef",
        label: "Adapter artifact (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"name":"my-lora-adapter"}',
      },
      {
        path: "targetBaseServiceRef",
        label: "Base service (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"name":"qwen3-base"}',
      },
    ],
  },
  {
    id: "rolloutchannels",
    kind: "RolloutChannel",
    singular: "rolloutchannel",
    apiVersion: "infer.scclabs.dev/v1alpha1",
    label: "Rollout channels",
    category: "network",
    namespaced: true,
    description: "RDMA weight-sync channel pairing a TrainTask with a rollout InferenceService for online RL.",
    columns: [
      { label: "Train task", mono: true, value: (o) => str(o, "spec.trainTaskRef.name") },
      { label: "Service", mono: true, value: (o) => str(o, "spec.rolloutServiceRef.name") },
      { label: "Protocol", mono: true, value: (o) => str(o, "spec.transport.protocol") },
      { label: "Step", mono: true, value: (o) => firstStr(o, "status.activePolicyVersion", "status.totalSyncCount") },
    ],
    fields: [
      { path: "trainTaskRef", label: "Train task (JSON)", type: "json", required: true, defaultValue: '{"name":"rl-train"}' },
      { path: "rolloutServiceRef", label: "Rollout service (JSON)", type: "json", required: true, defaultValue: '{"name":"rl-rollout"}' },
      { path: "transport", label: "Transport (JSON)", type: "json", defaultValue: '{"protocol":"nccl-rdma"}' },
    ],
  },
  {
    id: "tokenratelimitpolicies",
    kind: "TokenRateLimitPolicy",
    singular: "tokenratelimitpolicy",
    apiVersion: "infer.scclabs.dev/v1alpha1",
    label: "Token rate limits",
    category: "network",
    namespaced: true,
    adminOnly: true,
    description: "Per-user input/output token and request-per-minute rate limit tiers enforced at the inference gateway.",
    columns: [
      { label: "Default tier", mono: true, value: (o) => str(o, "spec.defaultTier") },
      { label: "Tiers", mono: true, value: (o) => countArr(o, "spec.tiers") },
      { label: "Gateway", mono: true, value: (o) => str(o, "spec.targetGatewayRef.name") },
    ],
    fields: [
      {
        path: "targetGatewayRef",
        label: "Target gateway (JSON)",
        type: "json",
        required: true,
        defaultValue: '{"name":"default"}',
      },
      { path: "defaultTier", label: "Default tier", type: "text", required: true, defaultValue: "standard" },
      {
        path: "tiers",
        label: "Tiers (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"name":"standard","limitsPerUser":{"tokensPerMinute":100000,"requestsPerMinute":60}}]',
      },
    ],
  },

  // ==================== Models & Datasets (4) ====================
  {
    id: "clustermodels",
    kind: "ClusterModel",
    singular: "clustermodel",
    apiVersion: "modelhub.scclabs.dev/v1alpha1",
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
    apiVersion: "modelhub.scclabs.dev/v1alpha1",
    label: "Cluster model pools",
    category: "assets",
    namespaced: false,
    adminOnly: true,
    description: "Shared read-only CSI/NFS storage root projected into tenant namespaces for ClusterModels.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Purpose", mono: true, value: (o) => str(o, "spec.purpose") },
      { label: "Capacity", mono: true, value: (o) => str(o, "spec.capacity") },
      { label: "Projected", mono: true, value: (o) => str(o, "status.projectedNamespaces") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text" },
      { path: "purpose", label: "Purpose", type: "select", options: ["Public"], defaultValue: "Public" },
      { path: "capacity", label: "Capacity", type: "text", required: true, defaultValue: "10Ti", placeholder: "10Ti" },
      { path: "storageClassName", label: "Storage class", type: "text", defaultValue: "modelhub-static" },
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
    description: "Shared read-only CSI/NFS storage root projected into tenant namespaces for ClusterDatasets.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Purpose", mono: true, value: (o) => str(o, "spec.purpose") },
      { label: "Capacity", mono: true, value: (o) => str(o, "spec.capacity") },
      { label: "Projected", mono: true, value: (o) => str(o, "status.projectedNamespaces") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text" },
      { path: "purpose", label: "Purpose", type: "select", options: ["Public"], defaultValue: "Public" },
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
    description: "Namespace PersistentVolumeClaims with `:diagnose` and on-demand `:file-session` WebDAV browsing.",
    columns: [
      { label: "Storage class", mono: true, value: (o) => str(o, "spec.storageClassName") },
      { label: "Size", mono: true, value: (o) => firstStr(o, "status.capacity.storage", "spec.resources.requests.storage") },
      { label: "Access", mono: true, value: (o) => str(o, "spec.accessModes") },
    ],
    fields: [
      { path: "storageClassName", label: "Storage class", type: "text", placeholder: "ceph-fs" },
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
      { label: "Expires", mono: true, value: (o) => str(o, "spec.expireAt") },
    ],
    fields: [
      { path: "claimName", label: "Original claim name", type: "text", required: true },
      { path: "volumeName", label: "PV name", type: "text", required: true },
      { path: "capacity", label: "Capacity", type: "text", required: true, defaultValue: "100Gi", placeholder: "100Gi" },
      { path: "accessModes", label: "Access modes (CSV)", type: "csv", required: true, defaultValue: "ReadWriteOnce", placeholder: "ReadWriteOnce" },
      { path: "storageClassName", label: "Storage class", type: "text" },
      { path: "trashedAt", label: "Trashed at (RFC3339)", type: "text", required: true, defaultValue: "2026-01-01T00:00:00Z" },
      { path: "expireAt", label: "Expires at (RFC3339)", type: "text", required: true, defaultValue: "2026-01-08T00:00:00Z" },
      { path: "restore", label: "Restore immediately", type: "boolean", defaultValue: false },
      { path: "restoreClaimName", label: "Restore as claim name", type: "text" },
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
    description: "On-demand dufs HTTP/WebDAV file server mounting namespace PVCs with idle auto-sleep.",
    columns: [
      { label: "Auth", mono: true, value: (o) => str(o, "spec.authMode") },
      { label: "Idle timeout", mono: true, value: (o) => str(o, "spec.idleTimeout") },
      { label: "Endpoint", mono: true, value: (o) => str(o, "status.url") },
    ],
    fields: [
      { path: "authMode", label: "Auth mode", type: "select", options: ["External", "Basic"], defaultValue: "External" },
      { path: "idleTimeout", label: "Idle timeout", type: "text", defaultValue: "30m", placeholder: "30m" },
      { path: "volumes", label: "Volumes (CSV)", type: "csv", placeholder: "shared, datasets" },
      { path: "volumeMounts", label: "Volume mounts (JSON)", type: "json", placeholder: '[{"name":"data","claimName":"shared"}]' },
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
    description: "sshpiper-based SSH reverse proxy gateway reconciling Deployment, Service, and host keys.",
    columns: [
      { label: "Class", mono: true, value: (o) => str(o, "spec.gatewayClassName") },
      { label: "Service", mono: true, value: (o) => str(o, "spec.serviceType") },
      { label: "Host", mono: true, value: (o) => firstStr(o, "spec.externalHost", "status.addresses") },
    ],
    fields: [
      { path: "gatewayClassName", label: "Gateway class", type: "lookup", lookup: "sshgatewayclasses", required: true, defaultValue: "sshgw" },
      { path: "listeners", label: "Listeners (JSON)", type: "json", required: true, defaultValue: '[{"name":"ssh","port":2222}]' },
      { path: "serviceType", label: "Service type", type: "select", options: ["LoadBalancer", "NodePort", "ClusterIP"], defaultValue: "LoadBalancer" },
      { path: "externalHost", label: "External host", type: "text", placeholder: "ssh.example.com" },
      { path: "externalTrafficPolicy", label: "External traffic policy", type: "select", options: ["Local", "Cluster"], defaultValue: "Local" },
      { path: "loadBalancerSourceRanges", label: "LoadBalancer source ranges (CSV)", type: "csv" },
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
    ],
  },

  // ==================== Metering (2, read-only) ====================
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
          if (sec !== "—") return `${sec}s`;
          return str(o, "status.runningHours");
        },
      },
      { label: "Window start", mono: true, value: (o) => firstStr(o, "spec.windowStart", "spec.timeRange.startTime") },
      { label: "Window end", mono: true, value: (o) => firstStr(o, "spec.windowEnd", "spec.timeRange.endTime") },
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
    description: "Metering rule: which resources are measured, at what interval, for how long.",
    columns: [
      { label: "Resource types", mono: true, value: (o) => firstStr(o, "spec.selector.resourceTypes", "spec.resources") },
      { label: "Namespaces", mono: true, value: (o) => str(o, "status.observedNamespaces") },
      { label: "Window", mono: true, value: (o) => str(o, "spec.windowDuration") },
      { label: "Interval", mono: true, value: (o) => str(o, "spec.collectionInterval") },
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
      { label: "Active", mono: true, value: (o) => str(o, "status.activeSeconds") },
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
      { label: "Phase", value: (o) => str(o, "status.phase") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "Fine-tune Corpus" },
      { path: "poolRef", label: "Dataset pool", type: "lookup", lookup: "clusterdatasetpools", required: true },
      { path: "defaultVersion", label: "Default version", type: "text", placeholder: "v1" },
      {
        path: "versions",
        label: "Versions (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"version":"v1","state":"Ready"}]',
      },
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
    ],
  },
  {
    id: "models",
    kind: "Model",
    singular: "model",
    apiVersion: "modelhub.scclabs.dev/v1alpha1",
    label: "Models",
    category: "assets",
    namespaced: true,
    description: "Tenant-managed private model or LoRA adapter registered in a namespace.",
    columns: [
      { label: "Pool", mono: true, value: (o) => str(o, "spec.poolRef") },
      { label: "Category", value: (o) => str(o, "spec.category") },
      { label: "Version", mono: true, value: (o) => str(o, "spec.defaultVersion") },
      { label: "Phase", value: (o) => str(o, "status.phase") },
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
      { path: "defaultVersion", label: "Default version", type: "text", placeholder: "v1.0" },
      {
        path: "versions",
        label: "Versions (JSON)",
        type: "json",
        required: true,
        defaultValue: '[{"version":"v1.0","state":"Ready"}]',
      },
    ],
  },
  {
    id: "modelsyncjobs",
    kind: "ModelSyncJob",
    singular: "modelsyncjob",
    apiVersion: "modelhub.scclabs.dev/v1alpha1",
    label: "Model sync jobs",
    category: "assets",
    namespaced: true,
    adminOnly: true,
    description: "Declaratively downloads and publishes a model version into a ClusterModelPool.",
    columns: [
      { label: "Model", mono: true, value: (o) => str(o, "spec.modelName") },
      { label: "Version", mono: true, value: (o) => str(o, "spec.version") },
      { label: "Provider", value: (o) => str(o, "spec.source.provider") },
      { label: "Phase", value: (o) => str(o, "status.phase") },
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
    apiVersion: "modelhub.scclabs.dev/v1alpha1",
    label: "Model warmups",
    category: "assets",
    namespaced: false,
    adminOnly: true,
    description: "Pre-reads a ClusterModel version into node page cache or CSI client cache.",
    columns: [
      { label: "Model", mono: true, value: (o) => str(o, "spec.modelRef.name") },
      { label: "Version", mono: true, value: (o) => str(o, "spec.modelRef.version") },
      { label: "Namespace", mono: true, value: (o) => str(o, "spec.namespace") },
      { label: "Phase", value: (o) => str(o, "status.phase") },
    ],
    fields: [
      { path: "namespace", label: "Target namespace", type: "text", required: true, defaultValue: "kubeport-system" },
      { path: "mode", label: "Mode", type: "select", options: ["PageCache", "CustomCommand"], defaultValue: "PageCache" },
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
      { label: "Namespaces", mono: true, value: (o) => str(o, "spec.namespaces") },
      { label: "Phase", value: (o) => str(o, "status.phase") },
    ],
    fields: [
      { path: "namespaces", label: "Namespaces (CSV)", type: "csv", placeholder: "team-a, team-b" },
      { path: "grafana.defaultRole", label: "Grafana default role", type: "select", options: ["Viewer", "Editor"], defaultValue: "Viewer" },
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
      { label: "Phase", value: (o) => str(o, "status.phase") },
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
      { label: "Phase", value: (o) => str(o, "status.phase") },
    ],
    fields: [
      { path: "mode", label: "Mode", type: "select", options: ["AllowList", "DenyOnly"], defaultValue: "AllowList" },
      {
        path: "allowedCIDRs",
        label: "Allowed CIDRs (JSON)",
        type: "json",
        defaultValue: '[{"cidr":"10.0.0.0/8","comment":"Corporate VPN"}]',
      },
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
    id: "namespacestorages",
    kind: "NamespaceStorage",
    singular: "namespacestorage",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Namespace storages",
    category: "management",
    namespaced: false,
    adminOnly: true,
    description: "Declares persistent volumes and read-only shared datasets for a workspace namespace.",
    columns: [
      { label: "Storage pools", mono: true, value: (o) => str(o, "spec.storagePools") },
      { label: "Phase", value: (o) => str(o, "status.phase") },
    ],
    fields: [
      { path: "storagePools", label: "Storage pools (CSV)", type: "csv", placeholder: "ceph-fs" },
      {
        path: "volumes",
        label: "Volumes (JSON)",
        type: "json",
        defaultValue: '[{"name":"shared-work","size":"100Gi","storageClassName":"ceph-fs","accessMode":"ReadWriteMany"}]',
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
 * validateName checks a resource name against the DNS-1123 subdomain rule
 * every CRD applies, so the drawer can flag a bad name before the round trip.
 */
export function validateName(name: string, locale: "en" | "zh" = "en"): string | undefined {
  const trimmed = name.trim();
  if (!trimmed) {
    return locale === "zh" ? "名称不能为空。" : "Name is required.";
  }
  if (trimmed.length > 63 || !/^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(trimmed)) {
    return locale === "zh"
      ? "名称需为 1–63 位小写字母、数字或短横线，且以字母或数字开头和结尾。"
      : "Name must be 1–63 lowercase letters, digits or '-', starting and ending with a letter or digit.";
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
  const nameError = validateName(trimmedName, locale);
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
