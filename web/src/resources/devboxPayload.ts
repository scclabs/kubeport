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
  readOnly: boolean;
}

export interface DevBoxPayloadInput {
  displayName?: string;
  image: string;
  instanceType: string;
  queue?: string;
  /** Human units (GiB); the CRD wants a quantity string such as `100Gi`. */
  systemDiskGiB?: string;
  idleShutdownMinutes?: string;
  /** One OpenSSH public key per line; empty leaves the in-container SSH off. */
  sshPublicKeys?: string;
  extraPorts?: number[];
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

export function buildDevBoxPayload(input: DevBoxPayloadInput): DevBoxPayloadResult {
  const zh = input.zh ?? false;
  const image = input.image.trim();
  if (!image) {
    return { error: zh ? "请选择或输入容器镜像。" : "Select or enter a container image." };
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
    name: volume.name.trim(),
    mountPath: volume.mountPath.trim(),
    readOnly: volume.readOnly,
  }));
  const badVolume = volumes.find((volume) => !volume.name || !volume.mountPath);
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

  const disk = Number(input.systemDiskGiB);
  const idle = Number(input.idleShutdownMinutes);
  const sshKeys = parseSshPublicKeys(input.sshPublicKeys);

  const payload: Record<string, unknown> = {
    image,
    labels,
    desiredState: input.suspend ? "Stopped" : "Running",
    ...(input.displayName?.trim() ? { displayName: input.displayName.trim() } : {}),
    ...(Number.isFinite(disk) && disk > 0 ? { rootDisk: { size: `${disk}Gi` } } : {}),
    ...(Number.isFinite(idle) && idle >= 0 ? { lifecycle: { idleShutdownMinutes: idle } } : {}),
    ...(ports.length > 0 || sshKeys.length > 0
      ? {
          access: {
            ...(ports.length > 0
              ? {
                  ports: ports.map((port) => ({
                    name: PORT_NAMES[port] ?? `port-${port}`,
                    port,
                    protocol: "HTTP",
                  })),
                }
              : {}),
            ...(sshKeys.length > 0 ? { ssh: { authorizedKeys: sshKeys } } : {}),
          },
        }
      : {}),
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
          volumes: volumes.map((volume) => ({
            name: volume.name,
            mountPath: volume.mountPath,
            persistentVolumeClaim: { claimName: volume.name },
            ...(volume.readOnly ? { readOnly: true } : {}),
          })),
        }
      : {}),
  };

  return { payload };
}
