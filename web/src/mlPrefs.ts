/**
 * Algorithm Engineer Workbench Helpers & Local Preferences.
 *
 * Pure client-side helpers (no backend state, no secrets persisted):
 *   - Personal SSH public key vault in `localStorage` (`kp.sshPublicKeys`) so
 *     engineers paste `~/.ssh/id_ed25519.pub` once and every new DevBox form
 *     auto-populates it.
 *   - SSH URI parser generating copy-ready `ssh`, `~/.ssh/config`, VS Code
 *     Remote-SSH, and Cursor Remote-SSH deep links.
 *   - OpenAI-compatible `curl` and Python SDK snippets for InferenceDeployments.
 *   - Workload clone draft extraction for 1-click "Clone & Tweak" across
 *     DevBox, TrainTask, and InferenceDeployment.
 *   - Curated ML/AI environment variable, training script, `:exec`, and `:logs`
 *     quick presets.
 */

import { getPath, metaOf } from "./resources/definitions";
import { INSTANCE_TYPE_LABEL, QUEUE_LABEL } from "./resources/devboxPayload";
import type { EnvRow, VolumeRow, WorkloadKindId } from "./resources/WorkloadFormParts";

const SSH_KEYS_STORAGE = "kp.sshPublicKeys";
const SSH_KEYS_EVENT = "kp:ssh-keys-changed";

const SSH_KEY_PREFIXES = [
  "ssh-ed25519 ",
  "ssh-rsa ",
  "ecdsa-sha2-nistp256 ",
  "ecdsa-sha2-nistp384 ",
  "ecdsa-sha2-nistp521 ",
  "sk-ssh-ed25519@openssh.com ",
  "sk-ecdsa-sha2-nistp256@openssh.com ",
];

export function isLikelySshPublicKey(raw: string): boolean {
  const s = raw.trim();
  if (!s || s.includes("\n")) return false;
  return SSH_KEY_PREFIXES.some((p) => s.startsWith(p)) && s.split(/\s+/).length >= 2;
}

export function storedSshKeys(): string[] {
  try {
    const raw = localStorage.getItem(SSH_KEYS_STORAGE);
    if (!raw) return [];
    const parsed = JSON.parse(raw) as unknown;
    if (!Array.isArray(parsed)) return [];
    return parsed.filter((x): x is string => typeof x === "string" && x.trim().length > 0);
  } catch {
    return [];
  }
}

export function saveSshKeys(keys: string[]): void {
  const cleaned = Array.from(new Set(keys.map((k) => k.trim()).filter(Boolean)));
  try {
    if (cleaned.length === 0) {
      localStorage.removeItem(SSH_KEYS_STORAGE);
    } else {
      localStorage.setItem(SSH_KEYS_STORAGE, JSON.stringify(cleaned));
    }
  } catch {
    /* ignore storage errors */
  }
  if (typeof window !== "undefined") {
    window.dispatchEvent(new CustomEvent(SSH_KEYS_EVENT));
  }
}

export function addSshKey(rawInput: string, zh = false): { keys: string[]; added: number; error?: string } {
  const lines = rawInput
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean);
  if (lines.length === 0) {
    return {
      keys: storedSshKeys(),
      added: 0,
      error: zh ? "请粘贴 OpenSSH 公钥（例如 ssh-ed25519 AAAA...）" : "Paste an OpenSSH public key (e.g. ssh-ed25519 AAAA...)",
    };
  }
  const invalid = lines.find((l) => !isLikelySshPublicKey(l));
  if (invalid) {
    return {
      keys: storedSshKeys(),
      added: 0,
      error: zh
        ? "公钥格式无效：需以 ssh-ed25519 / ssh-rsa / ecdsa-sha2-* 开头（切勿粘贴私钥）。"
        : "Invalid public key: must start with ssh-ed25519, ssh-rsa, or ecdsa-sha2-* (never paste a private key).",
    };
  }
  const existing = storedSshKeys();
  const next = Array.from(new Set([...existing, ...lines]));
  saveSshKeys(next);
  return { keys: next, added: next.length - existing.length };
}

export function removeSshKey(target: string): string[] {
  const next = storedSshKeys().filter((k) => k !== target);
  saveSshKeys(next);
  return next;
}

export function subscribeSshKeys(fn: () => void): () => void {
  if (typeof window === "undefined") return () => {};
  const onEvt = () => fn();
  const onStorage = (ev: StorageEvent) => {
    if (ev.key === SSH_KEYS_STORAGE) fn();
  };
  window.addEventListener(SSH_KEYS_EVENT, onEvt);
  window.addEventListener("storage", onStorage);
  return () => {
    window.removeEventListener(SSH_KEYS_EVENT, onEvt);
    window.removeEventListener("storage", onStorage);
  };
}

export function sshKeyDisplay(key: string): { algo: string; comment: string; preview: string } {
  const parts = key.trim().split(/\s+/);
  const algo = parts[0] ?? "ssh";
  const body = parts[1] ?? "";
  const comment = parts.slice(2).join(" ");
  const preview = body.length > 22 ? `${body.slice(0, 12)}…${body.slice(-8)}` : body;
  return { algo, comment, preview };
}

/* ---- DevBox SSH & Remote-IDE Connection Helpers ------------------------- */

export interface ParsedSshConnection {
  raw: string;
  user: string;
  host: string;
  port: number;
  alias: string;
  sshCommand: string;
  sshConfigBlock: string;
  vscodeUri: string;
  cursorUri: string;
}

export function parseSshEndpoint(
  rawInput: string | undefined,
  devboxName: string,
  workspace?: string,
  remoteDir = "/workspace",
): ParsedSshConnection | null {
  const raw = (rawInput ?? "").trim();
  if (!raw) return null;

  let user = "root";
  let host = "";
  let port = 22;

  // Format 1: ssh://user@host:port
  if (raw.startsWith("ssh://")) {
    try {
      const u = new URL(raw);
      host = u.hostname;
      if (u.username) user = decodeURIComponent(u.username);
      if (u.port) {
        const p = Number(u.port);
        if (Number.isInteger(p) && p > 0 && p <= 65535) port = p;
      }
    } catch {
      return null;
    }
  } else if (/^ssh\s+/i.test(raw)) {
    // Format 2: ssh -p 2222 user@host
    const portMatch = raw.match(/(?:^|\s)-p\s*(\d+)/);
    if (portMatch) {
      const p = Number(portMatch[1]);
      if (Number.isInteger(p) && p > 0 && p <= 65535) port = p;
    }
    const targetMatch = raw.match(/([^\s@]+)@([^\s:]+)(?::(\d+))?/);
    if (targetMatch) {
      user = targetMatch[1];
      host = targetMatch[2];
      if (targetMatch[3]) {
        const p = Number(targetMatch[3]);
        if (Number.isInteger(p) && p > 0 && p <= 65535) port = p;
      }
    }
  } else {
    // Format 3: user@host:port or host:port
    const m = raw.match(/^(?:([^@\s]+)@)?([^:\s/]+)(?::(\d+))?$/);
    if (m) {
      if (m[1]) user = m[1];
      host = m[2];
      if (m[3]) {
        const p = Number(m[3]);
        if (Number.isInteger(p) && p > 0 && p <= 65535) port = p;
      }
    }
  }

  if (!host) return null;

  const cleanAlias = [workspace ? `kp-${workspace}` : "kp", devboxName]
    .join("-")
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, "-")
    .replace(/^-+|-+$/g, "");
  const alias = cleanAlias || "kp-devbox";
  const sshCommand = port === 22 ? `ssh ${user}@${host}` : `ssh -p ${port} ${user}@${host}`;
  const sshConfigLines = [
    `Host ${alias}`,
    `  HostName ${host}`,
    ...(port !== 22 ? [`  Port ${port}`] : []),
    `  User ${user}`,
    `  ServerAliveInterval 60`,
    `  StrictHostKeyChecking accept-new`,
  ];
  const remoteAuthority = port === 22 ? `${user}@${host}` : `${user}@${host}:${port}`;
  const dir = remoteDir.startsWith("/") ? remoteDir : `/${remoteDir}`;

  return {
    raw,
    user,
    host,
    port,
    alias,
    sshCommand,
    sshConfigBlock: sshConfigLines.join("\n"),
    vscodeUri: `vscode://vscode-remote/ssh-remote+${remoteAuthority}${dir}`,
    cursorUri: `cursor://vscode-remote/ssh-remote+${remoteAuthority}${dir}`,
  };
}

/* ---- InferenceDeployment OpenAI API Snippets ---------------------------- */

export interface InferenceSnippets {
  modelName: string;
  baseUrl: string;
  isClusterInternal: boolean;
  curlChat: string;
  curlModels: string;
  pythonOpenAI: string;
}

export function buildInferenceSnippets(obj: Record<string, unknown>): InferenceSnippets {
  const m = metaOf(obj);
  const extraArgs = Array.isArray(getPath(obj, "spec.engine.extraArgs"))
    ? (getPath(obj, "spec.engine.extraArgs") as unknown[]).map(String)
    : [];
  let servedModelName = "";
  for (let i = 0; i < extraArgs.length; i++) {
    const arg = extraArgs[i];
    if ((arg === "--served-model-name" || arg === "--model-name") && extraArgs[i + 1]) {
      servedModelName = extraArgs[i + 1];
      break;
    }
    if (arg.startsWith("--served-model-name=")) {
      servedModelName = arg.slice("--served-model-name=".length);
      break;
    }
  }
  const exposedModels = getPath(obj, "spec.expose.modelNames");
  const firstExposedModel = Array.isArray(exposedModels) && exposedModels.length > 0 ? String(exposedModels[0] ?? "") : "";
  const modelName =
    servedModelName ||
    firstExposedModel ||
    String(getPath(obj, "spec.modelSource.externalRef.name") ?? "") ||
    String(getPath(obj, "status.boundModelCache") ?? "") ||
    m.name;

  const rawEndpoint = String(
    getPath(obj, "status.eppServiceEndpoint") ??
      getPath(obj, "status.endpoint") ??
      getPath(obj, "status.url") ??
      "",
  ).trim();

  const isClusterInternal = !rawEndpoint || !/^https?:\/\//i.test(rawEndpoint);
  const baseUrl = rawEndpoint
    ? /^https?:\/\//i.test(rawEndpoint)
      ? rawEndpoint.replace(/\/+$/, "")
      : `http://${rawEndpoint.replace(/\/+$/, "")}`
    : `http://${m.name}.${m.namespace || "default"}.svc.cluster.local:8000`;

  const curlModels = `curl -sS "${baseUrl}/v1/models"`;
  const curlChat = [
    `curl -sS "${baseUrl}/v1/chat/completions" \\`,
    `  -H "Content-Type: application/json" \\`,
    `  -d '{`,
    `    "model": "${modelName}",`,
    `    "messages": [{"role": "user", "content": "Hello! Tell me about yourself in one sentence."}],`,
    `    "max_tokens": 128,`,
    `    "temperature": 0.7`,
    `  }'`,
  ].join("\n");

  const pythonOpenAI = [
    `from openai import OpenAI`,
    ``,
    `client = OpenAI(base_url="${baseUrl}/v1", api_key="EMPTY")`,
    `resp = client.chat.completions.create(`,
    `    model="${modelName}",`,
    `    messages=[{"role": "user", "content": "Hello!"}],`,
    `    max_tokens=128,`,
    `)`,
    `print(resp.choices[0].message.content)`,
  ].join("\n");

  return { modelName, baseUrl, isClusterInternal, curlChat, curlModels, pythonOpenAI };
}

/* ---- Workload Clone Draft Extraction ------------------------------------ */

export interface WorkloadCloneDraft {
  sourceName: string;
  name: string;
  workspace?: string;
  displayName?: string;
  instanceType?: string;
  queue?: string;
  image?: string;
  envRows?: EnvRow[];
  volumes?: VolumeRow[];
  suspend?: boolean;

  // DevBox
  devboxTemplate?: string;
  systemDiskGiB?: string;
  rootDiskStorageClass?: string;
  idleShutdownMinutes?: string;
  dockerEnabled?: boolean;
  dockerDataDiskGiB?: string;
  autoWake?: boolean;
  sshPublicKeysText?: string;
  extraPortsText?: string;
  devboxCommandText?: string;

  // TrainTask
  workers?: string;
  trainFramework?: "PyTorch" | "Ray" | "MPI" | "Plain";
  capacityType?: "Guaranteed" | "Spot";
  commandText?: string;
  workingDir?: string;
  rdmaMode?: "auto" | "true" | "false";
  autoRestart?: boolean;
  maxRestarts?: string;
  maxRuntimeSeconds?: string;
  checkpointDir?: string;
  checkpointPreStopCommand?: string;

  // InferenceDeployment
  engineType?: "vllm" | "sglang" | "triton";
  capacityPolicy?: "Guaranteed" | "Preemptible";
  modelSource?: "none" | "modeldock" | "pvc" | "uri";
  modelRefName?: string;
  modelSubPath?: string;
  modelMountPath?: string;
  replicas?: string;
  prefillReplicas?: string;
  decodeReplicas?: string;
  topologyMode?: "SingleNode" | "MultiNode" | "Disaggregated";
  tpSize?: string;
  ppSize?: string;
  maxModelLen?: string;
  inferArgsText?: string;
  autoscalingEnabled?: boolean;
  minReplicas?: string;
  maxReplicas?: string;
}

export function suggestCloneName(originalName: string): string {
  const trimmed = originalName.trim().toLowerCase();
  const verMatch = trimmed.match(/^(.*)-v(\d+)$/);
  let next: string;
  if (verMatch) {
    const base = verMatch[1].slice(0, 56).replace(/-+$/, "");
    next = `${base}-v${Number(verMatch[2]) + 1}`;
  } else {
    const base = trimmed.slice(0, 58).replace(/-+$/, "");
    next = `${base}-v2`;
  }
  return next.slice(0, 63).replace(/-+$/, "") || "workload-v2";
}

function parseGiBQuantity(raw: unknown): string | undefined {
  if (typeof raw !== "string") return undefined;
  const m = raw.trim().match(/^(\d+(?:\.\d+)?)\s*Gi$/i);
  if (m) return String(Math.round(Number(m[1])));
  const t = raw.trim().match(/^(\d+(?:\.\d+)?)\s*Ti$/i);
  if (t) return String(Math.round(Number(t[1]) * 1024));
  return undefined;
}

function extractEnvRows(raw: unknown): EnvRow[] {
  if (!Array.isArray(raw)) return [];
  const out: EnvRow[] = [];
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const rec = item as Record<string, unknown>;
    if (typeof rec.name === "string" && rec.name.trim()) {
      out.push({ key: rec.name.trim(), value: typeof rec.value === "string" ? rec.value : "" });
    }
  }
  return out;
}

export function extractWorkloadCloneDraft(
  kindId: WorkloadKindId,
  obj: Record<string, unknown>,
): WorkloadCloneDraft {
  const m = metaOf(obj);
  const labels = m.labels ?? {};
  const draft: WorkloadCloneDraft = {
    sourceName: m.name,
    name: suggestCloneName(m.name),
    workspace: m.namespace,
    queue: labels[QUEUE_LABEL] || String(getPath(obj, "spec.queueName") ?? "") || undefined,
  };

  if (kindId === "devboxes") {
    const disp = getPath(obj, "spec.displayName");
    if (typeof disp === "string" && disp.trim()) draft.displayName = disp.trim();
    draft.instanceType = labels[INSTANCE_TYPE_LABEL] || undefined;
    draft.image = String(getPath(obj, "spec.image") ?? getPath(obj, "status.activeImage") ?? "") || undefined;
    draft.devboxTemplate = String(getPath(obj, "spec.templateRef.name") ?? "") || undefined;
    draft.systemDiskGiB = parseGiBQuantity(getPath(obj, "spec.rootDisk.size"));
    draft.rootDiskStorageClass = String(getPath(obj, "spec.rootDisk.storageClassName") ?? "") || undefined;
    const idle = getPath(obj, "spec.lifecycle.idleShutdownMinutes");
    if (typeof idle === "number") draft.idleShutdownMinutes = String(idle);
    draft.dockerEnabled = getPath(obj, "spec.docker.enabled") === true;
    draft.dockerDataDiskGiB = parseGiBQuantity(getPath(obj, "spec.docker.dataDisk.size"));
    draft.autoWake = getPath(obj, "spec.access.autoWake") === true;
    draft.suspend = String(getPath(obj, "spec.desiredState") ?? "") === "Stopped";
    const sshKeys = getPath(obj, "spec.access.ssh.authorizedKeys");
    if (Array.isArray(sshKeys)) {
      draft.sshPublicKeysText = sshKeys.map(String).filter(Boolean).join("\n");
    }
    const ports = getPath(obj, "spec.access.ports");
    if (Array.isArray(ports)) {
      draft.extraPortsText = ports
        .map((p) => (p && typeof p === "object" ? (p as Record<string, unknown>).port : undefined))
        .filter((p): p is number => typeof p === "number" && p > 0)
        .join(", ");
    }
    const cmd = getPath(obj, "spec.command");
    if (Array.isArray(cmd)) draft.devboxCommandText = cmd.map(String).join(" ");
    draft.envRows = extractEnvRows(getPath(obj, "spec.env"));
    const vols = getPath(obj, "spec.volumes");
    if (Array.isArray(vols)) {
      draft.volumes = vols
        .filter((v): v is Record<string, unknown> => Boolean(v && typeof v === "object"))
        .map((v) => ({
          kind: "pvc",
          name: String(getPath(v, "persistentVolumeClaim.claimName") ?? v.name ?? ""),
          mountPath: String(v.mountPath ?? ""),
          subPath: String(v.subPath ?? ""),
          readOnly: v.readOnly === true,
        }))
        .filter((v) => v.name);
    }
    return draft;
  }

  if (kindId === "traintasks") {
    const desc = getPath(obj, "spec.description");
    if (typeof desc === "string" && desc.trim()) draft.displayName = desc.trim();
    draft.instanceType =
      String(getPath(obj, "spec.instanceTypeRef") ?? labels[INSTANCE_TYPE_LABEL] ?? "") || undefined;
    draft.image = String(getPath(obj, "spec.image") ?? "") || undefined;
    const w = getPath(obj, "spec.workers");
    if (typeof w === "number") draft.workers = String(w);
    const fw = String(getPath(obj, "spec.framework") ?? "");
    if (fw === "PyTorch" || fw === "Ray" || fw === "MPI" || fw === "Plain") draft.trainFramework = fw;
    const cap = String(getPath(obj, "spec.capacityType") ?? "");
    if (cap === "Guaranteed" || cap === "Spot") draft.capacityType = cap;
    const cmd = getPath(obj, "spec.command");
    if (Array.isArray(cmd)) draft.commandText = cmd.map(String).join("\n");
    draft.workingDir = String(getPath(obj, "spec.workingDir") ?? "") || undefined;
    const rdma = getPath(obj, "spec.rdma");
    draft.rdmaMode = rdma === true ? "true" : rdma === false ? "false" : "auto";
    draft.suspend = getPath(obj, "spec.suspend") === true;
    const autoRestart = getPath(obj, "spec.faultTolerance.autoRestart");
    if (typeof autoRestart === "boolean") draft.autoRestart = autoRestart;
    const maxR = getPath(obj, "spec.faultTolerance.maxRestarts");
    if (typeof maxR === "number") draft.maxRestarts = String(maxR);
    const maxRun = getPath(obj, "spec.faultTolerance.maxRuntimeSeconds");
    if (typeof maxRun === "number") draft.maxRuntimeSeconds = String(maxRun);
    const ckptDir = getPath(obj, "spec.checkpoint.dir");
    if (typeof ckptDir === "string" && ckptDir.trim()) draft.checkpointDir = ckptDir.trim();
    const ckptPreStop = getPath(obj, "spec.checkpoint.preStopCommand");
    if (typeof ckptPreStop === "string" && ckptPreStop.trim()) {
      draft.checkpointPreStopCommand = ckptPreStop.trim();
    }
    draft.envRows = extractEnvRows(getPath(obj, "spec.env"));

    const volRows: VolumeRow[] = [];
    const shared = getPath(obj, "spec.sharedStorage");
    if (Array.isArray(shared)) {
      for (const s of shared) {
        if (!s || typeof s !== "object") continue;
        const r = s as Record<string, unknown>;
        if (typeof r.claimName === "string" && r.claimName) {
          volRows.push({
            kind: "pvc",
            name: r.claimName,
            mountPath: String(r.mountPath ?? "/mnt/shared"),
            subPath: String(r.subPath ?? ""),
            readOnly: r.readOnly === true,
          });
        }
      }
    }
    const mm = getPath(obj, "spec.modelMounts");
    if (Array.isArray(mm)) {
      for (const s of mm) {
        if (!s || typeof s !== "object") continue;
        const r = s as Record<string, unknown>;
        if (typeof r.modelCache === "string" && r.modelCache) {
          volRows.push({
            kind: "modelCache",
            name: r.modelCache,
            mountPath: String(r.mountPath ?? `/models/${r.modelCache}`),
            subPath: "",
            readOnly: true,
          });
        }
      }
    }
    draft.volumes = volRows;
    return draft;
  }

  // InferenceDeployment
  const disp = getPath(obj, "spec.displayName");
  if (typeof disp === "string" && disp.trim()) draft.displayName = disp.trim();
  draft.instanceType =
    String(getPath(obj, "spec.flavorRef.name") ?? labels[INSTANCE_TYPE_LABEL] ?? "") || undefined;
  draft.image = String(getPath(obj, "spec.engine.image") ?? "") || undefined;
  const engType = String(getPath(obj, "spec.engine.type") ?? "");
  if (engType === "vllm" || engType === "sglang" || engType === "triton") draft.engineType = engType;
  const capPol = String(getPath(obj, "spec.scheduling.capacityPolicy") ?? "");
  if (capPol === "Guaranteed") {
    draft.capacityPolicy = "Guaranteed";
  } else if (capPol === "Preemptible" || capPol === "Spot") {
    draft.capacityPolicy = "Preemptible";
  }
  draft.suspend = String(getPath(obj, "spec.desiredState") ?? "") === "Stopped";

  const modelSrc = getPath(obj, "spec.modelSource") as Record<string, unknown> | undefined;
  if (modelSrc && typeof modelSrc === "object") {
    const pvc = modelSrc.pvc as Record<string, unknown> | undefined;
    const ext = modelSrc.externalRef as Record<string, unknown> | undefined;
    if (typeof modelSrc.storageUri === "string" && modelSrc.storageUri) {
      draft.modelSource = "uri";
      draft.modelRefName = modelSrc.storageUri;
    } else if (pvc && typeof pvc.claimName === "string" && pvc.claimName) {
      draft.modelSource = "pvc";
      draft.modelRefName = pvc.claimName;
      if (typeof pvc.subPath === "string") draft.modelSubPath = pvc.subPath;
    } else if (ext && typeof ext.name === "string" && ext.name) {
      draft.modelSource = "modeldock";
      draft.modelRefName = ext.name;
    }
    if (!draft.modelSubPath && typeof modelSrc.subPath === "string") draft.modelSubPath = modelSrc.subPath;
    if (typeof modelSrc.mountPath === "string") draft.modelMountPath = modelSrc.mountPath;
  }

  const topoMode = String(getPath(obj, "spec.topology.mode") ?? "");
  if (
    topoMode === "SingleNode" ||
    topoMode === "MultiNode" ||
    topoMode === "Disaggregated"
  ) {
    draft.topologyMode = topoMode;
  }
  const rep = getPath(obj, "spec.topology.replicas");
  if (typeof rep === "number") draft.replicas = String(rep);
  const pre = getPath(obj, "spec.topology.prefillPool.replicas");
  if (typeof pre === "number") draft.prefillReplicas = String(pre);
  const dec = getPath(obj, "spec.topology.decodePool.replicas");
  if (typeof dec === "number") draft.decodeReplicas = String(dec);
  const tp = getPath(obj, "spec.topology.tensorParallelSize");
  if (typeof tp === "number") draft.tpSize = String(tp);
  const pp = getPath(obj, "spec.topology.pipelineParallelSize");
  if (typeof pp === "number") draft.ppSize = String(pp);
  const maxLen = getPath(obj, "spec.engine.maxModelLen");
  if (typeof maxLen === "number") draft.maxModelLen = String(maxLen);
  const extraArgs = getPath(obj, "spec.engine.extraArgs");
  if (Array.isArray(extraArgs)) draft.inferArgsText = extraArgs.map(String).join(" ");

  const asMin = getPath(obj, "spec.autoscaling.minReplicas");
  const asMax = getPath(obj, "spec.autoscaling.maxReplicas");
  if (typeof asMin === "number" || typeof asMax === "number") {
    draft.autoscalingEnabled = true;
    if (typeof asMin === "number") draft.minReplicas = String(asMin);
    if (typeof asMax === "number") draft.maxReplicas = String(asMax);
  }

  draft.envRows = extractEnvRows(getPath(obj, "spec.engine.env"));
  const vols = getPath(obj, "spec.volumes");
  if (Array.isArray(vols)) {
    draft.volumes = vols
      .filter((v): v is Record<string, unknown> => Boolean(v && typeof v === "object"))
      .map((v) => ({
        kind: "pvc",
        name: String(v.claimName ?? v.pvcName ?? v.name ?? ""),
        mountPath: String(v.mountPath ?? ""),
        subPath: String(v.subPath ?? ""),
        readOnly: v.readOnly === true,
      }))
      .filter((v) => v.name);
  }
  return draft;
}

/* ---- Curated ML/AI Presets ---------------------------------------------- */

export interface EnvPreset {
  id: string;
  zh: string;
  en: string;
  vars: EnvRow[];
}

export const ML_ENV_PRESETS: EnvPreset[] = [
  {
    id: "hf-mirror",
    zh: "+ HF 镜像加速",
    en: "+ HF Mirror",
    vars: [
      { key: "HF_ENDPOINT", value: "https://hf-mirror.com" },
      { key: "HF_HUB_ENABLE_HF_TRANSFER", value: "1" },
    ],
  },
  {
    id: "nccl-debug",
    zh: "+ NCCL 调优/日志",
    en: "+ NCCL Debug",
    vars: [
      { key: "NCCL_DEBUG", value: "INFO" },
      { key: "TORCH_NCCL_ASYNC_ERROR_HANDLING", value: "1" },
    ],
  },
  {
    id: "pytorch-alloc",
    zh: "+ PyTorch 显存防碎片",
    en: "+ PyTorch Alloc",
    vars: [{ key: "PYTORCH_CUDA_ALLOC_CONF", value: "expandable_segments:True" }],
  },
  {
    id: "tokenizer-omp",
    zh: "+ OMP / Tokenizer",
    en: "+ OMP / Tokenizer",
    vars: [
      { key: "TOKENIZERS_PARALLELISM", value: "false" },
      { key: "OMP_NUM_THREADS", value: "8" },
    ],
  },
  {
    id: "wandb-offline",
    zh: "+ W&B 离线模式",
    en: "+ W&B Offline",
    vars: [{ key: "WANDB_MODE", value: "offline" }],
  },
];

export interface TrainScriptPreset {
  id: string;
  labelZh: string;
  labelEn: string;
  framework: "PyTorch" | "Ray" | "MPI" | "Plain";
  command: string;
}

export const TRAIN_SCRIPT_PRESETS: TrainScriptPreset[] = [
  {
    id: "torchrun",
    labelZh: "Torchrun DDP/FSDP",
    labelEn: "Torchrun DDP/FSDP",
    framework: "PyTorch",
    command:
      "torchrun --nnodes=$NNODES --node_rank=$NODE_RANK --nproc_per_node=auto --master_addr=$MASTER_ADDR --master_port=$MASTER_PORT train.py",
  },
  {
    id: "deepspeed",
    labelZh: "Accelerate / DeepSpeed",
    labelEn: "Accelerate / DeepSpeed",
    framework: "PyTorch",
    command:
      "accelerate launch --num_machines=$NNODES --machine_rank=$NODE_RANK --main_process_ip=$MASTER_ADDR --main_process_port=$MASTER_PORT --use_deepspeed train_sft.py",
  },
  {
    id: "llamafactory",
    labelZh: "LLaMA-Factory SFT",
    labelEn: "LLaMA-Factory SFT",
    framework: "PyTorch",
    command:
      "FORCE_TORCHRUN=1 NNODES=$NNODES NODE_RANK=$NODE_RANK MASTER_ADDR=$MASTER_ADDR MASTER_PORT=$MASTER_PORT llamafactory-cli train examples/train_lora/qwen3_lora_sft.yaml",
  },
  {
    id: "ray",
    labelZh: "Ray 分布式训练",
    labelEn: "Ray Distributed",
    framework: "Ray",
    command: "python3 train_ray.py --num-workers $NNODES",
  },
  {
    id: "mpi",
    labelZh: "MPI 多机任务",
    labelEn: "MPI Multi-Node",
    framework: "MPI",
    command: "mpirun --allow-run-as-root python3 train_mpi.py",
  },
];

export const EXEC_QUICK_COMMANDS: Array<{ id: string; zh: string; en: string; cmd: string }> = [
  { id: "gpu", zh: "GPU 显存/利用率", en: "GPU Status", cmd: "nvidia-smi" },
  { id: "topo", zh: "GPU/NVLink 拓扑", en: "GPU Topology", cmd: "nvidia-smi topo -m" },
  { id: "disk", zh: "磁盘与 /dev/shm", en: "Disk & /dev/shm", cmd: "df -h / /dev/shm /workspace 2>/dev/null || df -h" },
  { id: "procs", zh: "高内存进程", en: "Top Mem Procs", cmd: "ps aux --sort=-%mem | head -n 20" },
  { id: "env", zh: "分布式/CUDA 变量", en: "ML Env Vars", cmd: "env | grep -E 'CUDA|NCCL|RANK|WORLD|NNODES|MASTER|HF_|CHECKPOINT' | sort" },
  { id: "rdma", zh: "RDMA / IB 状态", en: "RDMA / IB", cmd: "ibstat 2>/dev/null || rdma link 2>/dev/null || echo 'no RDMA tools'" },
];

export const LOG_QUICK_FILTERS: Array<{ id: string; zh: string; en: string; pattern: string }> = [
  { id: "all", zh: "全部日志", en: "All", pattern: "" },
  {
    id: "errors",
    zh: "异常 / OOM / NCCL",
    en: "Errors / OOM / NCCL",
    pattern: "error|oom|out of memory|cuda|traceback|exception|nccl|killed|sigsegv|nan",
  },
  {
    id: "metrics",
    zh: "Loss / Step / 指标",
    en: "Loss / Step / Metrics",
    pattern: "loss|step|epoch|lr=|grad_norm|eval|tok/s|tflops|throughput|mfu",
  },
  {
    id: "ckpt",
    zh: "Checkpoint / Rank",
    en: "Checkpoint / Rank",
    pattern: "checkpoint|saving|saved|resume|rank|download|loading",
  },
];

/**
 * Matches a log line against a user query. Supports `|`-separated OR terms
 * (case-insensitive substring match per term) so ML engineers can filter e.g.
 * `loss|eval` or `oom|nccl` without regex escaping pitfalls.
 */
export function matchLogLine(line: string, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  const lower = line.toLowerCase();
  const terms = q
    .split("|")
    .map((t) => t.trim())
    .filter(Boolean);
  if (terms.length === 0) return true;
  return terms.some((term) => lower.includes(term));
}

export function formatBytesCompact(bytes: number | undefined): string {
  if (bytes === undefined || !Number.isFinite(bytes) || bytes < 0) return "—";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let val = bytes;
  let i = 0;
  while (val >= 1024 && i < units.length - 1) {
    val /= 1024;
    i++;
  }
  return `${val >= 10 || i === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[i]}`;
}

export function formatGpuHours(gpuSeconds: number | undefined): string {
  if (gpuSeconds === undefined || !Number.isFinite(gpuSeconds) || gpuSeconds <= 0) return "0h";
  const hours = gpuSeconds / 3600;
  if (hours < 0.1) return `${Math.round(gpuSeconds / 60)}m`;
  return `${hours.toFixed(hours >= 10 ? 1 : 2)} GPU·h`;
}
