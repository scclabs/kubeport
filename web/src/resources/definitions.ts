/**
 * Declarative schema definitions for kubeport's 27 whitelisted resources.
 *
 * One typed table drives the sidebar, list columns, guided create forms,
 * lifecycle actions and log support, so a resource can never appear in the UI
 * unless it is also in `contracts/policy.go` — the gateway rejects anything
 * else. Business semantics stay in the operators; this file only describes
 * which fields a human may type and which columns are worth showing.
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
  { id: "assets", label: "Assets", subtitle: "images, models, datasets, storage" },
  { id: "network", label: "Network", subtitle: "ssh gateways and routes" },
  { id: "resources", label: "Resources", subtitle: "workspaces, resource pools, instance types" },
  { id: "management", label: "Management", subtitle: "metering and audit records" },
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
    id: "workloads",
    category: "compute",
    visualId: "devboxes",
    defaultTab: "devboxes",
    tabs: ["devboxes", "traintasks", "traintaskgroups", "benchmarksuites", "inferenceservices"],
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
    tabs: ["clustermodels", "clustermodelpools", "clusterdatasets", "clusterdatasetpools"],
  },
  {
    id: "storage",
    category: "assets",
    visualId: "persistentvolumeclaims",
    defaultTab: "persistentvolumeclaims",
    tabs: ["persistentvolumeclaims", "fileservers"],
  },
  {
    id: "network",
    category: "network",
    visualId: "sshgateways",
    defaultTab: "sshgateways",
    tabs: ["sshgateways", "sshgatewayclasses", "sshroutes"],
  },
  {
    id: "resources",
    category: "resources",
    visualId: "resourcepools",
    defaultTab: "resourcepools",
    tabs: ["workspaces", "resourcepools", "instancetypes"],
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
    visualId: "resourceusages",
    defaultTab: "resourceusages",
    tabs: ["resourceusages", "resourcemeters", "devboxcommits", "devboxoperations"],
  },
];

export function findTabGroupForResource(resourceId: string): ResourceTabGroup | undefined {
  return RESOURCE_TAB_GROUPS.find((g) => g.tabs.includes(resourceId));
}

export type LookupSource = "workspaces" | "resourcepools" | "instancetypes";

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
  /** Only a cluster admin may write, even though the kind is namespaced. */
  adminOnly?: boolean;
  /** Whether `GET …/{name}:logs` is supported by the gateway. */
  hasLogs?: boolean;
  /** Whether the workload exposes the interactive sandbox drawer. */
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
    return v.length > 0 ? v.join(", ") : "—";
  }
  return String(v);
}

function boolVal(obj: unknown, path: string): boolean {
  return getPath(obj, path) === true;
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


export const RESOURCES: ResourceDef[] = [
  // ==================== Tenancy & capacity ====================
  {
    id: "workspaces",
    kind: "Workspace",
    singular: "workspace",
    apiVersion: "workspace.scclabs.dev/v1alpha1",
    label: "Workspaces",
    category: "resources",
    namespaced: false,
    adminOnly: true,
    description:
      "Tenant isolation boundary: owns a Kubernetes namespace, compute quotas, resource pools and network policy.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Namespace", mono: true, value: (o) => str(o, "spec.namespace") || str(o, "status.namespace") },
      { label: "Pools", mono: true, value: (o) => str(o, "spec.resourcePools") },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "AI Research Team" },
      { path: "resourcePools", label: "Resource pools (CSV)", type: "csv", placeholder: "gpu-h20, cpu-shared" },
      { path: "storagePools", label: "Storage pools (CSV)", type: "csv", placeholder: "lustre-fast" },
      { path: "quota.maxStorageGiB", label: "Max storage GiB", type: "number", min: 0, integer: true },
      { path: "quota.maxPods", label: "Max pods", type: "number", min: 0, integer: true },
      {
        path: "network.egressMode",
        label: "Egress mode",
        type: "select",
        options: ["AllowAll", "Allowlist", "Blocklist", "DenyAll"],
        defaultValue: "AllowAll",
      },
      { path: "suspend", label: "Suspend all workloads", type: "boolean", defaultValue: false },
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
    description: "Node pools grouping CPU or GPU capacity with provisioning tier and RDMA flags.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Provisioning", mono: true, value: (o) => str(o, "spec.provisioning") || "ondemand" },
      {
        label: "GPUs (free/total)",
        mono: true,
        value: (o) => {
          const m = poolMetrics(o);
          return `${m.freeGPU}/${m.totalGPU}`;
        },
      },
      { label: "RDMA", mono: true, value: (o) => (boolVal(o, "spec.rdma") ? "enabled" : "off") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "H20 Pool" },
      {
        path: "provisioning",
        label: "Provisioning tier",
        type: "select",
        defaultValue: "ondemand",
        options: ["ondemand", "tidal", "iaas-spot", "shared-devbox"],
      },
      { path: "gpuModel", label: "GPU model", type: "text", placeholder: "H20" },
      { path: "rdma", label: "RDMA fabric enabled", type: "boolean", defaultValue: false },
      { path: "hotSpareNodes", label: "Hot spare nodes", type: "number", min: 0, integer: true },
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
    description: "Flavor catalog: CPU, memory, GPU count/model and schedulable capacity per pool.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "CPU", mono: true, value: (o) => str(o, "spec.cpu") },
      { label: "Memory", mono: true, value: (o) => str(o, "spec.memory") },
      { label: "GPU", mono: true, value: (o) => str(o, "spec.gpu") || "0" },
      { label: "GPU model", mono: true, value: (o) => str(o, "spec.gpuModel") },
      { label: "RDMA", mono: true, value: (o) => (boolVal(o, "spec.rdma") ? "yes" : "no") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true, placeholder: "H20 x8" },
      { path: "cpu", label: "CPU (e.g. 128)", type: "text", required: true, placeholder: "128" },
      { path: "memory", label: "Memory (e.g. 1024Gi)", type: "text", required: true, placeholder: "1024Gi" },
      { path: "gpu", label: "GPUs per node", type: "number", min: 0, integer: true, defaultValue: 0 },
      { path: "gpuModel", label: "GPU model", type: "text", placeholder: "H20" },
      { path: "rdma", label: "RDMA", type: "boolean", defaultValue: false },
      { path: "ephemeralStorage", label: "Ephemeral storage", type: "text", placeholder: "500Gi" },
    ],
  },

  // ==================== DevBox ====================
  {
    id: "devboxes",
    kind: "DevBox",
    singular: "devbox",
    apiVersion: "devbox.scclabs.dev/v1alpha1",
    label: "DevBoxes",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    description: "Interactive development container with persistent root disk and SSH/HTTP access.",
    columns: [
      { label: "Image", mono: true, value: (o) => str(o, "spec.image") },
      { label: "Desired", mono: true, value: (o) => str(o, "spec.desiredState") || "Running" },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "image", label: "Image", type: "text", required: true, placeholder: "registry/pytorch:2.6" },
      { path: "displayName", label: "Display name", type: "text" },
      { path: "desiredState", label: "Desired state", type: "select", options: ["Running", "Stopped"], defaultValue: "Running" },
      { path: "command", label: "Command", type: "argv", placeholder: "sleep infinity" },
      { path: "args", label: "Arguments", type: "argv" },
      { path: "rootDisk", label: "Root disk", type: "text", placeholder: "100Gi" },
      { path: "shmSizePercent", label: "Shared memory %", type: "number", min: 0, max: 100, integer: true },
    ],
  },
  {
    id: "devboxcommits",
    kind: "DevBoxCommit",
    singular: "devboxcommit",
    apiVersion: "devbox.scclabs.dev/v1alpha1",
    label: "DevBox commits",
    category: "management",
    namespaced: true,
    description: "Snapshots a DevBox filesystem into a reusable image.",
    columns: [
      { label: "DevBox", mono: true, value: (o) => str(o, "spec.devBoxName") },
      { label: "Destination", mono: true, value: (o) => str(o, "spec.destination") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "devBoxName", label: "DevBox name", type: "text", required: true },
      { path: "destination", label: "Destination image", type: "text", required: true, placeholder: "registry/team/devbox:snapshot" },
      { path: "compression", label: "Compression", type: "select", options: ["", "gzip", "zstd"] },
      { path: "ttlSecondsAfterFinished", label: "TTL seconds", type: "number", min: 0, integer: true },
    ],
  },
  {
    id: "devboxoperations",
    kind: "DevBoxOperation",
    singular: "devboxoperation",
    apiVersion: "devbox.scclabs.dev/v1alpha1",
    label: "DevBox operations",
    category: "management",
    namespaced: true,
    description: "Asynchronous DevBox operation record (start, stop, commit, restore).",
    columns: [
      { label: "DevBox", mono: true, value: (o) => str(o, "spec.devBoxName") },
      { label: "Type", mono: true, value: (o) => str(o, "spec.type") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "devBoxName", label: "DevBox name", type: "text", required: true },
      { path: "type", label: "Operation", type: "select", required: true, options: ["Start", "Stop", "Commit", "Restore"] },
      { path: "targetImage", label: "Target image", type: "text" },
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
    description: "Pulls and pins a container image onto selected nodes ahead of scheduling.",
    columns: [
      { label: "Image", mono: true, value: (o) => str(o, "spec.image") },
      { label: "Concurrency", mono: true, value: (o) => str(o, "spec.maxConcurrency") },
      { label: "Pinned", mono: true, value: (o) => (boolVal(o, "spec.pinImage") ? "yes" : "no") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "image", label: "Image", type: "text", required: true },
      { path: "maxConcurrency", label: "Max concurrency", type: "number", min: 1, integer: true },
      { path: "pinImage", label: "Pin image", type: "boolean", defaultValue: false },
      { path: "ttlHoursAfterComplete", label: "TTL hours after complete", type: "number", min: 0, integer: true },
    ],
  },

  // ==================== Image builds ====================
  {
    id: "imagebuilds",
    kind: "ImageBuild",
    singular: "imagebuild",
    apiVersion: "imgbuild.scclabs.dev/v1alpha1",
    label: "Image builds",
    category: "assets",
    namespaced: true,
    hasLogs: true,
    description: "Builds a container image from a Git context or Dockerfile and pushes it to a registry.",
    columns: [
      { label: "Destination", mono: true, value: (o) => str(o, "spec.destination") },
      { label: "Source", mono: true, value: (o) => str(o, "spec.source.type") || str(o, "spec.source.gitURL") || str(o, "spec.source.url") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "destination", label: "Destination image", type: "text", required: true, placeholder: "registry/team/app:tag" },
      {
        path: "source",
        label: "Source (JSON)",
        type: "json",
        required: true,
        placeholder: '{"type":"Git","gitURL":"https://github.com/org/repo","ref":"main","dockerfile":"Dockerfile"}',
      },
    ],
  },

  // ==================== TrainJob ====================
  {
    id: "traintasks",
    kind: "TrainTask",
    singular: "traintask",
    apiVersion: "trainjob.scclabs.dev/v1alpha1",
    label: "Training jobs",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    description: "Distributed training job: image, command, workers and GPU flavor.",
    columns: [
      { label: "Image", mono: true, value: (o) => str(o, "spec.image") },
      { label: "Workers", mono: true, value: (o) => str(o, "spec.workers") || "1" },
      { label: "Queue", mono: true, value: (o) => str(o, "spec.queueName") },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "image", label: "Image", type: "text", required: true, placeholder: "registry/pytorch:2.6" },
      { path: "command", label: "Command", type: "argv", required: true, placeholder: "python train.py --epochs 10" },
      { path: "workers", label: "Workers", type: "number", min: 1, integer: true, defaultValue: 1 },
      { path: "gpuType", label: "GPU type", type: "text", placeholder: "H20" },
      { path: "queueName", label: "Queue name", type: "text" },
      { path: "description", label: "Description", type: "textarea" },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
      { path: "rdma", label: "RDMA", type: "boolean", defaultValue: false },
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
    description: "Sweep or group of TrainTasks sharing a template and parallelism limit.",
    columns: [
      { label: "Max parallel", mono: true, value: (o) => str(o, "spec.maxParallelism") },
      { label: "Suspended", mono: true, value: (o) => (boolVal(o, "spec.suspend") ? "yes" : "no") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "maxParallelism", label: "Max parallelism", type: "number", min: 1, integer: true, defaultValue: 1 },
      { path: "suspend", label: "Suspend", type: "boolean", defaultValue: false },
      { path: "template", label: "Template (JSON)", type: "json", placeholder: '{"spec":{"image":"...","command":["..."]}}' },
      { path: "sweep", label: "Sweep (JSON)", type: "json", placeholder: '{"parameters":[...]}' },
    ],
  },
  {
    id: "benchmarksuites",
    kind: "BenchmarkSuite",
    singular: "benchmarksuite",
    apiVersion: "trainjob.scclabs.dev/v1alpha1",
    label: "Benchmark suites",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    description: "Parameterized benchmark run across worker counts for a given image.",
    columns: [
      { label: "Image", mono: true, value: (o) => str(o, "spec.image") },
      { label: "Workers", mono: true, value: (o) => str(o, "spec.workerCounts") },
      { label: "GPU", mono: true, value: (o) => str(o, "spec.gpuType") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "image", label: "Image", type: "text", required: true },
      { path: "workerCounts", label: "Worker counts (CSV)", type: "intcsv", required: true, placeholder: "1,2,4,8" },
      { path: "command", label: "Command", type: "argv" },
      { path: "gpuType", label: "GPU type", type: "text" },
      { path: "queueName", label: "Queue name", type: "text" },
      { path: "rdma", label: "RDMA", type: "boolean", defaultValue: false },
    ],
  },

  // ==================== Inference ====================
  {
    id: "inferenceservices",
    kind: "InferenceService",
    singular: "inferenceservice",
    apiVersion: "infer.scclabs.dev/v1alpha1",
    label: "Inference services",
    category: "compute",
    namespaced: true,
    hasLogs: true,
    description: "Online model serving with engine config, autoscaling and rollout controls.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Engine", mono: true, value: (o) => str(o, "spec.engine.type") || str(o, "spec.engine.name") },
      { label: "Instance", mono: true, value: (o) => str(o, "spec.instanceType") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text" },
      {
        path: "engine",
        label: "Engine (JSON)",
        type: "json",
        required: true,
        placeholder: '{"type":"vllm","image":"registry/vllm:latest","model":"/models/qwen"}',
      },
      { path: "instanceType", label: "Instance type", type: "text", lookup: "instancetypes" },
      { path: "modelRef", label: "Model reference (JSON)", type: "json", placeholder: '{"name":"qwen","namespace":"models"}' },
      {
        path: "billingMode",
        label: "Billing mode",
        type: "select",
        options: ["", "Reserved", "OnDemand"],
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
    description: "Routes a model name to one or more inference backends with visibility and pricing.",
    columns: [
      { label: "Model", mono: true, value: (o) => str(o, "spec.modelName") },
      { label: "Visibility", mono: true, value: (o) => str(o, "spec.visibility") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "modelName", label: "Model name", type: "text", required: true },
      { path: "backends", label: "Backends (JSON)", type: "json", required: true, placeholder: '[{"service":"svc-a","weight":100}]' },
      { path: "visibility", label: "Visibility", type: "select", options: ["", "Public", "Private"] },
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
    description: "Binds a LoRA adapter to a base inference service under an exposed model name.",
    columns: [
      { label: "Exposed model", mono: true, value: (o) => str(o, "spec.exposedModelName") },
      { label: "Base service", mono: true, value: (o) => str(o, "spec.targetBaseServiceRef.name") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "exposedModelName", label: "Exposed model name", type: "text", required: true },
      { path: "adapterArtifactRef", label: "Adapter artifact (JSON)", type: "json", required: true, placeholder: '{"name":"lora-a","namespace":"models"}' },
      { path: "targetBaseServiceRef", label: "Base service (JSON)", type: "json", required: true, placeholder: '{"name":"qwen-svc"}' },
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
    description: "Streams a trained checkpoint into a serving rollout.",
    columns: [
      { label: "Train task", mono: true, value: (o) => str(o, "spec.trainTaskRef.name") },
      { label: "Service", mono: true, value: (o) => str(o, "spec.rolloutServiceRef.name") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "trainTaskRef", label: "Train task (JSON)", type: "json", required: true, placeholder: '{"name":"job-1"}' },
      { path: "rolloutServiceRef", label: "Rollout service (JSON)", type: "json", required: true, placeholder: '{"name":"svc-a"}' },
      { path: "transport", label: "Transport", type: "select", options: ["", "HTTP", "SharedVolume"] },
    ],
  },
  {
    id: "tokenratelimitpolicies",
    kind: "TokenRateLimitPolicy",
    singular: "tokenratelimitpolicy",
    apiVersion: "infer.scclabs.dev/v1alpha1",
    label: "Token rate limits",
    category: "management",
    namespaced: true,
    adminOnly: true,
    description: "Token-per-minute tiers enforced at the inference gateway.",
    columns: [
      { label: "Gateway", mono: true, value: (o) => str(o, "spec.targetGatewayRef.name") },
      { label: "Default tier", mono: true, value: (o) => str(o, "spec.defaultTier") },
      { label: "Tiers", mono: true, value: (o) => str(o, "spec.tiers") },
    ],
    fields: [
      { path: "targetGatewayRef", label: "Gateway (JSON)", type: "json", required: true, placeholder: '{"name":"infer-gw"}' },
      { path: "tiers", label: "Tiers (JSON)", type: "json", required: true, placeholder: '[{"name":"default","rpm":600,"tpm":100000}]' },
      { path: "defaultTier", label: "Default tier", type: "text" },
    ],
  },

  // ==================== Models & datasets ====================
  {
    id: "clustermodels",
    kind: "ClusterModel",
    singular: "clustermodel",
    apiVersion: "modelhub.scclabs.dev/v1alpha1",
    label: "Cluster models",
    category: "assets",
    namespaced: false,
    adminOnly: true,
    description: "Shared model catalog entry backed by a model pool.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Pool", mono: true, value: (o) => str(o, "spec.poolRef.name") },
      { label: "Category", mono: true, value: (o) => str(o, "spec.category") },
      { label: "Versions", mono: true, value: (o) => str(o, "spec.versions") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true },
      { path: "poolRef", label: "Pool reference (JSON)", type: "json", required: true, placeholder: '{"name":"model-pool"}' },
      { path: "versions", label: "Versions (JSON)", type: "json", required: true, placeholder: '[{"name":"v1","path":"qwen/v1"}]' },
      { path: "category", label: "Category", type: "text" },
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
    description: "Storage pool that holds model artifacts for the cluster catalog.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Source", mono: true, value: (o) => str(o, "spec.source.type") },
      { label: "Storage class", mono: true, value: (o) => str(o, "spec.storageClassName") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text" },
      { path: "capacity", label: "Capacity (JSON)", type: "json", required: true, placeholder: '{"storage":"10Ti"}' },
      { path: "namespaceSelector", label: "Namespace selector (JSON)", type: "json", required: true, placeholder: '{"matchLabels":{"team":"ml"}}' },
      { path: "source", label: "Source (JSON)", type: "json", required: true, placeholder: '{"type":"S3","bucket":"models"}' },
      { path: "storageClassName", label: "Storage class", type: "text" },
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
    description: "Shared dataset catalog entry backed by a dataset pool.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Pool", mono: true, value: (o) => str(o, "spec.poolRef.name") },
      { label: "Category", mono: true, value: (o) => str(o, "spec.category") },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text", required: true },
      { path: "poolRef", label: "Pool reference (JSON)", type: "json", required: true, placeholder: '{"name":"dataset-pool"}' },
      { path: "versions", label: "Versions (JSON)", type: "json", required: true, placeholder: '[{"name":"v1","path":"coco/v1"}]' },
      { path: "category", label: "Category", type: "text" },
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
    description: "Storage pool that holds dataset artifacts for the cluster catalog.",
    columns: [
      { label: "Display", value: (o) => str(o, "spec.displayName") },
      { label: "Source", mono: true, value: (o) => str(o, "spec.source.type") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "displayName", label: "Display name", type: "text" },
      { path: "capacity", label: "Capacity (JSON)", type: "json", required: true, placeholder: '{"storage":"20Ti"}' },
      { path: "namespaceSelector", label: "Namespace selector (JSON)", type: "json", required: true, placeholder: '{"matchLabels":{"team":"ml"}}' },
      { path: "source", label: "Source (JSON)", type: "json", required: true, placeholder: '{"type":"S3","bucket":"datasets"}' },
      { path: "storageClassName", label: "Storage class", type: "text" },
    ],
  },

  // ==================== Storage ====================
  {
    id: "persistentvolumeclaims",
    kind: "PersistentVolumeClaim",
    singular: "volume",
    apiVersion: "v1",
    label: "Volumes",
    category: "assets",
    namespaced: true,
    hasLogs: false,
    description: "Namespace volumes; the gateway also reports mount and trash state.",
    columns: [
      { label: "Storage class", mono: true, value: (o) => str(o, "spec.storageClassName") },
      { label: "Size", mono: true, value: (o) => str(o, "spec.resources.requests.storage") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
      { label: "Access", mono: true, value: (o) => str(o, "spec.accessModes") },
    ],
    fields: [
      { path: "storageClassName", label: "Storage class", type: "text", required: true },
      { path: "resources.requests.storage", label: "Size", type: "text", required: true, placeholder: "100Gi" },
      { path: "accessModes", label: "Access modes (CSV)", type: "csv", defaultValue: "ReadWriteOnce" },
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
    description: "Per-namespace WebDAV file gateway for volume browsing.",
    columns: [
      { label: "Auth", mono: true, value: (o) => str(o, "spec.authMode") },
      { label: "Idle timeout", mono: true, value: (o) => str(o, "spec.idleTimeout") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "authMode", label: "Auth mode", type: "select", options: ["", "None", "Token"] },
      { path: "idleTimeout", label: "Idle timeout", type: "text", placeholder: "30m" },
      { path: "volumeSelector", label: "Volume selector (JSON)", type: "json", placeholder: '{"matchLabels":{"app":"demo"}}' },
    ],
  },

  // ==================== Network ====================
  {
    id: "sshgateways",
    kind: "SSHGateway",
    singular: "sshgateway",
    apiVersion: "sshgw.scclabs.dev/v1alpha1",
    label: "SSH gateways",
    category: "network",
    namespaced: true,
    adminOnly: true,
    description: "Shared or dedicated SSH entry point backed by a LoadBalancer service.",
    columns: [
      { label: "Class", mono: true, value: (o) => str(o, "spec.gatewayClassName") },
      { label: "Service", mono: true, value: (o) => str(o, "spec.serviceType") },
      { label: "Host", mono: true, value: (o) => str(o, "status.addresses") || str(o, "spec.externalHost") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "gatewayClassName", label: "Gateway class", type: "text", required: true, placeholder: "sshpiper" },
      { path: "listeners", label: "Listeners (JSON)", type: "json", required: true, placeholder: '[{"name":"ssh","port":2222,"protocol":"TCP"}]' },
      { path: "serviceType", label: "Service type", type: "select", options: ["", "LoadBalancer", "NodePort", "ClusterIP"] },
      { path: "externalHost", label: "External host", type: "text" },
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
    description: "Controller binding for SSH gateways (cluster-scoped).",
    columns: [
      { label: "Controller", mono: true, value: (o) => str(o, "spec.controllerName") },
      { label: "Description", value: (o) => str(o, "spec.description") },
    ],
    fields: [
      { path: "controllerName", label: "Controller name", type: "text", required: true },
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
    description: "Routes an SSH key or hostname to a workload through a gateway.",
    columns: [
      { label: "Gateway", mono: true, value: (o) => str(o, "spec.parentRefs") },
      { label: "Phase", mono: true, value: (o) => phaseOf(o) || "—" },
    ],
    fields: [
      { path: "parentRefs", label: "Parent refs (JSON)", type: "json", required: true, placeholder: '[{"name":"ssh-gw"}]' },
      { path: "rules", label: "Rules (JSON)", type: "json", required: true, placeholder: '[{"publicKeyRef":{"name":"kp-key"}}]' },
    ],
  },

  // ==================== Metering (read-only) ====================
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
      { label: "Meter", mono: true, value: (o) => str(o, "spec.meterRef.name") },
      { label: "Resource", mono: true, value: (o) => str(o, "spec.resourceRef.name") },
      { label: "Window start", mono: true, value: (o) => str(o, "spec.timeRange.start") || str(o, "spec.windowStart") },
      { label: "Window end", mono: true, value: (o) => str(o, "spec.timeRange.end") || str(o, "spec.windowEnd") },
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
    namespaced: true,
    readOnly: true,
    description: "Metering rule: which resources are measured, at what interval, for how long.",
    columns: [
      { label: "Resources", mono: true, value: (o) => str(o, "spec.resources") },
      { label: "Window", mono: true, value: (o) => str(o, "spec.windowDuration") },
      { label: "Interval", mono: true, value: (o) => str(o, "spec.collectionInterval") },
      { label: "Retention", mono: true, value: (o) => str(o, "spec.retentionPeriod") },
    ],
    fields: [],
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
