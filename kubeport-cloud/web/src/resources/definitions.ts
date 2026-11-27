/**
 * Declarative schema definitions for all 32 single-cluster KubePort CRDs.
 *
 * Keeping all 32 resource schemas in one typed table guarantees that every
 * kind registered in `pkg/kinds/kinds.go` has consistent listing columns,
 * guided create forms, full JSON manifest templates, lifecycle actions, and
 * log support without duplicating boilerplate across views.
 */

export type ResourceCategory =
  | "compute"
  | "experiments"
  | "assets"
  | "resources"
  | "network"
  | "management";

export const CATEGORIES: Array<{
  id: ResourceCategory;
  label: string;
  subtitle: string;
  beta?: boolean;
}> = [
  { id: "compute", label: "Workloads", subtitle: "devboxes, custom jobs, online serving" },
  { id: "experiments", label: "Experimental", subtitle: "reinforcement learning, ai sandboxes", beta: true },
  { id: "assets", label: "Assets", subtitle: "image registry, models, datasets, storage" },
  { id: "resources", label: "Resources", subtitle: "queues, resource groups, workspaces" },
  { id: "network", label: "Network", subtitle: "ssh gateway, http gateway api, network access lists" },
  { id: "management", label: "Management", subtitle: "workspaces, users, metering, global config" },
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
    id: "training",
    category: "compute",
    visualId: "trainjobs",
    defaultTab: "trainjobs",
    tabs: ["trainjobs", "trainjobgroups", "benchmarksuites"],
  },
  {
    id: "sandboxes",
    category: "experiments",
    visualId: "sandboxclaims",
    defaultTab: "sandboxclaims",
    tabs: ["sandboxclaims", "sandboxpools", "sandboxes"],
  },
  {
    id: "images",
    category: "assets",
    visualId: "clusterimages",
    defaultTab: "clusterimages",
    tabs: ["clusterimages", "imagerepositories", "imagebuilds", "imageregistries"],
  },
  {
    id: "models_data",
    category: "assets",
    visualId: "models",
    defaultTab: "models",
    tabs: ["models", "modelversions"],
  },
  {
    id: "datasets",
    category: "assets",
    visualId: "datasets",
    defaultTab: "datasets",
    tabs: ["datasets", "datasetversions", "publicdata"],
  },
  {
    id: "storage",
    category: "assets",
    visualId: "sharedvolumes",
    defaultTab: "sharedvolumes",
    tabs: ["sharedvolumes", "clouddisks", "objectmounts"],
  },
  {
    id: "resourcegroups",
    category: "resources",
    visualId: "resourcepools",
    defaultTab: "resourcepools",
    tabs: ["resourcepools"],
  },
  {
    id: "gateway",
    category: "network",
    visualId: "sshgateways",
    defaultTab: "sshgateways",
    tabs: ["sshgateways", "sshroutes", "sshkeys"],
  },
  {
    id: "httpgateway",
    category: "network",
    visualId: "gatewayroutes",
    defaultTab: "gatewayroutes",
    tabs: ["gatewayroutes", "httpgateways"],
  },
  {
    id: "metering_crds",
    category: "management",
    visualId: "usagerecords",
    defaultTab: "usagerecords",
    tabs: ["usagerecords"],
  },
];

export function findTabGroupForResource(resourceId: string): ResourceTabGroup | undefined {
  return RESOURCE_TAB_GROUPS.find((g) => g.tabs.includes(resourceId));
}

export type LookupSource =
  | "workspaces"
  | "resourcepools"
  | "instancetypes"
  | "clusterimages"
  | "sandboxpools"
  | "imageregistries"
  | "models"
  | "datasets"
  | "sharedvolumes"
  | "queues"
  | "httpgateways"
  | "sshgateways";

export type FieldType =
  | "text"
  | "number"
  | "boolean"
  | "select"
  | "csv"
  | "intcsv"
  | "argv"
  | "textarea"
  | "lookup";

export interface FieldDef {
  /** Dot-separated path under `spec`, e.g. `resourcePool` or `rollout.image`. */
  path: string;
  label: string;
  type: FieldType;
  required?: boolean;
  min?: number;
  max?: number;
  integer?: boolean;
  /** Optional predicate controlling visibility and payload emission based on form values. */
  showWhen?: (values: Record<string, string | boolean>) => boolean;
  placeholder?: string;
  defaultValue?: string | number | boolean;
  options?: string[];
  lookup?: LookupSource;
  /** When lookup is `clusterimages`, extract `spec.image` instead of `metadata.name`. */
  lookupValueField?: "name" | "image";
  help?: string;
}

export type ActionModalKind = "scale" | "rollout" | "resize" | "commitImage";

export interface ActionDef {
  id: string;
  label: string;
  verb: string;
  modal?: ActionModalKind;
  tone?: "primary" | "danger";
  /** Optional predicate to hide/disable an action based on current object state. */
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
  /** Whether `spec.workspace` should be auto-filled from the selected workspace. */
  specWorkspace?: boolean;
  /** Whether `GET …/{name}:logs` is supported by the hub. */
  hasLogs?: boolean;
  /** Whether SandboxClaim debug exec drawer is available. */
  hasSandboxDebug?: boolean;
  /** Description shown in header/empty state. */
  description: string;
  columns: ColumnDef[];
  fields: FieldDef[];
  actions?: ActionDef[];
  /** Optional extra defaults merged into `spec` when building from form/template. */
  extraSpecDefaults?: (workspace: string) => Record<string, unknown>;
}

// ---- helpers for reading nested fields safely ------------------------------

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
    return v.length > 0 ? v.join(", ") : "—";
  }
  return String(v);
}

function boolVal(obj: unknown, path: string): boolean {
  return getPath(obj, path) === true;
}

function numVal(obj: unknown, path: string): number {
  const v = getPath(obj, path);
  return typeof v === "number" ? v : 0;
}

export function metaOf(obj: Record<string, unknown>): {
  name: string;
  namespace?: string;
  creationTimestamp?: string;
  labels?: Record<string, string>;
} {
  const m = (obj.metadata ?? {}) as {
    name?: string;
    namespace?: string;
    creationTimestamp?: string;
    labels?: Record<string, string>;
  };
  return {
    name: m.name ?? "",
    namespace: m.namespace,
    creationTimestamp: m.creationTimestamp,
    ...(m.labels ? { labels: m.labels } : {}),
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
  const st = (obj.status ?? {}) as { phase?: string; state?: string; ready?: boolean };
  if (st.phase) {
    return String(st.phase);
  }
  if (st.state) {
    return String(st.state);
  }
  if (typeof st.ready === "boolean") {
    return st.ready ? "Ready" : "Pending";
  }
  return "";
}

/**
 * Extracts normalized GPU & node capacity metrics from a ResourcePool CRD.
 * Supports live KubePort status fields (`totalGPU`, `freeGPU`, `allocatedGPU`,
 * `totalNodes`, `healthyNodes`) with fallback to legacy aliases (`totalGPUs`,
 * `availableGPUs`, `nodeCount`).
 */
export function poolMetrics(obj: unknown): {
  totalGPU: number;
  freeGPU: number;
  allocatedGPU: number;
  totalNodes: number;
} {
  const rawTotal = getPath(obj, "status.totalGPU") ?? getPath(obj, "status.totalGPUs");
  const rawFree = getPath(obj, "status.freeGPU") ?? getPath(obj, "status.availableGPUs");
  const rawAlloc = getPath(obj, "status.allocatedGPU");
  const rawNodes =
    getPath(obj, "status.totalNodes") ??
    getPath(obj, "status.healthyNodes") ??
    getPath(obj, "status.nodeCount");
  const toNum = (v: unknown): number => {
    if (typeof v === "number" && Number.isFinite(v)) return v;
    if (typeof v === "string" && v.trim() !== "") {
      const n = Number(v);
      return Number.isFinite(n) ? n : 0;
    }
    return 0;
  };
  const totalGPU = toNum(rawTotal);
  const freeGPU = toNum(rawFree);
  const allocatedGPU =
    rawAlloc !== undefined && rawAlloc !== null && rawAlloc !== ""
      ? toNum(rawAlloc)
      : Math.max(0, totalGPU - freeGPU);
  const totalNodes = toNum(rawNodes);
  return { totalGPU, freeGPU, allocatedGPU, totalNodes };
}

// ---- all 30 KubePort resources ---------------------------------------------

export const RESOURCES: ResourceDef[] = [
  // ==================== 1. Tenancy & Capacity ====================
  {
    id: "workspaces",
    kind: "Workspace",
    singular: "workspace",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Workspaces",
    category: "resources",
    namespaced: false,
    description: "Tenant & project isolation boundary: namespace, RBAC members, resource pools, Kueue cohort, and quota ceilings.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Cohort", mono: true, value: (o) => str(o, "spec.cohort") },
      {
        label: "Pools",
        mono: true,
        value: (o) => str(o, "spec.resourcePools"),
      },
      {
        label: "Members",
        mono: true,
        value: (o) => {
          const members = getPath(o, "spec.members");
          return Array.isArray(members) ? String(members.length) : "0";
        },
      },
      {
        label: "Suspended",
        mono: true,
        value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no"),
      },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "AI Research Team" },
      {
        path: "cohort",
        label: "Cohort (optional)",
        type: "text",
        placeholder: "acme-org",
        help: "Optional Kueue borrowing cohort name; workspaces in the same cohort share idle GPU capacity",
      },
      { path: "resourcePools", label: "Resource pools (CSV)", type: "csv", placeholder: "rtx5090-gpu, cpu-shared" },
      { path: "storagePools", label: "Storage pools (CSV)", type: "csv", placeholder: "lustre-fast" },
      { path: "imageRegistry", label: "Image registry", type: "lookup", lookup: "imageregistries", placeholder: "default" },
      { path: "quota.maxGPUHoursPerMonth", label: "Max GPU hours / mo", type: "number", min: 0, integer: true, placeholder: "1000" },
      { path: "quota.maxStorageGiB", label: "Max storage GiB", type: "number", min: 0, integer: true, placeholder: "5000" },
      { path: "quota.maxConcurrentJobs", label: "Max concurrent jobs", type: "number", min: 0, integer: true, placeholder: "16" },
      { path: "quota.maxSandboxConcurrency", label: "Max sandboxes", type: "number", min: 0, integer: true, placeholder: "32" },
      { path: "quota.maxDedicatedGateways", label: "Max dedicated gateways", type: "number", min: -1, integer: true, placeholder: "0" },
      { path: "network.egressMode", label: "Egress mode", type: "select", defaultValue: "AllowAll", options: ["AllowAll", "Allowlist", "Blocklist", "DenyAll"] },
      { path: "network.gatewayAccessMode", label: "Gateway access mode", type: "select", defaultValue: "Shared", options: ["Shared", "Dedicated"] },
    ],
    actions: [
      { id: "suspend", label: "Suspend", verb: "suspend", show: (o) => !boolVal(o, "spec.suspend") },
      { id: "resume", label: "Resume", verb: "resume", show: (o) => boolVal(o, "spec.suspend") },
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
    description: "Node pools grouping CPU or GPU capacity with scheduling mode, instance types, and RDMA flags.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Mode", mono: true, value: (o) => str(o, "spec.mode") },
      {
        label: "GPUs (free/total)",
        mono: true,
        value: (o) => {
          const m = poolMetrics(o);
          return `${m.freeGPU}/${m.totalGPU}`;
        },
      },
      { label: "Allocated", mono: true, value: (o) => str(o, "status.allocatedNodes") },
      { label: "RDMA", mono: true, value: (o) => (boolVal(o, "spec.rdmaEnabled") ? "enabled" : "off") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "RTX 5090 Pool" },
      { path: "mode", label: "Mode", type: "select", defaultValue: "Dedicated", options: ["Dedicated", "SharedDevBox"] },
      {
        path: "instanceTypes",
        label: "Resource specs (CSV)",
        type: "csv",
        placeholder: "gpu-h20-8x, cpu-16c32g",
        help: "Whole-node ResourceSpecs (isResourceSpec=true) governed by this pool; managed under Usage & Pricing",
      },
      {
        path: "reservedForWorkspaces",
        label: "Reserved workspaces (CSV)",
        type: "csv",
        placeholder: "empty = shared across all workspaces",
      },
      { path: "rdmaEnabled", label: "RDMA fabric enabled", type: "boolean", defaultValue: false },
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
    description: "Compute flavors defining CPU, memory, GPU count/type, disk size, and RDMA requirements.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      {
        label: "CPU / Memory",
        mono: true,
        value: (o) => `${str(o, "spec.cpu")}c · ${str(o, "spec.memory")}`,
      },
      {
        label: "GPU",
        mono: true,
        value: (o) => {
          const g = numVal(o, "spec.gpu");
          const t = getPath(o, "spec.gpuType");
          return g > 0 ? `${g}× ${t ? String(t) : "GPU"}` : "CPU only";
        },
      },
      { label: "RDMA", mono: true, value: (o) => (boolVal(o, "spec.rdma") ? "yes" : "no") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "1× RTX 5090 · 16c 64Gi" },
      { path: "cpu", label: "CPU cores", type: "number", required: true, defaultValue: 4, placeholder: "4" },
      { path: "memory", label: "Memory", type: "text", required: true, defaultValue: "8Gi", placeholder: "64Gi" },
      { path: "gpu", label: "GPU count", type: "number", placeholder: "0" },
      { path: "gpuType", label: "GPU type", type: "text", placeholder: "RTX5090 / H800 / A100" },
      { path: "gpuMemoryGiB", label: "GPU memory GiB", type: "number", placeholder: "32" },
      { path: "ephemeralStorage", label: "Ephemeral storage", type: "text", placeholder: "100Gi" },
      { path: "systemDiskGiB", label: "System disk GiB", type: "number", placeholder: "50" },
      { path: "rdma", label: "Require RDMA", type: "boolean", defaultValue: false },
      { path: "cpuSetPinning", label: "CPU set pinning", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "queues",
    kind: "Queue",
    singular: "queue",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Queues",
    category: "resources",
    namespaced: true,
    specWorkspace: true,
    description: "Per-workspace scheduling queues backed by a ResourcePool with guaranteed and burst GPU quota.",
    columns: [
      { label: "Pool", mono: true, value: (o) => str(o, "spec.resourcePool") },
      {
        label: "Nominal / Borrow",
        mono: true,
        value: (o) => `${numVal(o, "spec.nominalQuota")} / +${numVal(o, "spec.borrowLimit")}`,
      },
      { label: "Preemption", mono: true, value: (o) => str(o, "spec.preemptionPolicy") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "Default GPU queue" },
      { path: "resourcePool", label: "Resource pool", type: "lookup", lookup: "resourcepools", required: true },
      { path: "nominalQuota", label: "Nominal GPU quota", type: "number", required: true, defaultValue: 8 },
      { path: "borrowLimit", label: "Borrow limit", type: "number", defaultValue: 0 },
      { path: "priorityClass", label: "Priority class", type: "text", placeholder: "normal" },
      {
        path: "preemptionPolicy",
        label: "Preemption policy",
        type: "select",
        defaultValue: "LowerPriority",
        options: ["Never", "LowerPriority", "LowerOrEqualPriority"],
      },
    ],
  },
  {
    id: "sshkeys",
    kind: "SSHKey",
    singular: "sshkey",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "SSH keys",
    category: "network",
    namespaced: true,
    description: "Member SSH public keys synchronized into workspace DevBoxes and gateway authorized_keys.",
    columns: [
      { label: "Owner", mono: true, value: (o) => str(o, "spec.owner") },
      { label: "Type", mono: true, value: (o) => str(o, "spec.type") },
      { label: "Comment", value: (o) => str(o, "spec.comment") },
    ],
    fields: [
      { path: "owner", label: "Owner identity", type: "text", required: true, placeholder: "admin@paratera" },
      {
        path: "type",
        label: "Algorithm (optional)",
        type: "select",
        options: ["", "ssh-ed25519", "ssh-rsa", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521"],
      },
      {
        path: "publicKey",
        label: "Public key",
        type: "textarea",
        required: true,
        placeholder: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA... user@host",
      },
      { path: "comment", label: "Comment", type: "text", placeholder: "macbook-pro" },
    ],
  },

  // ==================== 2. Compute Workloads ====================
  {
    id: "devboxes",
    kind: "DevBox",
    singular: "devbox",
    apiVersion: "devbox.scclabs.dev/v1alpha1",
    label: "DevBoxes",
    category: "compute",
    namespaced: true,
    specWorkspace: true,
    hasLogs: true,
    description: "Interactive GPU/CPU development containers with persistent system disk, SSH access, and image commit.",
    columns: [
      {
        label: "Pool / Flavor",
        mono: true,
        value: (o) => {
          const labels = metaOf(o).labels ?? {};
          const statusPool = str(o, "status.resourcePool");
          const pool =
            statusPool !== "—"
              ? statusPool
              : labels["workspace.scclabs.dev/resource-pool"] || str(o, "spec.resourcePool");
          const statusIt = str(o, "status.instanceType");
          const it =
            statusIt !== "—"
              ? statusIt
              : labels["workspace.scclabs.dev/instance-type"] || str(o, "spec.instanceType");
          return pool !== "—" || it !== "—" ? `${pool} · ${it}` : "—";
        },
      },
      {
        label: "Image",
        mono: true,
        value: (o) => {
          const active = str(o, "status.activeImage");
          return active !== "—" ? active : str(o, "spec.image");
        },
      },
      {
        label: "State",
        mono: true,
        value: (o) => {
          if (boolVal(o, "spec.suspend") || phaseOf(o).toLowerCase() === "paused") {
            return "suspended";
          }
          const host = str(o, "status.sshHost");
          const port = getPath(o, "status.sshPort");
          if (host !== "—") {
            return port ? `${host}:${String(port)}` : host;
          }
          const legacy = str(o, "status.sshEndpoint");
          return legacy !== "—" ? legacy : phaseOf(o) || "—";
        },
      },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "PyTorch Dev" },
      {
        path: "image",
        label: "Container image",
        type: "lookup",
        lookup: "clusterimages",
        lookupValueField: "image",
        placeholder: "Auto-select recommended cluster image",
      },
      { path: "resourcePool", label: "Resource pool", type: "lookup", lookup: "resourcepools" },
      { path: "instanceType", label: "Instance type", type: "lookup", lookup: "instancetypes" },
      { path: "systemDiskGiB", label: "System disk GiB", type: "number", defaultValue: 50 },
      { path: "idleShutdownMinutes", label: "Idle shutdown (min)", type: "number", defaultValue: 30 },
      { path: "storageClassName", label: "Storage class (optional)", type: "text", placeholder: "default" },
      { path: "sshEnabled", label: "Enable SSH", type: "boolean", defaultValue: true },
      { path: "suspend", label: "Start suspended", type: "boolean", defaultValue: false },
    ],
    actions: [
      { id: "stop", label: "Stop", verb: "stop", show: (o) => !boolVal(o, "spec.suspend") },
      { id: "start", label: "Start", verb: "start", show: (o) => boolVal(o, "spec.suspend") },
      { id: "resize", label: "Resize", verb: "resize", modal: "resize" },
      { id: "commitImage", label: "Commit image", verb: "commitImage", modal: "commitImage" },
    ],
  },
  {
    id: "trainjobs",
    kind: "TrainJob",
    singular: "trainjob",
    apiVersion: "train.scclabs.dev/v1alpha1",
    label: "Train jobs",
    category: "compute",
    namespaced: true,
    specWorkspace: true,
    hasLogs: true,
    description: "Distributed training jobs (DDP, Torchrun, MPI, Ray) with checkpointing, RDMA, and Kueue scheduling.",
    columns: [
      { label: "Framework", mono: true, value: (o) => `${str(o, "spec.framework")} ×${numVal(o, "spec.workers") || 1}` },
      { label: "Pool / Flavor", mono: true, value: (o) => `${str(o, "spec.resourcePool")} · ${str(o, "spec.instanceType")}` },
      { label: "Image", mono: true, value: (o) => str(o, "spec.image") },
      { label: "QoS", mono: true, value: (o) => (boolVal(o, "spec.preemptible") ? "Spot" : "Standard") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "Llama3 SFT Run" },
      {
        path: "framework",
        label: "Framework",
        type: "select",
        required: true,
        defaultValue: "Torchrun",
        options: ["Torchrun", "DDP", "MPI", "Ray"],
      },
      {
        path: "image",
        label: "Image",
        type: "lookup",
        lookup: "clusterimages",
        lookupValueField: "image",
        required: true,
        placeholder: "nvcr.io/nvidia/pytorch:24.10-py3",
      },
      { path: "resourcePool", label: "Resource pool", type: "lookup", lookup: "resourcepools", required: true },
      { path: "instanceType", label: "Instance type", type: "lookup", lookup: "instancetypes", required: true },
      { path: "queue", label: "Queue (optional)", type: "lookup", lookup: "queues" },
      { path: "workers", label: "Workers", type: "number", required: true, defaultValue: 1 },
      {
        path: "command",
        label: "Command (argv)",
        type: "argv",
        required: true,
        defaultValue: "python3 train.py",
        placeholder: "python3 train.py",
      },
      { path: "args", label: "Args (argv, optional)", type: "argv", placeholder: "--epochs 3" },
      { path: "maxRetries", label: "Max retries", type: "number", defaultValue: 0 },
      { path: "rdma", label: "Enable RDMA", type: "boolean", defaultValue: false },
      { path: "preemptible", label: "Preemptible (Spot)", type: "boolean", defaultValue: false },
    ],
    actions: [
      { id: "stop", label: "Stop", verb: "stop", show: (o) => !boolVal(o, "spec.suspend") },
      { id: "start", label: "Resume", verb: "start", show: (o) => boolVal(o, "spec.suspend") },
    ],
  },
  {
    id: "trainjobgroups",
    kind: "TrainJobGroup",
    singular: "trainjobgroup",
    apiVersion: "train.scclabs.dev/v1alpha1",
    label: "Train job groups",
    category: "compute",
    namespaced: true,
    specWorkspace: true,
    description: "Sequential or parallel pipelines and hyperparameter sweeps orchestrating multiple TrainJobs.",
    columns: [
      { label: "Mode", mono: true, value: (o) => str(o, "spec.mode") },
      {
        label: "Jobs",
        mono: true,
        value: (o) => {
          const jobs = getPath(o, "spec.jobs");
          return Array.isArray(jobs) ? `${jobs.length} members` : "0";
        },
      },
      { label: "Display", value: (o) => str(o, "spec.displayName") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "LR Sweep Pipeline" },
      {
        path: "mode",
        label: "Execution mode",
        type: "select",
        required: true,
        defaultValue: "Sequential",
        options: ["Sequential", "Parallel"],
      },
      // The window slides on its own, so the form leaves it empty by default:
      // an absent value is the mode's own window (one at a time for Sequential,
      // everything at once for Parallel), which is what a group created before
      // this field existed keeps getting.
      {
        path: "maxParallelism",
        label: "Max parallelism (optional)",
        type: "number",
        min: 0,
        integer: true,
        placeholder: "0",
      },
    ],
    // TrainJobGroupMember carries the job template under `trainJob`, not
    // `spec`; the API server rejects the whole group when that key is absent.
    extraSpecDefaults: (workspace) => ({
      jobs: [
        {
          name: "stage-1",
          trainJob: {
            workspace: workspace || "demo",
            framework: "Torchrun",
            image: "python:3.11-slim",
            resourcePool: "cpu-shared",
            instanceType: "cpu-4c8g",
            workers: 1,
            command: ["python3", "-c", "print('stage-1')"],
          },
        },
      ],
    }),
  },
  {
    id: "inferservices",
    kind: "InferService",
    singular: "inferservice",
    apiVersion: "infer.scclabs.dev/v1alpha1",
    label: "Inference Services",
    category: "compute",
    namespaced: true,
    specWorkspace: true,
    hasLogs: true,
    description: "Online model serving with replica scaling, canary rollouts, autoscaling, and pause/unpause.",
    columns: [
      {
        label: "Pool / Flavor",
        mono: true,
        value: (o) => {
          const labels = metaOf(o).labels ?? {};
          const pool = labels["workspace.scclabs.dev/resource-pool"] || str(o, "spec.resourcePool");
          const it = labels["workspace.scclabs.dev/instance-type"] || str(o, "spec.instanceType");
          if (pool !== "—" || it !== "—") {
            return `${pool} · ${it}`;
          }
          const cpu = str(o, "spec.resources.cpu");
          const mem = str(o, "spec.resources.memory");
          return cpu !== "—" || mem !== "—" ? `${cpu}c · ${mem}` : "—";
        },
      },
      {
        label: "Replicas",
        mono: true,
        value: (o) => `${numVal(o, "status.readyReplicas")}/${numVal(o, "spec.replicas")}`,
      },
      {
        label: "Image / State",
        mono: true,
        value: (o) => (boolVal(o, "spec.paused") ? `paused · ${str(o, "spec.image")}` : str(o, "spec.image")),
      },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "Qwen2.5 7B vLLM" },
      {
        path: "image",
        label: "Serving image",
        type: "lookup",
        lookup: "clusterimages",
        lookupValueField: "image",
        required: true,
        placeholder: "vllm/vllm-openai:latest",
      },
      { path: "resourcePool", label: "Resource pool", type: "lookup", lookup: "resourcepools", required: true },
      { path: "instanceType", label: "Instance type", type: "lookup", lookup: "instancetypes", required: true },
      { path: "replicas", label: "Replicas", type: "number", required: true, defaultValue: 1 },
      { path: "port", label: "HTTP port", type: "number", defaultValue: 8000 },
      { path: "servePath", label: "Health path", type: "text", defaultValue: "/health" },
      { path: "model", label: "Model (optional)", type: "lookup", lookup: "models" },
      { path: "modelVersion", label: "Model version (optional)", type: "text", placeholder: "v1" },
      { path: "args", label: "Args (argv, optional)", type: "argv", placeholder: "--max-model-len 8192" },
    ],
    actions: [
      { id: "scale", label: "Scale", verb: "scale", modal: "scale" },
      { id: "rollout", label: "Rollout", verb: "rollout", modal: "rollout" },
      { id: "pause", label: "Pause", verb: "pause", show: (o) => !boolVal(o, "spec.paused") },
      { id: "unpause", label: "Unpause", verb: "unpause", show: (o) => boolVal(o, "spec.paused") },
    ],
  },
  {
    id: "rljobs",
    kind: "RLJob",
    singular: "rljob",
    apiVersion: "rl.scclabs.dev/v1alpha1",
    label: "RL jobs",
    category: "experiments",
    namespaced: true,
    specWorkspace: true,
    hasLogs: true,
    description: "Three-role reinforcement learning jobs (Rollout, Environment, Trainer) with GRPO/PPO/DPO/Agentic.",
    columns: [
      { label: "Framework / Algo", mono: true, value: (o) => `${str(o, "spec.framework")} · ${str(o, "spec.algorithm")}` },
      {
        label: "Rollout / Trainer",
        mono: true,
        value: (o) => `${numVal(o, "spec.rollout.replicas") || 1}× / ${numVal(o, "spec.trainer.nodes") || 1}×`,
      },
      { label: "Step", mono: true, value: (o) => `${numVal(o, "status.step")}/${numVal(o, "status.totalSteps") || "—"}` },
      { label: "QoS", mono: true, value: (o) => (boolVal(o, "spec.preemptible") ? "Spot" : "Standard") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "GRPO Math RL" },
      {
        path: "framework",
        label: "Framework",
        type: "select",
        required: true,
        defaultValue: "verl",
        options: ["verl", "openrlhf", "custom-ray"],
      },
      {
        path: "algorithm",
        label: "Algorithm",
        type: "select",
        defaultValue: "grpo",
        options: ["grpo", "ppo", "dpo", "agentic"],
      },
      {
        path: "rollout.image",
        label: "Rollout image",
        type: "lookup",
        lookup: "clusterimages",
        lookupValueField: "image",
        required: true,
      },
      { path: "rollout.resourcePool", label: "Rollout pool", type: "lookup", lookup: "resourcepools", required: true },
      { path: "rollout.instanceType", label: "Rollout flavor", type: "lookup", lookup: "instancetypes", required: true },
      { path: "rollout.replicas", label: "Rollout replicas", type: "number", required: true, defaultValue: 1 },
      {
        path: "trainer.image",
        label: "Trainer image",
        type: "lookup",
        lookup: "clusterimages",
        lookupValueField: "image",
        required: true,
      },
      { path: "trainer.resourcePool", label: "Trainer pool", type: "lookup", lookup: "resourcepools", required: true },
      { path: "trainer.instanceType", label: "Trainer flavor", type: "lookup", lookup: "instancetypes", required: true },
      { path: "trainer.nodes", label: "Trainer nodes", type: "number", required: true, defaultValue: 1 },
      {
        path: "trainer.weightSync",
        label: "Weight sync",
        type: "select",
        defaultValue: "shared-volume",
        options: ["shared-volume", "nccl", "http"],
      },
      { path: "sharedVolumeName", label: "Shared volume (optional)", type: "lookup", lookup: "sharedvolumes" },
      { path: "preemptible", label: "Preemptible (Spot)", type: "boolean", defaultValue: false },
    ],
    actions: [
      { id: "stop", label: "Stop", verb: "stop", show: (o) => !boolVal(o, "spec.suspend") },
      { id: "start", label: "Resume", verb: "start", show: (o) => boolVal(o, "spec.suspend") },
    ],
  },
  {
    id: "benchmarksuites",
    kind: "BenchmarkSuite",
    singular: "benchmarksuite",
    apiVersion: "train.scclabs.dev/v1alpha1",
    label: "Benchmarks",
    category: "experiments",
    namespaced: true,
    specWorkspace: true,
    description: "Scale-ladder cluster benchmarks (NCCL, all-reduce, Llama pretrain, ResNet) across worker counts.",
    columns: [
      { label: "Pattern", mono: true, value: (o) => str(o, "spec.pattern") },
      { label: "Pool / Flavor", mono: true, value: (o) => `${str(o, "spec.resourcePool")} · ${str(o, "spec.instanceType")}` },
      { label: "Ladder", mono: true, value: (o) => str(o, "spec.ladder") },
      { label: "QoS", mono: true, value: (o) => (boolVal(o, "spec.preemptible") ? "Spot" : "Standard") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "NCCL AllReduce Ladder" },
      {
        path: "pattern",
        label: "Pattern",
        type: "select",
        required: true,
        defaultValue: "nccl-test",
        options: ["all-reduce", "nccl-test", "llama-pretrain", "resnet", "custom"],
      },
      {
        // Only "custom" has a launcher of its own; the named patterns carry
        // theirs. The predicate hides the field *and* keeps it out of the
        // payload, so a named pattern cannot be sent a command the API server
        // and the controller both refuse.
        path: "command",
        label: "Command (argv)",
        type: "argv",
        required: true,
        showWhen: (v) => v.pattern === "custom",
        help: 'argv only — no shell. To use WORLD_SIZE / MASTER_ADDR, write ["bash","-lc"] here and the line in args.',
      },
      {
        path: "args",
        label: "Args (argv, optional)",
        type: "argv",
        showWhen: (v) => v.pattern === "custom",
        placeholder: '--nnodes=$WORLD_SIZE --rdzv_endpoint=$MASTER_ADDR:$MASTER_PORT',
      },
      {
        path: "image",
        label: "Image",
        type: "lookup",
        lookup: "clusterimages",
        lookupValueField: "image",
        required: true,
      },
      { path: "resourcePool", label: "Resource pool", type: "lookup", lookup: "resourcepools", required: true },
      { path: "queue", label: "Queue (optional)", type: "lookup", lookup: "queues" },
      { path: "instanceType", label: "Instance type", type: "lookup", lookup: "instancetypes", required: true },
      { path: "ladder", label: "Worker ladder (CSV ints)", type: "intcsv", required: true, defaultValue: "1, 2, 4" },
      { path: "durationSeconds", label: "Duration / step (s)", type: "number", defaultValue: 600 },
      { path: "rdma", label: "RDMA enabled", type: "boolean", defaultValue: false },
      { path: "preemptible", label: "Preemptible (Spot)", type: "boolean", defaultValue: false },
    ],
  },

  // ==================== 3. Sandboxes ====================
  {
    id: "sandboxpools",
    kind: "SandboxPool",
    singular: "sandboxpool",
    apiVersion: "sandbox.scclabs.dev/v1alpha1",
    label: "Sandbox pools",
    category: "experiments",
    namespaced: true,
    specWorkspace: true,
    description: "Pre-warmed isolated sandbox pools (gVisor, Kata, rootless runc) for instant agent execution.",
    columns: [
      { label: "Runtime", mono: true, value: (o) => str(o, "spec.runtimeClassName") },
      {
        label: "Warm / Max",
        mono: true,
        value: (o) => `${numVal(o, "status.warm")}/${numVal(o, "spec.warmPoolSize")} (max ${numVal(o, "spec.maxPoolSize")})`,
      },
      { label: "Flavor", mono: true, value: (o) => str(o, "spec.instanceType") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "Python Code Sandbox" },
      {
        path: "image",
        label: "Sandbox image",
        type: "lookup",
        lookup: "clusterimages",
        lookupValueField: "image",
        required: true,
        placeholder: "python:3.11-slim",
      },
      {
        path: "runtimeClassName",
        label: "Runtime class",
        type: "select",
        defaultValue: "gvisor",
        options: ["gvisor", "kata", "runc-rootless"],
      },
      { path: "instanceType", label: "Instance type", type: "lookup", lookup: "instancetypes", required: true },
      { path: "resourcePool", label: "Resource pool (optional)", type: "lookup", lookup: "resourcepools" },
      { path: "warmPoolSize", label: "Warm pool size", type: "number", required: true, defaultValue: 2 },
      { path: "maxPoolSize", label: "Max pool size", type: "number", required: true, defaultValue: 10 },
      { path: "defaultTTLSeconds", label: "Default TTL (s)", type: "number", defaultValue: 1800 },
      {
        path: "networkMode",
        label: "Network mode",
        type: "select",
        defaultValue: "egress-allowlist",
        options: ["none", "egress-allowlist", "egress-open"],
      },
      { path: "egressAllowlist", label: "Egress allowlist (CSV)", type: "csv", placeholder: "pypi.org, github.com" },
      { path: "idleSnapshot", label: "Idle snapshot", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "sandboxclaims",
    kind: "SandboxClaim",
    singular: "sandboxclaim",
    apiVersion: "sandbox.scclabs.dev/v1alpha1",
    label: "Sandbox claims",
    category: "experiments",
    namespaced: true,
    specWorkspace: true,
    hasSandboxDebug: true,
    description: "Leased sandbox instances bound from a SandboxPool with command exec and release controls.",
    columns: [
      { label: "Pool", mono: true, value: (o) => str(o, "spec.pool") },
      { label: "Sandbox", mono: true, value: (o) => str(o, "status.sandboxName") },
      { label: "Wait policy", mono: true, value: (o) => str(o, "spec.waitPolicy") },
    ],
    fields: [
      { path: "pool", label: "Sandbox pool", type: "lookup", lookup: "sandboxpools", required: true },
      { path: "ttlSeconds", label: "TTL (seconds)", type: "number", defaultValue: 1800 },
      {
        path: "waitPolicy",
        label: "Wait policy",
        type: "select",
        defaultValue: "WaitForWarm",
        options: ["WaitForWarm", "Immediate"],
      },
      { path: "command", label: "Bootstrap command (argv)", type: "argv", placeholder: "optional" },
    ],
    actions: [
      {
        id: "release",
        label: "Release",
        verb: "release",
        show: (o) => !boolVal(o, "spec.released") && phaseOf(o).toLowerCase() !== "released",
      },
    ],
  },
  {
    id: "sandboxes",
    kind: "Sandbox",
    singular: "sandbox",
    apiVersion: "sandbox.scclabs.dev/v1alpha1",
    label: "Sandboxes",
    category: "experiments",
    namespaced: true,
    specWorkspace: true,
    hasLogs: true,
    description: "Individual sandbox pod instances managed by a SandboxPool.",
    columns: [
      { label: "Pool", mono: true, value: (o) => str(o, "spec.pool") },
      { label: "Pod", mono: true, value: (o) => str(o, "status.podName") },
      {
        label: "Claim",
        mono: true,
        value: (o) => {
          const ref = str(o, "status.claimRef");
          return ref !== "—" ? ref : str(o, "status.claimName");
        },
      },
    ],
    fields: [{ path: "pool", label: "Sandbox pool", type: "lookup", lookup: "sandboxpools", required: true }],
  },

  // ==================== 4. Images & Registry ====================
  {
    id: "clusterimages",
    kind: "ClusterImage",
    singular: "image",
    apiVersion: "image.scclabs.dev/v1alpha1",
    label: "Cluster images",
    category: "assets",
    namespaced: false,
    description: "Platform-curated container images advertised in DevBox, TrainJob, and InferService pickers.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Image ref", mono: true, value: (o) => str(o, "spec.image") },
      { label: "Scopes", mono: true, value: (o) => str(o, "spec.scopes") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "PyTorch 2.5 CUDA 12.4" },
      { path: "image", label: "Image reference", type: "text", required: true, placeholder: "nvcr.io/nvidia/pytorch:24.10-py3" },
      { path: "scopes", label: "Scopes (CSV)", type: "csv", placeholder: "devbox, train, infer, rl, sandbox" },
      { path: "category", label: "Category", type: "text", placeholder: "pytorch" },
      { path: "description", label: "Description", type: "text", placeholder: "Preinstalled flash-attn & vllm" },
      { path: "recommendedInstanceTypes", label: "Recommended flavors (CSV)", type: "csv", placeholder: "rtx5090-1x" },
      { path: "warmup.enabled", label: "Pre-pull warmup", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "imageregistries",
    kind: "ImageRegistry",
    singular: "imageregistry",
    apiVersion: "image.scclabs.dev/v1alpha1",
    label: "Registries",
    category: "assets",
    namespaced: false,
    description: "Container registries (Harbor / OCI) and cross-cluster replication peers.",
    columns: [
      { label: "Host", mono: true, value: (o) => str(o, "spec.host") },
      { label: "Default", mono: true, value: (o) => (boolVal(o, "spec.default") ? "yes" : "no") },
      { label: "Insecure", mono: true, value: (o) => (boolVal(o, "spec.insecure") ? "yes" : "no") },
    ],
    fields: [
      { path: "host", label: "Registry host", type: "text", required: true, placeholder: "cr.dev1.bz1.paratera.com:7443" },
      { path: "adminSecretRef", label: "Admin secret ref", type: "text", placeholder: "harbor-admin" },
      { path: "default", label: "Cluster default registry", type: "boolean", defaultValue: false },
      { path: "insecure", label: "Allow insecure HTTP/TLS", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "imagerepositories",
    kind: "ImageRepository",
    singular: "imagerepository",
    apiVersion: "image.scclabs.dev/v1alpha1",
    label: "Repositories",
    category: "assets",
    namespaced: true,
    specWorkspace: true,
    description: "Tenant image repository projects with storage quota and tag retention policies.",
    columns: [
      { label: "Registry", mono: true, value: (o) => str(o, "spec.registry") },
      { label: "Project", mono: true, value: (o) => str(o, "spec.project") },
      { label: "Quota GiB", mono: true, value: (o) => str(o, "spec.quotaGiB") },
    ],
    fields: [
      { path: "registry", label: "Image registry", type: "lookup", lookup: "imageregistries", required: true },
      { path: "project", label: "Project path", type: "text", required: true, placeholder: "demo-models" },
      { path: "quotaGiB", label: "Quota GiB", type: "number", defaultValue: 100 },
      { path: "retentionDays", label: "Retention days", type: "number", defaultValue: 90 },
      { path: "public", label: "Public pull access", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "imagebuilds",
    kind: "ImageBuild",
    singular: "imagebuild",
    apiVersion: "image.scclabs.dev/v1alpha1",
    label: "Image builds",
    category: "assets",
    namespaced: true,
    specWorkspace: true,
    hasLogs: true,
    description: "BuildKit, DevBox Snapshot/Commit, Import, and BaseImageScript container builds.",
    columns: [
      { label: "Mode", mono: true, value: (o) => str(o, "spec.mode") },
      { label: "Target image", mono: true, value: (o) => str(o, "spec.targetImage") },
      { label: "Source / Base", mono: true, value: (o) => str(o, "spec.sourceRef") !== "—" ? str(o, "spec.sourceRef") : str(o, "spec.baseImage") },
    ],
    fields: [
      {
        path: "mode",
        label: "Build mode",
        type: "select",
        required: true,
        defaultValue: "BuildKit",
        options: ["BuildKit", "Snapshot", "Import", "Commit", "BaseImageScript"],
      },
      { path: "targetImage", label: "Target image", type: "text", required: true, placeholder: "harbor.local/team/app:v1" },
      { path: "registry", label: "Registry (optional)", type: "lookup", lookup: "imageregistries" },
      {
        path: "buildContext.gitURL",
        label: "Context Git URL",
        type: "text",
        placeholder: "https://github.com/acme/train.git#main",
        showWhen: (v) => !v.mode || v.mode === "BuildKit",
      },
      {
        path: "buildContext.dockerfile",
        label: "Dockerfile",
        type: "text",
        defaultValue: "Dockerfile",
        showWhen: (v) => !v.mode || v.mode === "BuildKit",
      },
      {
        path: "baseImage",
        label: "Base image",
        type: "text",
        placeholder: "python:3.11-slim",
        showWhen: (v) => v.mode !== "Snapshot" && v.mode !== "Commit",
      },
      {
        path: "sourceRef",
        label: "Source ref (DevBox or upstream ref)",
        type: "text",
        placeholder: "my-devbox",
        showWhen: (v) => v.mode === "Commit" || v.mode === "Snapshot",
      },
      {
        path: "buildScript",
        label: "Build script (BaseImageScript)",
        type: "textarea",
        placeholder: "pip install vllm",
        showWhen: (v) => v.mode === "BaseImageScript",
      },
      { path: "platform", label: "Platform", type: "text", placeholder: "linux/amd64" },
      { path: "timeoutSeconds", label: "Timeout (s)", type: "number", min: 0, integer: true, defaultValue: 3600 },
    ],
  },

  // ==================== 5. Storage & Catalog ====================
  {
    id: "sharedvolumes",
    kind: "SharedVolume",
    singular: "sharedvolume",
    apiVersion: "storage.scclabs.dev/v1alpha1",
    label: "Shared volumes",
    category: "assets",
    namespaced: false,
    description: "Cluster-scoped parallel filesystems (Lustre, GPFS, NFS, Local) advertised to workspaces.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Backend / SC", mono: true, value: (o) => `${str(o, "spec.backend")} · ${str(o, "spec.storageClassName")}` },
      { label: "Mount / Cap", mono: true, value: (o) => `${str(o, "spec.mountPath")} · ${str(o, "spec.capacity")}` },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "All-Flash Lustre" },
      {
        path: "backend",
        label: "Backend",
        type: "select",
        required: true,
        defaultValue: "Lustre",
        options: ["Lustre", "GPFS", "NFS", "Local"],
      },
      { path: "storageClassName", label: "StorageClass name", type: "text", required: true, placeholder: "lustre-sc" },
      { path: "mountPath", label: "Mount path", type: "text", defaultValue: "/mnt/shared" },
      { path: "capacity", label: "Capacity", type: "text", placeholder: "100Ti" },
      { path: "allowedWorkspaces", label: "Allowed workspaces (CSV)", type: "csv", placeholder: "empty = all workspaces" },
      { path: "readOnly", label: "Read-only", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "clouddisks",
    kind: "CloudDisk",
    singular: "clouddisk",
    apiVersion: "storage.scclabs.dev/v1alpha1",
    label: "Cloud disks",
    category: "assets",
    namespaced: true,
    specWorkspace: true,
    description: "Per-workspace persistent block/PVC disks attachable to DevBoxes, training, and serving.",
    columns: [
      { label: "Size / Type", mono: true, value: (o) => `${str(o, "spec.size")} · ${str(o, "spec.type")}` },
      { label: "StorageClass", mono: true, value: (o) => str(o, "spec.storageClassName") },
      { label: "Mount path", mono: true, value: (o) => str(o, "spec.mountPath") },
    ],
    fields: [
      { path: "size", label: "Disk size", type: "text", required: true, defaultValue: "100Gi", placeholder: "100Gi" },
      { path: "type", label: "Disk type", type: "select", defaultValue: "pvc", options: ["pvc", "hostpath"] },
      { path: "storageClassName", label: "StorageClass (optional)", type: "text", placeholder: "local-path" },
      { path: "mountPath", label: "Mount path", type: "text", defaultValue: "/mnt/disk" },
      { path: "owner", label: "Owner (optional)", type: "text", placeholder: "admin@paratera" },
      { path: "deleteWithOwner", label: "Delete with owner", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "objectmounts",
    kind: "ObjectMount",
    singular: "objectmount",
    apiVersion: "storage.scclabs.dev/v1alpha1",
    label: "Object mounts",
    category: "assets",
    namespaced: true,
    specWorkspace: true,
    description: "FUSE-mounted S3 / TOS / OSS / MinIO buckets with local cache for tenant workloads.",
    columns: [
      { label: "Store", mono: true, value: (o) => `${str(o, "spec.type")} · ${str(o, "spec.bucket")}` },
      { label: "Endpoint", mono: true, value: (o) => str(o, "spec.endpoint") },
      { label: "Mount path", mono: true, value: (o) => str(o, "spec.mountPath") },
    ],
    fields: [
      { path: "type", label: "Store type", type: "select", required: true, defaultValue: "S3", options: ["S3", "TOS", "OSS", "MinIO"] },
      { path: "endpoint", label: "Endpoint", type: "text", required: true, placeholder: "https://s3.amazonaws.com" },
      { path: "bucket", label: "Bucket", type: "text", required: true, placeholder: "my-datasets" },
      { path: "prefix", label: "Prefix (optional)", type: "text", placeholder: "v1/" },
      { path: "credentialSecretRef", label: "Credential secret (optional)", type: "text", placeholder: "s3-creds" },
      { path: "mountPath", label: "Mount path", type: "text", defaultValue: "/mnt/object" },
      { path: "region", label: "Region (optional)", type: "text", placeholder: "us-east-1" },
      { path: "readOnly", label: "Read-only", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "publicdata",
    kind: "PublicData",
    singular: "publicdata",
    apiVersion: "storage.scclabs.dev/v1alpha1",
    label: "Public data",
    category: "assets",
    namespaced: false,
    description: "Cluster-wide mirrored public models and datasets (HuggingFace, WebDataset, raw).",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Kind", mono: true, value: (o) => str(o, "spec.kind") },
      { label: "Source", mono: true, value: (o) => str(o, "spec.source") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "Qwen2.5-7B-Instruct" },
      {
        path: "kind",
        label: "Data kind",
        type: "select",
        required: true,
        defaultValue: "hf-model",
        options: ["hf-model", "hf-dataset", "webdataset", "raw"],
      },
      { path: "source", label: "Source URI / Repo", type: "text", required: true, placeholder: "Qwen/Qwen2.5-7B-Instruct" },
      { path: "sharedVolume", label: "Shared volume (optional)", type: "lookup", lookup: "sharedvolumes" },
      { path: "storageClassName", label: "StorageClass (optional)", type: "text" },
      { path: "mountPath", label: "Mount path", type: "text", defaultValue: "/mnt/public" },
      { path: "syncCron", label: "Sync cron (optional)", type: "text", placeholder: "0 3 * * *" },
    ],
  },
  {
    id: "models",
    kind: "Model",
    singular: "model",
    apiVersion: "catalog.scclabs.dev/v1alpha1",
    label: "Models",
    category: "assets",
    namespaced: true,
    specWorkspace: true,
    description: "Model catalog entries tracking architecture family, parameters, visibility, and versions.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Family / Params", mono: true, value: (o) => `${str(o, "spec.family")} · ${str(o, "spec.parameterCount")}` },
      { label: "Visibility", mono: true, value: (o) => str(o, "spec.visibility") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "Qwen2.5 7B" },
      { path: "visibility", label: "Visibility", type: "select", defaultValue: "workspace", options: ["workspace", "public"] },
      { path: "family", label: "Model family", type: "text", placeholder: "qwen2.5" },
      { path: "parameterCount", label: "Parameters", type: "text", placeholder: "7B" },
      { path: "modalities", label: "Modalities (CSV)", type: "csv", placeholder: "text, code" },
      { path: "license", label: "License", type: "text", placeholder: "Apache-2.0" },
      { path: "description", label: "Description", type: "text" },
      { path: "tags", label: "Tags (CSV)", type: "csv", placeholder: "llm, instruct" },
    ],
  },
  {
    id: "modelversions",
    kind: "ModelVersion",
    singular: "modelversion",
    apiVersion: "catalog.scclabs.dev/v1alpha1",
    label: "Model versions",
    category: "assets",
    namespaced: true,
    description: "Immutable versioned model artifacts pulled from HF, S3, SharedVolume, or OCI.",
    columns: [
      { label: "Model / Ver", mono: true, value: (o) => `${str(o, "spec.model")} @ ${str(o, "spec.version")}` },
      { label: "Source", mono: true, value: (o) => `${str(o, "spec.sourceType")}: ${str(o, "spec.source")}` },
      { label: "Mount", mono: true, value: (o) => str(o, "spec.mountPath") },
    ],
    fields: [
      { path: "model", label: "Model", type: "lookup", lookup: "models", required: true },
      { path: "version", label: "Version", type: "text", required: true, placeholder: "v1.0.0" },
      {
        path: "sourceType",
        label: "Source type",
        type: "select",
        required: true,
        defaultValue: "HF",
        options: ["HF", "S3", "SharedVolume", "OCI"],
      },
      { path: "source", label: "Source", type: "text", required: true, placeholder: "Qwen/Qwen2.5-7B-Instruct" },
      { path: "revision", label: "Revision", type: "text", placeholder: "main" },
      { path: "mountPath", label: "Mount path", type: "text", defaultValue: "/mnt/models" },
      { path: "sharedVolume", label: "Shared volume (optional)", type: "lookup", lookup: "sharedvolumes" },
      { path: "format", label: "Format", type: "text", placeholder: "safetensors" },
      { path: "pullPolicy", label: "Pull policy", type: "select", defaultValue: "IfNotPresent", options: ["IfNotPresent", "Always"] },
    ],
  },
  {
    id: "datasets",
    kind: "Dataset",
    singular: "dataset",
    apiVersion: "catalog.scclabs.dev/v1alpha1",
    label: "Datasets",
    category: "assets",
    namespaced: true,
    specWorkspace: true,
    description: "Dataset catalog entries for pretraining, SFT, RL trajectories, and evaluation.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Kind / Task", mono: true, value: (o) => `${str(o, "spec.kind")} · ${str(o, "spec.task")}` },
      { label: "Visibility", mono: true, value: (o) => str(o, "spec.visibility") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "Math SFT Corpus" },
      {
        path: "kind",
        label: "Dataset kind",
        type: "select",
        defaultValue: "sft",
        options: ["pretrain", "sft", "rl-trajectory", "eval", "raw"],
      },
      { path: "visibility", label: "Visibility", type: "select", defaultValue: "workspace", options: ["workspace", "public"] },
      { path: "task", label: "Task", type: "text", placeholder: "math-reasoning" },
      { path: "description", label: "Description", type: "text" },
      { path: "tags", label: "Tags (CSV)", type: "csv", placeholder: "sft, chinese" },
    ],
  },
  {
    id: "datasetversions",
    kind: "DatasetVersion",
    singular: "datasetversion",
    apiVersion: "catalog.scclabs.dev/v1alpha1",
    label: "Dataset versions",
    category: "assets",
    namespaced: true,
    description: "Immutable versioned dataset snapshots synced from HF, S3, SharedVolume, or OCI.",
    columns: [
      { label: "Dataset / Ver", mono: true, value: (o) => `${str(o, "spec.dataset")} @ ${str(o, "spec.version")}` },
      { label: "Source", mono: true, value: (o) => `${str(o, "spec.sourceType")}: ${str(o, "spec.source")}` },
      { label: "Mount", mono: true, value: (o) => str(o, "spec.mountPath") },
    ],
    fields: [
      { path: "dataset", label: "Dataset", type: "lookup", lookup: "datasets", required: true },
      { path: "version", label: "Version", type: "text", required: true, placeholder: "v1.0.0" },
      {
        path: "sourceType",
        label: "Source type",
        type: "select",
        required: true,
        defaultValue: "HF",
        options: ["HF", "S3", "SharedVolume", "OCI"],
      },
      { path: "source", label: "Source", type: "text", required: true, placeholder: "openai/gsm8k" },
      { path: "revision", label: "Revision", type: "text", placeholder: "main" },
      { path: "mountPath", label: "Mount path", type: "text", defaultValue: "/mnt/datasets" },
      { path: "sharedVolume", label: "Shared volume (optional)", type: "lookup", lookup: "sharedvolumes" },
      { path: "format", label: "Format", type: "text", placeholder: "parquet" },
    ],
  },

  // ==================== 6. Network, Gateway & Metering ====================
  {
    id: "sshgateways",
    kind: "SSHGateway",
    singular: "sshgateway",
    apiVersion: "gateway.scclabs.dev/v1alpha1",
    label: "SSH gateways",
    category: "network",
    namespaced: false,
    description: "Shared or billable workspace-dedicated SSH bastion exposing DevBoxes with source-IP preservation.",
    columns: [
      {
        label: "Tenancy",
        mono: true,
        value: (o) => {
          const mode = str(o, "spec.tenancyMode");
          const ws = str(o, "spec.workspace");
          return mode === "Dedicated" ? `Dedicated (${ws})` : "Shared";
        },
      },
      { label: "Host / Port", mono: true, value: (o) => `${str(o, "spec.host")}:${str(o, "spec.listenPort")}` },
      { label: "Port range", mono: true, value: (o) => str(o, "spec.portRange") },
    ],
    fields: [
      {
        path: "tenancyMode",
        label: "Tenancy mode",
        type: "select",
        defaultValue: "Shared",
        options: ["Shared", "Dedicated"],
        help: "Shared serves all workspaces; Dedicated binds to one billable workspace and pushes allowlists to LoadBalancerSourceRanges.",
      },
      {
        path: "workspace",
        label: "Dedicated workspace",
        type: "lookup",
        lookup: "workspaces",
        showWhen: (v) => v.tenancyMode === "Dedicated",
      },
      {
        path: "tier",
        label: "Gateway tier (optional)",
        type: "text",
        placeholder: "dedicated-ssh",
        showWhen: (v) => v.tenancyMode === "Dedicated",
      },
      {
        path: "billingMode",
        label: "Billing mode",
        type: "select",
        defaultValue: "subscription",
        options: ["subscription", "elastic", "free"],
        showWhen: (v) => v.tenancyMode === "Dedicated",
      },
      { path: "host", label: "External host", type: "text", required: true, placeholder: "ssh.dev1.bz1.paratera.com" },
      {
        path: "serviceType",
        label: "Service type",
        type: "select",
        defaultValue: "LoadBalancer",
        options: ["LoadBalancer", "NodePort", "ClusterIP"],
      },
      {
        path: "externalTrafficPolicy",
        label: "External traffic policy",
        type: "select",
        defaultValue: "Local",
        options: ["Local", "Cluster"],
        help: "Local preserves real client source IPs for workspace ACL enforcement.",
      },
      { path: "loadBalancerSourceRanges", label: "LoadBalancer source ranges (CSV)", type: "csv", placeholder: "203.0.113.0/24" },
      { path: "proxyProtocol", label: "PROXY protocol v2", type: "boolean", defaultValue: false },
      { path: "listenPort", label: "Listen port", type: "number", defaultValue: 22 },
      { path: "portRange", label: "Public port range", type: "text", defaultValue: "30000-40000" },
      { path: "hostKeySecretRef", label: "Host key secret ref", type: "text" },
      { path: "authorizedKeysSecretRef", label: "Authorized keys secret ref", type: "text" },
    ],
  },
  {
    id: "sshroutes",
    kind: "SSHRoute",
    singular: "sshroute",
    apiVersion: "gateway.scclabs.dev/v1alpha1",
    label: "SSH routes",
    category: "network",
    namespaced: true,
    specWorkspace: true,
    description: "Per-workload SSH / TCP routes bound through a shared or dedicated SSHGateway with client-IP ACLs.",
    columns: [
      {
        label: "Gateway",
        mono: true,
        value: (o) => {
          const gw = str(o, "status.gatewayName");
          if (gw !== "—") return gw;
          const ref = str(o, "spec.gatewayRef");
          return ref !== "—" ? ref : "auto";
        },
      },
      { label: "Target", mono: true, value: (o) => `${str(o, "spec.targetKind")}/${str(o, "spec.targetName")}:${str(o, "spec.targetPort")}` },
      { label: "Protocol / Auth", mono: true, value: (o) => `${str(o, "spec.protocol")} · ${str(o, "spec.authMode")}` },
      {
        label: "Public",
        mono: true,
        value: (o) => {
          const url = str(o, "status.url");
          if (url !== "—") return url;
          const host = str(o, "status.host");
          const port = getPath(o, "status.port");
          if (host !== "—") return port ? `${host}:${String(port)}` : host;
          return str(o, "spec.hostname") !== "—" ? str(o, "spec.hostname") : str(o, "spec.publicPort");
        },
      },
    ],
    fields: [
      { path: "gatewayRef", label: "SSH gateway (optional)", type: "lookup", lookup: "sshgateways" },
      {
        path: "targetKind",
        label: "Target kind",
        type: "select",
        required: true,
        defaultValue: "devbox",
        options: ["devbox", "infer", "train", "pod", "service"],
      },
      { path: "targetName", label: "Target name", type: "text", required: true, placeholder: "my-devbox" },
      { path: "targetPort", label: "Target port", type: "number", defaultValue: 22 },
      { path: "protocol", label: "Protocol", type: "select", defaultValue: "tcp", options: ["tcp", "http", "https"] },
      {
        path: "authMode",
        label: "Auth mode",
        type: "select",
        defaultValue: "public-key",
        options: ["public-key", "token", "none"],
      },
      { path: "hostname", label: "Hostname (optional)", type: "text", placeholder: "app.dev1.example.com" },
      { path: "publicPort", label: "Public port (optional)", type: "number" },
      { path: "allowedCIDRs", label: "Client allow CIDRs (CSV)", type: "csv", placeholder: "203.0.113.0/24" },
      { path: "deniedCIDRs", label: "Client deny CIDRs (CSV)", type: "csv", placeholder: "203.0.113.99/32" },
    ],
  },
  {
    id: "httpgateways",
    kind: "HTTPGateway",
    singular: "httpgateway",
    apiVersion: "gateway.scclabs.dev/v1alpha1",
    label: "HTTP gateways",
    category: "network",
    namespaced: false,
    description: "Shared or billable workspace-dedicated L7 HTTP/HTTPS entry point backed exclusively by Kubernetes Gateway API.",
    columns: [
      {
        label: "Tenancy",
        mono: true,
        value: (o) => {
          const mode = str(o, "spec.tenancyMode");
          const ws = str(o, "spec.workspace");
          return mode === "Dedicated" ? `Dedicated (${ws})` : "Shared";
        },
      },
      { label: "Class", mono: true, value: (o) => str(o, "spec.gatewayClassName") },
      { label: "Base domain", mono: true, value: (o) => str(o, "spec.baseDomain") },
      { label: "Routes", mono: true, value: (o) => String(numVal(o, "status.attachedRoutes")) },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "Cluster L7 Gateway" },
      {
        path: "tenancyMode",
        label: "Tenancy mode",
        type: "select",
        defaultValue: "Shared",
        options: ["Shared", "Dedicated"],
        help: "Shared serves multiple workspaces; Dedicated binds to one billable workspace and emits gateway-hour metering records.",
      },
      {
        path: "workspace",
        label: "Dedicated workspace",
        type: "lookup",
        lookup: "workspaces",
        showWhen: (v) => v.tenancyMode === "Dedicated",
      },
      {
        path: "tier",
        label: "Gateway tier (optional)",
        type: "text",
        placeholder: "dedicated-http",
        showWhen: (v) => v.tenancyMode === "Dedicated",
      },
      {
        path: "billingMode",
        label: "Billing mode",
        type: "select",
        defaultValue: "subscription",
        options: ["subscription", "elastic", "free"],
        showWhen: (v) => v.tenancyMode === "Dedicated",
      },
      { path: "gatewayClassName", label: "GatewayClass", type: "text", required: true, defaultValue: "cilium", placeholder: "cilium" },
      { path: "namespace", label: "Gateway namespace (optional)", type: "text", placeholder: "kubeport-system" },
      {
        path: "dataPlaneNamespace",
        label: "Data-plane namespace (optional)",
        type: "text",
        placeholder: "envoy-gateway-system",
        help: "Namespace where gateway proxy pods run; auto-allowed in workspace ingress policies.",
      },
      {
        path: "policyDialect",
        label: "Policy dialect",
        type: "select",
        defaultValue: "Auto",
        options: ["Auto", "EnvoyGateway", "Cilium", "Annotations"],
      },
      {
        path: "trustedProxyHops",
        label: "Trusted proxy hops (optional)",
        type: "number",
        min: 0,
        max: 10,
        integer: true,
        placeholder: "0",
        help: "Number of upstream L7 proxies for X-Forwarded-For client-IP extraction in Envoy ClientTrafficPolicy.",
      },
      { path: "proxyProtocol", label: "PROXY protocol", type: "boolean", defaultValue: false },
      { path: "baseDomain", label: "Base domain (optional)", type: "text", placeholder: "apps.cluster.example.com" },
      { path: "httpPort", label: "HTTP port", type: "number", min: 1, max: 65535, integer: true, defaultValue: 80 },
      { path: "httpsPort", label: "HTTPS port", type: "number", min: 1, max: 65535, integer: true, defaultValue: 443 },
      { path: "tlsSecretRef", label: "TLS secret ref (optional)", type: "text", placeholder: "wildcard-tls" },
      {
        path: "allowedWorkspaces",
        label: "Allowed workspaces (CSV)",
        type: "csv",
        placeholder: "team-a, team-b",
        help: "Leave empty to allow all workspaces on Shared gateways.",
        showWhen: (v) => v.tenancyMode !== "Dedicated",
      },
    ],
  },
  {
    id: "gatewayroutes",
    kind: "GatewayRoute",
    singular: "gatewayroute",
    apiVersion: "gateway.scclabs.dev/v1alpha1",
    label: "Gateway routes",
    category: "network",
    namespaced: true,
    specWorkspace: true,
    description: "Workspace-scoped HTTP/HTTPS route compiled into a Kubernetes Gateway API HTTPRoute and edge SecurityPolicy.",
    columns: [
      {
        label: "Gateway",
        mono: true,
        value: (o) => {
          const gw = str(o, "spec.gatewayRef");
          return gw !== "—" ? gw : "default";
        },
      },
      {
        label: "Endpoint",
        mono: true,
        value: (o) => {
          const url = str(o, "status.url");
          return url !== "—" ? url : str(o, "spec.host");
        },
      },
      {
        label: "Target",
        mono: true,
        value: (o) => {
          const kind = str(o, "spec.targetKind");
          const name = str(o, "spec.targetName");
          const port = getPath(o, "spec.targetPort");
          return `${kind !== "—" ? kind : "infer"}/${name}${port ? `:${port}` : ""}`;
        },
      },
      {
        label: "Auth / TLS",
        mono: true,
        value: (o) => {
          const auth = str(o, "spec.authMode");
          const tls = boolVal(o, "spec.tlsEnabled");
          return `${auth !== "—" ? auth : "none"} · ${tls ? "HTTPS" : "HTTP"}`;
        },
      },
    ],
    actions: [
      { id: "disable", label: "Disable", verb: "disable", show: (o) => !boolVal(o, "spec.disabled") },
      { id: "enable", label: "Enable", verb: "enable", tone: "primary", show: (o) => boolVal(o, "spec.disabled") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "Qwen Serving API" },
      { path: "gatewayRef", label: "HTTP gateway (optional)", type: "lookup", lookup: "httpgateways" },
      { path: "sectionName", label: "Section name (optional)", type: "text", placeholder: "https" },
      { path: "host", label: "Hostname (optional)", type: "text", placeholder: "qwen.team-a.example.com" },
      { path: "path", label: "Path", type: "text", defaultValue: "/" },
      {
        path: "pathType",
        label: "Path type",
        type: "select",
        defaultValue: "Prefix",
        options: ["Prefix", "Exact"],
      },
      {
        path: "targetKind",
        label: "Target kind",
        type: "select",
        required: true,
        defaultValue: "infer",
        options: ["infer", "devbox", "service"],
      },
      { path: "targetName", label: "Target name", type: "text", required: true, placeholder: "qwen-serving" },
      { path: "targetPort", label: "Target port (optional)", type: "number", placeholder: "8000" },
      { path: "tlsEnabled", label: "Enable TLS (HTTPS)", type: "boolean", defaultValue: false },
      {
        path: "authMode",
        label: "Auth mode",
        type: "select",
        defaultValue: "none",
        options: ["none", "sts-jwt", "api-key"],
      },
      { path: "allowedCIDRs", label: "Client allow CIDRs (CSV)", type: "csv", placeholder: "203.0.113.0/24" },
      { path: "deniedCIDRs", label: "Client deny CIDRs (CSV)", type: "csv", placeholder: "203.0.113.99/32" },
      { path: "disabled", label: "Start disabled", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "networkaccesspolicies",
    kind: "NetworkAccessPolicy",
    singular: "networkaccesspolicy",
    apiVersion: "gateway.scclabs.dev/v1alpha1",
    label: "Network access lists",
    category: "network",
    namespaced: true,
    specWorkspace: true,
    description: "Workspace-scoped network allowlists and blocklists enforced via Cilium / NetworkPolicy and gateway client-IP ACLs.",
    columns: [
      { label: "Mode", mono: true, value: (o) => str(o, "spec.mode") },
      {
        label: "Direction",
        mono: true,
        value: (o) => {
          const d = str(o, "spec.direction");
          return d !== "—" ? d : "Egress";
        },
      },
      {
        label: "Engine",
        mono: true,
        value: (o) => str(o, "status.engine"),
      },
      {
        label: "Targets",
        mono: true,
        value: (o) => {
          const cidrs = Array.isArray(getPath(o, "spec.cidrs"))
            ? (getPath(o, "spec.cidrs") as unknown[]).map(String).filter(Boolean)
            : [];
          const domains = Array.isArray(getPath(o, "spec.domains"))
            ? (getPath(o, "spec.domains") as unknown[]).map(String).filter(Boolean)
            : [];
          const all = [...cidrs, ...domains];
          if (all.length === 0) return "—";
          if (all.length <= 2) return all.join(", ");
          return `${all.slice(0, 2).join(", ")} (+${all.length - 2})`;
        },
      },
      {
        label: "Ports",
        mono: true,
        value: (o) => {
          const ports = Array.isArray(getPath(o, "spec.ports"))
            ? (getPath(o, "spec.ports") as unknown[]).map(String).filter(Boolean)
            : [];
          if (ports.length === 0) return "All";
          const proto = String(getPath(o, "spec.protocol") ?? "TCP") || "TCP";
          return `${proto}: ${ports.join(", ")}`;
        },
      },
      {
        label: "Enforced",
        mono: true,
        value: (o) => {
          if (boolVal(o, "spec.disabled")) return "—";
          const cidrs = numVal(o, "status.effectiveCIDRCount");
          const effDomains = numVal(o, "status.effectiveDomainCount");
          const unDomains = numVal(o, "status.unenforcedDomainCount");
          const parts: string[] = [];
          if (cidrs > 0) parts.push(`${cidrs} CIDR`);
          if (effDomains > 0) parts.push(`${effDomains} FQDN`);
          if (unDomains > 0) parts.push(`${unDomains} L7*`);
          return parts.length > 0 ? parts.join(" + ") : "—";
        },
      },
    ],
    actions: [
      { id: "disable", label: "Disable", verb: "disable", show: (o) => !boolVal(o, "spec.disabled") },
      { id: "enable", label: "Enable", verb: "enable", tone: "primary", show: (o) => boolVal(o, "spec.disabled") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", placeholder: "Internal PyPI allowlist" },
      {
        path: "mode",
        label: "Access mode",
        type: "select",
        required: true,
        defaultValue: "Allowlist",
        options: ["Allowlist", "Blocklist"],
      },
      {
        path: "direction",
        label: "Traffic direction",
        type: "select",
        required: true,
        defaultValue: "Egress",
        options: ["Egress", "Ingress", "Both"],
      },
      {
        path: "scope",
        label: "Enforcement scope",
        type: "select",
        defaultValue: "All",
        options: ["All", "Pod", "Gateway"],
        help: "For Ingress rules: All enforces on pods + SSH/HTTP gateways; Gateway enforces client-IP ACLs at gateways only.",
      },
      {
        path: "cidrs",
        label: "IP / CIDR list (CSV)",
        type: "csv",
        placeholder: "10.0.0.0/8, 203.0.113.10/32",
        help: "IPv4/IPv6 addresses or CIDR blocks; single IPs normalize to /32 or /128.",
      },
      {
        path: "domains",
        label: "Domains (CSV)",
        type: "csv",
        placeholder: "pypi.org, *.huggingface.co",
        help: "Enforced natively via CiliumNetworkPolicy toFQDNs on Egress Allowlists when Cilium is installed.",
      },
      {
        path: "ports",
        label: "Ports (CSV ints)",
        type: "intcsv",
        placeholder: "80, 443",
        help: "Optional destination ports (Blocklist port filtering requires Cilium).",
      },
      { path: "protocol", label: "Protocol", type: "select", defaultValue: "TCP", options: ["TCP", "UDP", "All"] },
      { path: "description", label: "Description", type: "text", placeholder: "Allow outbound access to approved registries" },
      { path: "disabled", label: "Start disabled", type: "boolean", defaultValue: false },
    ],
  },
  {
    id: "usagerecords",
    kind: "UsageRecord",
    singular: "usagerecord",
    apiVersion: "metering.scclabs.dev/v1alpha1",
    label: "Usage records",
    category: "management",
    namespaced: true,
    specWorkspace: true,
    description: "Metered resource consumption windows recorded per workload for usage tracking and audit.",
    columns: [
      { label: "Metric", mono: true, value: (o) => str(o, "spec.metric") },
      { label: "Workload", mono: true, value: (o) => `${str(o, "spec.workloadKind")}/${str(o, "spec.workloadName")}` },
      { label: "Quantity", mono: true, value: (o) => str(o, "spec.quantity") },
      { label: "Window start", mono: true, value: (o) => str(o, "spec.windowStart") },
    ],
    fields: [
      { path: "cluster", label: "Cluster", type: "text", required: true, placeholder: "local" },
      {
        path: "metric",
        label: "Metric",
        type: "select",
        required: true,
        defaultValue: "gpu-hour",
        options: ["gpu-hour", "cpu-hour", "storage-gib-hour", "registry-gib", "object-gib", "sandbox-second", "gateway-hour"],
      },
      { path: "quantity", label: "Quantity", type: "text", required: true, defaultValue: "1.0" },
      { path: "workloadKind", label: "Workload kind", type: "text", placeholder: "DevBox" },
      { path: "workloadName", label: "Workload name", type: "text", placeholder: "dev-1" },
      { path: "windowStart", label: "Window start (RFC3339)", type: "text", required: true, defaultValue: "2026-01-01T00:00:00Z" },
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
 * The `checkpoint` block a TrainJob create sends, or undefined without a volume.
 * `path` is sent only when the operator typed one: an empty path lets the server
 * default to /mnt/shared/checkpoints/<job name>, so two jobs on one volume never
 * share a directory. There is no `keep`; the platform never reads it.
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

  if (
    (def.id === "sshgateways" || def.id === "httpgateways") &&
    values.tenancyMode === "Dedicated"
  ) {
    const dedWs = typeof values.workspace === "string" ? values.workspace.trim() : "";
    if (!dedWs) {
      return {
        error: zh
          ? "独占（Dedicated）网关必须选择所属工作空间。"
          : "Dedicated workspace is required when Tenancy mode is Dedicated.",
      };
    }
  }

  const payload: Record<string, unknown> = {
    name: trimmedName,
    ...(def.specWorkspace && workspace.trim() ? { workspace: workspace.trim() } : {}),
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
      const nums = text
        .split(",")
        .map((s) => Number(s.trim()))
        .filter((n) => !Number.isNaN(n));
      if (nums.length === 0) {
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
    } else {
      setPath(payload, f.path, text);
    }
  }

  if (def.id === "imagebuilds") {
    const ctx = payload.buildContext as Record<string, unknown> | undefined;
    if (ctx && typeof ctx.gitURL === "string" && ctx.gitURL.trim()) {
      ctx.type = "Git";
    } else {
      delete payload.buildContext;
    }
  }

  return { payload };
}

/** Build a clean K8s manifest from guided form state (legacy compatibility). */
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
