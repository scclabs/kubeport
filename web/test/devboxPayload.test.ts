/**
 * DevBox create payload contract.
 *
 * The DevBox CRD differs from the other workloads: instance type and queue are
 * labels, the disk/idle/access settings are nested objects, and volumes are
 * PVC references. These tests pin that shape so a UI refactor cannot quietly
 * ship a manifest the API server rejects.
 */
import { describe, expect, it } from "bun:test";
import {
  INSTANCE_TYPE_LABEL,
  QUEUE_LABEL,
  buildDevBoxPayload,
  parseSshPublicKeys,
} from "../src/resources/devboxPayload";

const BASE = {
  image: "nvcr.io/nvidia/pytorch:25.08-py3",
  instanceType: "gpu-5090-1x",
  systemDiskGiB: "100",
  idleShutdownMinutes: "60",
};

describe("buildDevBoxPayload", () => {
  it("puts instance type and queue on labels, not in spec", () => {
    const { payload, error } = buildDevBoxPayload({ ...BASE, queue: "ondemand" });
    expect(error).toBeUndefined();
    expect(payload?.labels).toEqual({
      [INSTANCE_TYPE_LABEL]: "gpu-5090-1x",
      [QUEUE_LABEL]: "ondemand",
    });
    expect(payload).not.toHaveProperty("instanceType");
    expect(payload).not.toHaveProperty("queue");
  });

  it("omits the queue label when no queue is chosen", () => {
    const { payload } = buildDevBoxPayload({ ...BASE });
    expect(payload?.labels).toEqual({ [INSTANCE_TYPE_LABEL]: "gpu-5090-1x" });
  });

  it("nests disk, idle policy and desired state", () => {
    const { payload } = buildDevBoxPayload({ ...BASE });
    expect(payload?.rootDisk).toEqual({ size: "100Gi" });
    expect(payload?.lifecycle).toEqual({ idleShutdownMinutes: 60 });
    expect(payload?.desiredState).toBe("Running");
    expect(payload).not.toHaveProperty("systemDiskGiB");
    expect(payload).not.toHaveProperty("idleShutdownMinutes");
    expect(buildDevBoxPayload({ ...BASE, suspend: true }).payload?.desiredState).toBe("Stopped");
  });

  it("sends env as an EnvVar array and the entry command as argv", () => {
    const { payload } = buildDevBoxPayload({
      ...BASE,
      env: [
        { name: "OMP_NUM_THREADS", value: "8" },
        { name: "  ", value: "ignored" },
      ],
      command: ["jupyter", "lab", "--port=8888"],
    });
    expect(payload?.env).toEqual([{ name: "OMP_NUM_THREADS", value: "8" }]);
    expect(payload?.command).toEqual(["jupyter", "lab", "--port=8888"]);
  });

  it("omits empty env and command so the image defaults apply", () => {
    const { payload } = buildDevBoxPayload({ ...BASE, env: [], command: [] });
    expect(payload).not.toHaveProperty("env");
    expect(payload).not.toHaveProperty("command");
  });

  it("names exposed ports and enables SSH only when keys are supplied", () => {
    const { payload } = buildDevBoxPayload({
      ...BASE,
      extraPorts: [8888, 12345, 8888],
      sshPublicKeys: "aaaab3NzaC1yc2E alice@example\nbbb3NzaC1yc2E bob@example",
    });
    expect(payload?.access).toEqual({
      ports: [
        { name: "jupyter", port: 8888, protocol: "HTTP" },
        { name: "port-12345", port: 12345, protocol: "HTTP" },
      ],
      ssh: {
        authorizedKeys: ["aaaab3NzaC1yc2E alice@example", "bbb3NzaC1yc2E bob@example"],
      },
    });
    // No keys: no access object at all unless ports exist.
    expect(buildDevBoxPayload({ ...BASE }).payload).not.toHaveProperty("access");
  });

  it("rejects the SSH port and unwritable ports", () => {
    expect(buildDevBoxPayload({ ...BASE, extraPorts: [22] }).error).toContain("22");
    expect(buildDevBoxPayload({ ...BASE, extraPorts: [0, 70000] }).payload).not.toHaveProperty("access");
  });

  it("maps mounts to PVC references", () => {
    const { payload } = buildDevBoxPayload({
      ...BASE,
      volumes: [{ name: "shared-data", mountPath: "/mnt/data", readOnly: true }],
    });
    expect(payload?.volumes).toEqual([
      {
        name: "shared-data",
        mountPath: "/mnt/data",
        persistentVolumeClaim: { claimName: "shared-data" },
        readOnly: true,
      },
    ]);
  });

  it("requires a mount path for every mount", () => {
    const { payload, error } = buildDevBoxPayload({
      ...BASE,
      zh: true,
      volumes: [{ name: "shared-data", mountPath: "  ", readOnly: false }],
    });
    expect(payload).toBeUndefined();
    expect(error).toContain("挂载路径");
    expect(
      buildDevBoxPayload({ ...BASE, volumes: [{ name: "x", mountPath: "" , readOnly: false }], zh: false }).error,
    ).toContain("mount path");
  });

  it("requires an image and an instance type", () => {
    expect(buildDevBoxPayload({ ...BASE, zh: true, image: " " }).error).toContain("镜像");
    expect(buildDevBoxPayload({ ...BASE, zh: true, instanceType: "" }).error).toContain("计算规格");
  });

  it("supports templateRef without image, omits empty idleShutdownMinutes, adds docker/autoWake/subPath, and sanitizes volume names", () => {
    const { payload, error } = buildDevBoxPayload({
      ...BASE,
      image: "",
      templateName: "pytorch-2.6",
      idleShutdownMinutes: "",
      rootDiskStorageClassName: "block-nvme",
      dockerEnabled: true,
      dockerDataDiskGiB: "50",
      autoWake: true,
      volumes: [
        { name: "my.data.pvc", mountPath: "/mnt/a", subPath: "sub1", readOnly: false },
        { name: "my.data.pvc", mountPath: "/mnt/b", subPath: "sub2", readOnly: true },
      ],
    });
    expect(error).toBeUndefined();
    expect(payload?.templateRef).toEqual({ name: "pytorch-2.6" });
    expect(payload).not.toHaveProperty("image");
    expect(payload?.rootDisk).toEqual({ size: "100Gi", storageClassName: "block-nvme" });
    expect(payload?.docker).toEqual({ enabled: true, dataDisk: { size: "50Gi" } });
    expect(payload).not.toHaveProperty("lifecycle");
    expect(payload?.access).toEqual({ autoWake: true });
    expect(payload?.volumes).toEqual([
      {
        name: "my-data-pvc",
        mountPath: "/mnt/a",
        subPath: "sub1",
        persistentVolumeClaim: { claimName: "my.data.pvc" },
      },
      {
        name: "my-data-pvc-2",
        mountPath: "/mnt/b",
        subPath: "sub2",
        persistentVolumeClaim: { claimName: "my.data.pvc" },
        readOnly: true,
      },
    ]);
  });

  it("supports devbox 0.17 SSH forwarding options and kubernetesAccess while rejecting default SA", () => {
    expect(buildDevBoxPayload({ ...BASE, kubernetesAccessSA: "default" }).error).toContain("default");

    const { payload, error } = buildDevBoxPayload({
      ...BASE,
      sshPublicKeys: "ssh-ed25519 AAAA user@mac",
      sshAllowLocalPortForwarding: false,
      sshAllowAgentForwarding: true,
      sshAllowReversePortForwarding: true,
      kubernetesAccessSA: "ws-agent-view",
    });
    expect(error).toBeUndefined();
    expect(payload?.access).toEqual({
      ssh: {
        authorizedKeys: ["ssh-ed25519 AAAA user@mac"],
        allowLocalPortForwarding: false,
        allowAgentForwarding: true,
        allowReversePortForwarding: true,
      },
    });
    expect(payload?.kubernetesAccess).toEqual({ serviceAccountName: "ws-agent-view" });
  });
});

describe("parseSshPublicKeys", () => {
  it("splits newlines and commas, trims and drops empties", () => {
    expect(parseSshPublicKeys("a b\n\n c d , e f ")).toEqual(["a b", "c d", "e f"]);
    expect(parseSshPublicKeys(undefined)).toEqual([]);
  });
});
