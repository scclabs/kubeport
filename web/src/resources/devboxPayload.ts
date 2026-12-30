/**
 * DevBox create payload.
 *
 * A DevBox is not a free-form container spec: the workspace admission policy
 * requires the instance type and the Kueue queue as *labels*, the root disk,
 * idle policy, ports and SSH keys live under their own nested spec objects,
 * and volumes are PVC references only. Building that shape here keeps the
 * create form's state (flat, human units) separate from the CRD contract and
 * makes the mapping unit-testable — a wrong key fails at the API server, where
 * no test is watching.
 */

export const INSTANCE_TYPE_LABEL = "workspace.scclabs.dev/instance-type";
export const QUEUE_LABEL = "kueue.x-k8s.io/queue-name";
/** Port 22 belongs to the built-in sshd and is rejected by the CRD. */
export const RESERVED_SSH_PORT = 22;

const PORT_NAMES: Record<number, string> = {
  8888: "jupyter",
  6006: "tensorboard",
  10000: "webide",
};

export interface DevBoxEnvVar {
  name: string;
  value: string;
}

export interface DevBoxVolume {
  name: string;
  mountPath: string;
  subPath?: string;
  readOnly: boolean;
}

export interface DevBoxPayloadInput {
  displayName?: string;
  /** Optional cluster-scoped DevBoxTemplate name (`spec.templateRef.name`). */
  templateName?: string;
  image: string;
  instanceType: string;
  queue?: string;
  /** Human units (GiB); the CRD wants a quantity string such as `100Gi`. */
  systemDiskGiB?: string;
  /** Optional StorageClass for `spec.rootDisk.storageClassName`. */
  rootDiskStorageClassName?: string;
  idleShutdownMinutes?: string;
  /** Optional in-container Docker via host docker-nri (`spec.docker`). */
  dockerEnabled?: boolean;
  dockerDataDiskGiB?: string;
  /** One OpenSSH public key per line; empty leaves the in-container SSH off. */
  sshPublicKeys?: string;
  /** Optional `spec.access.ssh.allowLocalPortForwarding` (default true when omitted). */
  sshAllowLocalPortForwarding?: boolean;
  /** Optional `spec.access.ssh.allowAgentForwarding` (default false). */
  sshAllowAgentForwarding?: boolean;
  /** Optional `spec.access.ssh.allowReversePortForwarding` (default false). */
  sshAllowReversePortForwarding?: boolean;
  /** Optional `spec.kubernetesAccess.serviceAccountName` (cannot be "default"). */
  kubernetesAccessSA?: string;
  extraPorts?: number[];
  /** Optional `spec.access.autoWake` for stopped DevBoxes. */
  autoWake?: boolean;
  suspend?: boolean;
  env?: DevBoxEnvVar[];
  command?: string[];
  volumes?: DevBoxVolume[];
  zh?: boolean;
}

export interface DevBoxPayloadResult {
  payload?: Record<string, unknown>;
  error?: string;
}

export function parseSshPublicKeys(raw: string | undefined): string[] {
  return (raw ?? "")
    .split(/[\n,]+/)
    .map((key) => key.trim())
    .filter((key) => key.length > 0);
}

/**
 * Normalizes a PVC claim name into a unique DNS-1123 label (<=63 chars) suitable
 * for `DevBox.spec.volumes[].name` even when the PVC contains dots, is longer
 * than 63 chars, or is mounted multiple times at different paths.
 */
function sanitizeVolumeName(claimName: string, index: number, used: Set<string>): string {
  const base = claimName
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

export function buildDevBoxPayload(input: DevBoxPayloadInput): DevBoxPayloadResult {
  const zh = input.zh ?? false;
  const image = input.image.trim();
  const templateName = (input.templateName ?? "").trim();
  if (!image && !templateName) {
    return {
      error: zh
        ? "请选择或输入容器镜像（或选择 DevBox 模板）。"
        : "Select or enter a container image (or select a DevBoxTemplate).",
    };
  }
  const instanceType = input.instanceType.trim();
  if (!instanceType) {
    return { error: zh ? "请选择计算规格。" : "Select an instance type." };
  }

  const ports = Array.from(new Set(input.extraPorts ?? []))
    .filter((port) => Number.isInteger(port) && port > 0 && port <= 65535)
    .sort((a, b) => a - b);
  if (ports.includes(RESERVED_SSH_PORT)) {
    return {
      error: zh
        ? "22 端口保留给内置 SSH 服务，请改用其他端口。"
        : "Port 22 is reserved by the built-in SSH server.",
    };
  }

  const volumes = (input.volumes ?? []).map((volume) => ({
    claimName: volume.name.trim(),
    mountPath: volume.mountPath.trim(),
    subPath: (volume.subPath ?? "").trim(),
    readOnly: volume.readOnly,
  }));
  const badVolume = volumes.find((volume) => !volume.claimName || !volume.mountPath);
  if (badVolume) {
    return {
      error: zh
        ? "每个存储挂载都需要填写 PVC 名称与挂载路径。"
        : "Every storage mount needs a PVC name and a mount path.",
    };
  }

  const labels: Record<string, string> = { [INSTANCE_TYPE_LABEL]: instanceType };
  const queue = (input.queue ?? "").trim();
  if (queue) {
    labels[QUEUE_LABEL] = queue;
  }

  const diskRaw = (input.systemDiskGiB ?? "").trim();
  const disk = diskRaw ? Number(diskRaw) : NaN;
  const diskSC = (input.rootDiskStorageClassName ?? "").trim();
  const idleRaw = (input.idleShutdownMinutes ?? "").trim();
  const idle = idleRaw ? Number(idleRaw) : NaN;
  const sshKeys = parseSshPublicKeys(input.sshPublicKeys);

  const rootDisk: Record<string, unknown> = {
    ...(Number.isFinite(disk) && disk > 0 ? { size: `${disk}Gi` } : {}),
    ...(diskSC ? { storageClassName: diskSC } : {}),
  };

  const dockerDiskRaw = (input.dockerDataDiskGiB ?? "").trim();
  const dockerDisk = dockerDiskRaw ? Number(dockerDiskRaw) : NaN;
  const dockerSpec = input.dockerEnabled
    ? {
        enabled: true,
        ...(Number.isFinite(dockerDisk) && dockerDisk > 0
          ? { dataDisk: { size: `${dockerDisk}Gi` } }
          : {}),
      }
    : undefined;

  const k8sSA = (input.kubernetesAccessSA ?? "").trim();
  if (k8sSA === "default") {
    return {
      error: zh
        ? 'kubernetesAccess 不能使用 "default" ServiceAccount。'
        : 'kubernetesAccess cannot use the "default" ServiceAccount.',
    };
  }

  const sshSpec: Record<string, unknown> | undefined =
    sshKeys.length > 0
      ? {
          authorizedKeys: sshKeys,
          ...(input.sshAllowLocalPortForwarding === false ? { allowLocalPortForwarding: false } : {}),
          ...(input.sshAllowAgentForwarding ? { allowAgentForwarding: true } : {}),
          ...(input.sshAllowReversePortForwarding ? { allowReversePortForwarding: true } : {}),
        }
      : undefined;

  const access: Record<string, unknown> = {
    ...(input.autoWake ? { autoWake: true } : {}),
    ...(ports.length > 0
      ? {
          ports: ports.map((port) => ({
            name: PORT_NAMES[port] ?? `port-${port}`,
            port,
            protocol: "HTTP",
          })),
        }
      : {}),
    ...(sshSpec ? { ssh: sshSpec } : {}),
  };

  const usedVolNames = new Set<string>();
  const payload: Record<string, unknown> = {
    ...(image ? { image } : {}),
    ...(templateName ? { templateRef: { name: templateName } } : {}),
    labels,
    desiredState: input.suspend ? "Stopped" : "Running",
    ...(input.displayName?.trim() ? { displayName: input.displayName.trim() } : {}),
    ...(Object.keys(rootDisk).length > 0 ? { rootDisk } : {}),
    ...(k8sSA ? { kubernetesAccess: { serviceAccountName: k8sSA } } : {}),
    ...(dockerSpec ? { docker: dockerSpec } : {}),
    ...(Number.isInteger(idle) && idle >= 0 ? { lifecycle: { idleShutdownMinutes: idle } } : {}),
    ...(Object.keys(access).length > 0 ? { access } : {}),
    ...(input.env && input.env.length > 0
      ? {
          env: input.env
            .filter((item) => item.name.trim())
            .map((item) => ({ name: item.name.trim(), value: item.value })),
        }
      : {}),
    ...(input.command && input.command.length > 0 ? { command: input.command } : {}),
    ...(volumes.length > 0
      ? {
          volumes: volumes.map((volume, idx) => ({
            name: sanitizeVolumeName(volume.claimName, idx, usedVolNames),
            mountPath: volume.mountPath,
            ...(volume.subPath ? { subPath: volume.subPath } : {}),
            persistentVolumeClaim: { claimName: volume.claimName },
            ...(volume.readOnly ? { readOnly: true } : {}),
          })),
        }
      : {}),
  };

  return { payload };
}
