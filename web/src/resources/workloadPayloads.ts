/**
 * Pure payload builders for `TrainTask` (`training.scclabs.dev/v1alpha1`, v0.13+)
 * and `InferenceDeployment` (`inference.scclabs.dev/v1alpha1`, v0.10+).
 *
 * Both operators use a unified `spec.roles[]` topology with Kubernetes-native
 * `spec.volumes[]` and orthogonal webhook labels/annotations for Workspace
 * InstanceType expansion (`workspace.scclabs.dev/instance-type`) and
 * ModelDock / DataDock mounts (`modeldock.scclabs.dev/mounts`,
 * `datadock.scclabs.dev/mounts`).
 */

import { INSTANCE_TYPE_LABEL, QUEUE_LABEL } from "./devboxPayload";
import type { EnvRow, VolumeRow } from "./WorkloadFormParts";

export const RDMA_LABEL = "workspace.scclabs.dev/rdma";
export const MODELDOCK_MOUNTS_ANNOTATION = "modeldock.scclabs.dev/mounts";
export const DATADOCK_MOUNTS_ANNOTATION = "datadock.scclabs.dev/mounts";

const MOUNT_PATH_RE = /^\/[^ ]*$/;
const OBJECT_STORE_URI_RE = /^(s3|oss|gs|cos|az):\/\//i;

function sanitizeVolumeName(seed: string, index: number, used: Set<string>): string {
  const base =
    seed
      .toLowerCase()
      .replace(/[^a-z0-9-]+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 56) || `vol-${index + 1}`;
  let candidate = base.replace(/-+$/, "") || `vol-${index + 1}`;
  if (!used.has(candidate)) {
    used.add(candidate);
    return candidate;
  }
  let suffix = index + 1;
  while (used.has(`${candidate.slice(0, 58)}-${suffix}`)) {
    suffix += 1;
  }
  candidate = `${candidate.slice(0, 58)}-${suffix}`;
  used.add(candidate);
  return candidate;
}

function buildDockAnnotations(
  modelMounts: Array<{ name: string; mountPath: string; version?: string }>,
  datasetMounts: Array<{ name: string; mountPath: string; version?: string }>,
): Record<string, string> {
  const annotations: Record<string, string> = {};
  if (modelMounts.length > 0) {
    annotations[MODELDOCK_MOUNTS_ANNOTATION] = JSON.stringify(
      modelMounts.map((m) => ({
        name: m.name,
        ...(m.version ? { version: m.version } : {}),
        ...(m.mountPath ? { mountPath: m.mountPath } : {}),
      })),
    );
  }
  if (datasetMounts.length > 0) {
    annotations[DATADOCK_MOUNTS_ANNOTATION] = JSON.stringify(
      datasetMounts.map((d) => ({
        name: d.name,
        ...(d.version ? { version: d.version } : {}),
        ...(d.mountPath ? { mountPath: d.mountPath } : {}),
      })),
    );
  }
  return annotations;
}

/* ---- TrainTask (training.scclabs.dev/v1alpha1) -------------------------- */

export type TrainPresetMode = "PyTorch" | "Ray" | "MPI" | "Plain";

export interface TrainTaskPayloadInput {
  name: string;
  workspace: string;
  description?: string;
  image: string;
  instanceType: string;
  queue?: string;
  workers: string;
  presetMode: TrainPresetMode;
  script: string;
  workingDir?: string;
  rdmaMode?: "auto" | "true" | "false";
  suspend?: boolean;
  autoRestart?: boolean;
  maxRestarts?: string;
  maxRuntimeSeconds?: string;
  retainOnFailureSeconds?: string;
  checkpointDir?: string;
  preStopCommand?: string;
  envRows?: EnvRow[];
  volumes?: VolumeRow[];
  zh?: boolean;
}

export interface PayloadBuildResult {
  payload?: Record<string, unknown>;
  error?: string;
}

export function buildTrainTaskPayload(input: TrainTaskPayloadInput): PayloadBuildResult {
  const zh = input.zh ?? false;
  const trimmedName = input.name.trim();
  const ws = input.workspace.trim();
  const image = input.image.trim();
  const instanceType = input.instanceType.trim();

  if (!image) {
    return { error: zh ? "请选择或输入容器镜像。" : "Select or enter a container image." };
  }
  if (!instanceType) {
    return { error: zh ? "请选择计算规格 (InstanceType)。" : "Select an instance type." };
  }

  const w = Number(input.workers);
  if (!Number.isInteger(w) || w < 1 || w > 256) {
    return {
      error: zh ? "Worker 节点数必须为 1–256 的整数。" : "Workers must be an integer between 1 and 256.",
    };
  }

  const scriptText = input.script.trim();
  if (!scriptText) {
    return { error: zh ? "请填写启动脚本。" : "Startup script is required." };
  }

  const allVolumes = input.volumes ?? [];
  const pvcMounts = allVolumes.filter((v) => v.kind === "pvc" && v.name.trim());
  for (const m of pvcMounts) {
    if (!MOUNT_PATH_RE.test(m.mountPath.trim())) {
      return {
        error: zh
          ? `PVC ${m.name} 的挂载路径必须以 / 开头且不能包含空格。`
          : `Mount path for PVC ${m.name} must start with '/' and contain no spaces.`,
      };
    }
  }

  const modelRows = allVolumes.filter((v) => v.kind === "modelCache" && v.name.trim());
  for (const m of modelRows) {
    if (m.mountPath.trim() && !MOUNT_PATH_RE.test(m.mountPath.trim())) {
      return {
        error: zh
          ? `模型 ${m.name} 的挂载路径必须以 / 开头且不能包含空格。`
          : `Mount path for model ${m.name} must start with '/' and contain no spaces.`,
      };
    }
  }

  const datasetRows = allVolumes.filter((v) => v.kind === "dataset" && v.name.trim());
  for (const d of datasetRows) {
    if (d.mountPath.trim() && !MOUNT_PATH_RE.test(d.mountPath.trim())) {
      return {
        error: zh
          ? `数据集 ${d.name} 的挂载路径必须以 / 开头且不能包含空格。`
          : `Mount path for dataset ${d.name} must start with '/' and contain no spaces.`,
      };
    }
  }

  const usedVolNames = new Set<string>();
  const specVolumes = pvcMounts.map((v, idx) => ({
    name: sanitizeVolumeName(v.name.trim(), idx, usedVolNames),
    mountPath: v.mountPath.trim(),
    ...(v.subPath.trim() ? { subPath: v.subPath.trim() } : {}),
    ...(v.readOnly ? { readOnly: true } : {}),
    persistentVolumeClaim: { claimName: v.name.trim() },
  }));

  const podAnnotations = buildDockAnnotations(
    modelRows.map((v) => ({
      name: v.name.trim(),
      mountPath: v.mountPath.trim() || `/models/${v.name.trim()}`,
    })),
    datasetRows.map((v) => ({
      name: v.name.trim(),
      mountPath: v.mountPath.trim() || `/datasets/${v.name.trim()}`,
    })),
  );

  const retriesRaw = (input.maxRestarts ?? "").trim();
  const retries = retriesRaw ? Number(retriesRaw) : NaN;
  if (retriesRaw && (!Number.isInteger(retries) || retries < 0 || retries > 100)) {
    return {
      error: zh ? "最大重启次数必须为 0–100 的整数。" : "maxRestarts must be an integer between 0 and 100.",
    };
  }

  const maxRunRaw = (input.maxRuntimeSeconds ?? "").trim();
  const maxRun = maxRunRaw ? Number(maxRunRaw) : NaN;
  if (maxRunRaw && (!Number.isInteger(maxRun) || maxRun < 60 || maxRun > 2592000)) {
    return {
      error: zh
        ? "最大运行时长必须为 60–2592000 秒的整数。"
        : "maxRuntimeSeconds must be an integer between 60 and 2592000.",
    };
  }

  const debugHoldRaw = (input.retainOnFailureSeconds ?? "").trim();
  const debugHold = debugHoldRaw ? Number(debugHoldRaw) : NaN;
  if (debugHoldRaw && (!Number.isInteger(debugHold) || debugHold < 0 || debugHold > 86400)) {
    return {
      error: zh
        ? "失败保留现场时长必须为 0–86400 秒的整数。"
        : "retainOnFailureSeconds must be an integer between 0 and 86400.",
    };
  }

  const ckpt = (input.checkpointDir ?? "").trim();
  if (ckpt && !OBJECT_STORE_URI_RE.test(ckpt)) {
    if (!MOUNT_PATH_RE.test(ckpt) || ckpt === "/" || ckpt.startsWith("/dev/shm") || ckpt.includes("..")) {
      return {
        error: zh
          ? "Checkpoint 目录必须为合法绝对路径（或 s3:///oss:///gs:// URI），且不能为 /、/dev/shm 或包含 ..。"
          : "Checkpoint dir must be a valid absolute path (or object-store URI), non-root, non-/dev/shm, no '..'.",
      };
    }
    const underWritable = pvcMounts.some(
      (s) =>
        !s.readOnly &&
        (ckpt === s.mountPath.trim() || ckpt.startsWith(`${s.mountPath.trim().replace(/\/+$/, "")}/`)),
    );
    if (!underWritable) {
      return {
        error: zh
          ? "本地 Checkpoint 目录必须位于某个可写 PVC (spec.volumes) 的挂载路径之下。"
          : "Local checkpoint dir must reside under a writable PVC mountPath in spec.volumes.",
      };
    }
  }

  const labels: Record<string, string> = {};
  if (input.queue?.trim()) {
    labels[QUEUE_LABEL] = input.queue.trim();
  }

  const rolePodLabels: Record<string, string> = {
    [INSTANCE_TYPE_LABEL]: instanceType,
    ...(input.rdmaMode === "true" && w >= 2 ? { [RDMA_LABEL]: "true" } : {}),
  };

  const envList = (input.envRows ?? [])
    .filter((row) => row.key.trim())
    .map((row) => ({ name: row.key.trim(), value: row.value }));

  const role: Record<string, unknown> = {
    name: "worker",
    replicas: w,
    script: scriptText,
    podLabels: rolePodLabels,
    ...(input.presetMode === "Plain" ? { rendezvousScope: "None" } : {}),
  };

  const faultTolerance: Record<string, unknown> = {
    autoRestart: input.autoRestart ?? true,
    ...(retriesRaw ? { maxRestarts: retries } : {}),
    ...(maxRunRaw ? { maxRuntimeSeconds: maxRun } : {}),
  };

  const preStop = (input.preStopCommand ?? "").trim();

  const payload: Record<string, unknown> = {
    name: trimmedName,
    workspace: ws,
    ...(Object.keys(labels).length > 0 ? { labels } : {}),
    ...(input.description?.trim() ? { description: input.description.trim().slice(0, 200) } : {}),
    image,
    roles: [role],
    ...(input.workingDir?.trim() ? { workingDir: input.workingDir.trim() } : {}),
    ...(input.rdmaMode === "true" ? { rdma: true } : input.rdmaMode === "false" ? { rdma: false } : {}),
    ...(input.suspend ? { suspend: true } : {}),
    ...(envList.length > 0 ? { env: envList } : {}),
    ...(Object.keys(podAnnotations).length > 0 ? { podAnnotations } : {}),
    ...(specVolumes.length > 0 ? { volumes: specVolumes } : {}),
    ...(input.presetMode === "MPI"
      ? {
          hostfile: { format: "OpenMPI", roles: ["worker"] },
          ssh: { port: 2222, serverRoles: ["worker"], clientRoles: ["worker"] },
        }
      : {}),
    ...(ckpt ? { checkpoint: { dir: ckpt } } : {}),
    ...(preStop ? { preStopCommand: preStop } : {}),
    ...(debugHoldRaw && debugHold > 0 ? { debug: { retainOnFailureSeconds: debugHold } } : {}),
    faultTolerance,
  };

  return { payload };
}

/* ---- InferenceDeployment (inference.scclabs.dev/v1alpha1) --------------- */

export type InferenceTopologyMode = "SingleNode" | "MultiNode" | "Disaggregated";
export type InferenceModelSourceKind = "none" | "modeldock" | "pvc" | "oci";

export interface InferenceDeploymentPayloadInput {
  name: string;
  workspace: string;
  image: string;
  instanceType: string;
  queue?: string;
  topologyMode: InferenceTopologyMode;
  replicas: string;
  groupSize?: string;
  prefillReplicas?: string;
  decodeReplicas?: string;
  servingPortsText?: string;
  args?: string[];
  workerScript?: string;
  modelSource: InferenceModelSourceKind;
  modelRefName?: string;
  modelSubPath?: string;
  modelMountPath?: string;
  exposeEnabled?: boolean;
  exposeModelNames?: string[];
  exposeHostnames?: string[];
  eppEnabled?: boolean;
  eppReplicas?: string;
  headlessService?: boolean;
  autoscaleEnabled?: boolean;
  minReplicas?: string;
  maxReplicas?: string;
  queueDepthThreshold?: string;
  suspend?: boolean;
  envRows?: EnvRow[];
  volumes?: VolumeRow[];
  zh?: boolean;
}

export function buildInferenceDeploymentPayload(
  input: InferenceDeploymentPayloadInput,
): PayloadBuildResult {
  const zh = input.zh ?? false;
  const trimmedName = input.name.trim();
  const ws = input.workspace.trim();
  const image = input.image.trim();
  const instanceType = input.instanceType.trim();

  if (!image) {
    return { error: zh ? "请选择或输入推理引擎镜像。" : "Select or enter a serving engine image." };
  }
  if (!instanceType) {
    return { error: zh ? "请选择计算规格 (InstanceType)。" : "Select an instance type." };
  }

  const rep = Number(input.replicas);
  const preRep = Number(input.prefillReplicas ?? "1");
  const decRep = Number(input.decodeReplicas ?? "1");
  const groupSize = Number(input.groupSize ?? "2");

  if (input.topologyMode === "Disaggregated") {
    if (!Number.isInteger(preRep) || preRep < 1 || !Number.isInteger(decRep) || decRep < 1) {
      return {
        error: zh
          ? "PD 分离模式的 Prefill / Decode 副本数均需为 >= 1 的整数。"
          : "Prefill and Decode replicas must be integers >= 1.",
      };
    }
  } else {
    if (!Number.isInteger(rep) || rep < 1) {
      return {
        error: zh
          ? "副本数必须为 >= 1 的整数（如需停机请勾选暂停启动）。"
          : "Replicas must be an integer >= 1.",
      };
    }
    if (input.topologyMode === "MultiNode" && (!Number.isInteger(groupSize) || groupSize < 2 || groupSize > 64)) {
      return {
        error: zh
          ? "多机模式 (LWS) 的每组节点数 (groupSize) 必须为 2–64 的整数。"
          : "MultiNode (LWS) groupSize must be an integer between 2 and 64.",
      };
    }
  }

  const rawPorts = (input.servingPortsText ?? "8000")
    .split(/[,\s]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  const servingPorts = rawPorts.map((s) => Number(s));
  if (
    servingPorts.length === 0 ||
    servingPorts.some((p) => !Number.isInteger(p) || p < 1 || p > 65535)
  ) {
    return {
      error: zh ? "服务端口必须为 1–65535 的整数列表。" : "Serving ports must be valid integers (1–65535).",
    };
  }

  const allVolumes = input.volumes ?? [];
  const pvcRows = allVolumes.filter((v) => v.kind === "pvc" && v.name.trim());
  for (const v of pvcRows) {
    if (!MOUNT_PATH_RE.test(v.mountPath.trim())) {
      return {
        error: zh
          ? `存储卷 ${v.name} 的挂载路径必须以 / 开头且不能包含空格。`
          : `Mount path for volume ${v.name} must start with '/' and contain no spaces.`,
      };
    }
  }

  const modelMounts: Array<{ name: string; mountPath: string }> = allVolumes
    .filter((v) => v.kind === "modelCache" && v.name.trim())
    .map((v) => ({
      name: v.name.trim(),
      mountPath: v.mountPath.trim() || `/models/${v.name.trim()}`,
    }));

  const datasetMounts: Array<{ name: string; mountPath: string }> = allVolumes
    .filter((v) => v.kind === "dataset" && v.name.trim())
    .map((v) => ({
      name: v.name.trim(),
      mountPath: v.mountPath.trim() || `/datasets/${v.name.trim()}`,
    }));

  const usedVolNames = new Set<string>();
  const specVolumes: Array<Record<string, unknown>> = [];

  const modelMountPath = (input.modelMountPath ?? "/models").trim() || "/models";
  const modelRef = (input.modelRefName ?? "").trim();
  if (input.modelSource !== "none" && modelRef) {
    if (!MOUNT_PATH_RE.test(modelMountPath)) {
      return {
        error: zh ? "模型挂载路径必须以 / 开头且不能包含空格。" : "Model mount path must start with '/'.",
      };
    }
    if (input.modelSource === "modeldock") {
      modelMounts.unshift({ name: modelRef, mountPath: modelMountPath });
    } else if (input.modelSource === "pvc") {
      specVolumes.push({
        name: sanitizeVolumeName("model", 0, usedVolNames),
        mountPath: modelMountPath,
        ...(input.modelSubPath?.trim() ? { subPath: input.modelSubPath.trim() } : {}),
        readOnly: true,
        persistentVolumeClaim: { claimName: modelRef },
      });
    } else if (input.modelSource === "oci") {
      specVolumes.push({
        name: sanitizeVolumeName("model", 0, usedVolNames),
        mountPath: modelMountPath,
        readOnly: true,
        image: { reference: modelRef, pullPolicy: "IfNotPresent" },
      });
    }
  }

  for (let i = 0; i < pvcRows.length; i++) {
    const v = pvcRows[i]!;
    specVolumes.push({
      name: sanitizeVolumeName(v.name.trim(), i + 1, usedVolNames),
      mountPath: v.mountPath.trim(),
      ...(v.subPath.trim() ? { subPath: v.subPath.trim() } : {}),
      ...(v.readOnly ? { readOnly: true } : {}),
      persistentVolumeClaim: { claimName: v.name.trim() },
    });
  }

  let autoscaling: Record<string, unknown> | undefined;
  if (input.autoscaleEnabled) {
    const parsedMin = (input.minReplicas ?? "1").trim() === "" ? 1 : Number(input.minReplicas);
    const parsedMax = (input.maxReplicas ?? "4").trim() === "" ? 4 : Number(input.maxReplicas);
    const threshold = Math.max(1, Math.floor(Number(input.queueDepthThreshold ?? "10") || 10));
    if (!Number.isInteger(parsedMin) || parsedMin < 0 || !Number.isInteger(parsedMax) || parsedMax < 1) {
      return {
        error: zh
          ? "弹性扩缩容的最小/最大副本数必须为合法整数。"
          : "Autoscaling min/max replicas must be valid integers.",
      };
    }
    if (parsedMax < parsedMin) {
      return {
        error: zh ? "最大副本数不能小于最小副本数。" : "maxReplicas cannot be less than minReplicas.",
      };
    }
    autoscaling = {
      minReplicas: parsedMin,
      maxReplicas: parsedMax,
      triggers: [
        {
          type: "prometheus",
          metadata: {
            query: `avg(inference_pool_per_pod_queue_size{name="ipool-${trimmedName}",namespace="${ws}"})`,
            threshold: String(threshold),
          },
        },
      ],
    };
  }

  const envList = (input.envRows ?? [])
    .filter((row) => row.key.trim())
    .map((row) => ({ name: row.key.trim(), value: row.value }));
  const podAnnotations = buildDockAnnotations(modelMounts, datasetMounts);
  const args = (input.args ?? []).filter(Boolean);

  const buildRole = (opts: {
    name: string;
    replicas: number;
    groupSize?: number;
    ingress?: boolean;
    extraPodLabels?: Record<string, string>;
    withAutoscaling?: boolean;
    withWorkerScript?: boolean;
  }): Record<string, unknown> => ({
    name: opts.name,
    replicas: opts.replicas,
    ...(opts.groupSize && opts.groupSize > 1 ? { groupSize: opts.groupSize } : {}),
    ...(opts.ingress ? { ingress: true } : {}),
    image,
    ...(args.length > 0 ? { args } : {}),
    ...(opts.withWorkerScript && input.workerScript?.trim()
      ? { worker: { script: input.workerScript.trim() } }
      : {}),
    ...(envList.length > 0 ? { env: envList } : {}),
    podLabels: {
      [INSTANCE_TYPE_LABEL]: instanceType,
      ...(opts.groupSize && opts.groupSize > 1 ? { [RDMA_LABEL]: "true" } : {}),
      ...(opts.extraPodLabels ?? {}),
    },
    ...(Object.keys(podAnnotations).length > 0 ? { podAnnotations } : {}),
    ...(opts.withAutoscaling && autoscaling ? { autoscaling } : {}),
  });

  const roles: Array<Record<string, unknown>> =
    input.topologyMode === "Disaggregated"
      ? [
          buildRole({
            name: "prefill",
            replicas: preRep,
            ingress: true,
            extraPodLabels: { "llm-d.ai/role": "prefill" },
          }),
          buildRole({
            name: "decode",
            replicas: decRep,
            extraPodLabels: { "llm-d.ai/role": "decode" },
            withAutoscaling: true,
          }),
        ]
      : [
          buildRole({
            name: "serving",
            replicas: rep,
            groupSize: input.topologyMode === "MultiNode" ? groupSize : 1,
            withAutoscaling: true,
            withWorkerScript: input.topologyMode === "MultiNode",
          }),
        ];

  const labels: Record<string, string> = {};
  if (input.queue?.trim()) {
    labels[QUEUE_LABEL] = input.queue.trim();
  }

  const exposeModels = (input.exposeModelNames ?? []).map((s) => s.trim()).filter(Boolean);
  const exposeHosts = (input.exposeHostnames ?? []).map((s) => s.trim()).filter(Boolean);
  const expose =
    input.exposeEnabled || exposeModels.length > 0 || exposeHosts.length > 0
      ? {
          ...(exposeModels.length > 0 ? { modelNames: exposeModels } : { modelNames: [trimmedName] }),
          ...(exposeHosts.length > 0 ? { hostnames: exposeHosts } : {}),
        }
      : undefined;

  const eppRepNum = Math.max(1, Math.floor(Number(input.eppReplicas ?? "1") || 1));
  const epp = input.eppEnabled
    ? {
        enabled: true,
        replicas: eppRepNum,
        failureMode: "FailOpen",
      }
    : undefined;

  const payload: Record<string, unknown> = {
    name: trimmedName,
    workspace: ws,
    ...(Object.keys(labels).length > 0 ? { labels } : {}),
    ...(input.suspend ? { suspend: true } : {}),
    servingPorts,
    roles,
    ...(specVolumes.length > 0 ? { volumes: specVolumes } : {}),
    ...(epp ? { epp } : {}),
    ...(expose ? { expose } : {}),
    ...(input.headlessService ? { headlessService: true } : {}),
  };

  return { payload };
}
