import { describe, expect, it } from "bun:test";
import { INSTANCE_TYPE_LABEL, QUEUE_LABEL } from "../src/resources/devboxPayload";
import {
  buildInferenceDeploymentPayload,
  buildTrainTaskPayload,
  DATADOCK_MOUNTS_ANNOTATION,
  MODELDOCK_MOUNTS_ANNOTATION,
  RDMA_LABEL,
} from "../src/resources/workloadPayloads";

describe("buildTrainTaskPayload (training 0.13+)", () => {
  it("emits spec.roles[], podLabels instance-type, spec.volumes[], podAnnotations, checkpoint.dir and top-level preStopCommand", () => {
    const res = buildTrainTaskPayload({
      name: "qwen-sft",
      workspace: "team-a",
      description: "LoRA SFT",
      image: "nvcr.io/nvidia/pytorch:25.08-py3",
      instanceType: "gpu-h100-8x",
      queue: "ondemand",
      workers: "2",
      presetMode: "PyTorch",
      script: "torchrun --nnodes=$PET_NNODES train.py",
      rdmaMode: "true",
      checkpointDir: "/mnt/data/checkpoints",
      preStopCommand: "kill -USR1 1 && sleep 10",
      retainOnFailureSeconds: "1800",
      volumes: [
        { kind: "pvc", name: "shared-pvc", mountPath: "/mnt/data", subPath: "", readOnly: false },
        { kind: "modelCache", name: "qwen3-32b", mountPath: "/models/qwen", subPath: "", readOnly: true },
        { kind: "dataset", name: "fineweb", mountPath: "/datasets/fw", subPath: "", readOnly: true },
      ],
    });
    expect(res.error).toBeUndefined();
    const p = res.payload!;
    expect(p.labels).toEqual({ [QUEUE_LABEL]: "ondemand" });
    expect(p).not.toHaveProperty("workers");
    expect(p).not.toHaveProperty("framework");
    expect(p).not.toHaveProperty("capacityType");
    expect(p).not.toHaveProperty("sharedStorage");
    expect(p).not.toHaveProperty("modelMounts");
    expect(p.roles).toEqual([
      {
        name: "worker",
        replicas: 2,
        script: "torchrun --nnodes=$PET_NNODES train.py",
        podLabels: {
          [INSTANCE_TYPE_LABEL]: "gpu-h100-8x",
          [RDMA_LABEL]: "true",
        },
      },
    ]);
    expect(p.volumes).toEqual([
      {
        name: "shared-pvc",
        mountPath: "/mnt/data",
        persistentVolumeClaim: { claimName: "shared-pvc" },
      },
    ]);
    expect(p.podAnnotations).toEqual({
      [MODELDOCK_MOUNTS_ANNOTATION]: JSON.stringify([{ name: "qwen3-32b", mountPath: "/models/qwen" }]),
      [DATADOCK_MOUNTS_ANNOTATION]: JSON.stringify([{ name: "fineweb", mountPath: "/datasets/fw" }]),
    });
    expect(p.checkpoint).toEqual({ dir: "/mnt/data/checkpoints" });
    expect(p.preStopCommand).toBe("kill -USR1 1 && sleep 10");
    expect(p.debug).toEqual({ retainOnFailureSeconds: 1800 });
  });

  it("enables hostfile + built-in ssh in MPI mode and allows object-store checkpoint URIs", () => {
    const res = buildTrainTaskPayload({
      name: "mpi-run",
      workspace: "team-a",
      image: "example/mpi:v1",
      instanceType: "gpu-5090-1x",
      workers: "4",
      presetMode: "MPI",
      script: "mpirun ./allreduce",
      checkpointDir: "s3://bucket/ckpts",
    });
    expect(res.error).toBeUndefined();
    expect(res.payload?.hostfile).toEqual({ format: "OpenMPI", roles: ["worker"] });
    expect(res.payload?.ssh).toEqual({ port: 2222, serverRoles: ["worker"], clientRoles: ["worker"] });
    expect(res.payload?.checkpoint).toEqual({ dir: "s3://bucket/ckpts" });
  });
});

describe("buildInferenceDeploymentPayload (inference 0.10+)", () => {
  it("emits SingleNode role with OCI image volume, expose, epp, KEDA autoscaling and spec.suspend", () => {
    const res = buildInferenceDeploymentPayload({
      name: "qwen3-8b",
      workspace: "team-a",
      image: "vllm/vllm-openai:v0.9.2",
      instanceType: "gpu-5090-1x",
      queue: "prod-gpu",
      topologyMode: "SingleNode",
      replicas: "2",
      servingPortsText: "8000",
      args: ["--model=/models", "--served-model-name=qwen3-8b"],
      modelSource: "oci",
      modelRefName: "ghcr.io/models/qwen3-8b:fp8",
      modelMountPath: "/models",
      exposeEnabled: true,
      exposeModelNames: ["qwen3-8b"],
      exposeHostnames: ["qwen3-8b.example.com"],
      eppEnabled: true,
      eppReplicas: "2",
      autoscaleEnabled: true,
      minReplicas: "1",
      maxReplicas: "6",
      queueDepthThreshold: "12",
      suspend: true,
    });
    expect(res.error).toBeUndefined();
    const p = res.payload!;
    expect(p).not.toHaveProperty("engine");
    expect(p).not.toHaveProperty("topology");
    expect(p).not.toHaveProperty("flavorRef");
    expect(p).not.toHaveProperty("modelSource");
    expect(p).not.toHaveProperty("desiredState");
    expect(p.suspend).toBe(true);
    expect(p.servingPorts).toEqual([8000]);
    expect(p.expose).toEqual({ modelNames: ["qwen3-8b"], hostnames: ["qwen3-8b.example.com"] });
    expect(p.epp).toEqual({ enabled: true, replicas: 2, failureMode: "FailOpen" });
    expect(p.volumes).toEqual([
      {
        name: "model",
        mountPath: "/models",
        readOnly: true,
        image: { reference: "ghcr.io/models/qwen3-8b:fp8", pullPolicy: "IfNotPresent" },
      },
    ]);
    const role0 = (p.roles as Array<Record<string, unknown>>)[0]!;
    expect(role0.name).toBe("serving");
    expect(role0.replicas).toBe(2);
    expect(role0.podLabels).toEqual({ [INSTANCE_TYPE_LABEL]: "gpu-5090-1x" });
    expect(role0.autoscaling).toEqual({
      minReplicas: 1,
      maxReplicas: 6,
      triggers: [
        {
          type: "prometheus",
          metadata: {
            query: 'avg(inference_pool_per_pod_queue_size{name="ipool-qwen3-8b",namespace="team-a"})',
            threshold: "12",
          },
        },
      ],
    });
  });

  it("emits MultiNode LWS groupSize and Disaggregated prefill+decode roles", () => {
    const lws = buildInferenceDeploymentPayload({
      name: "ds-r1",
      workspace: "team-a",
      image: "vllm/vllm-openai:v0.9.2",
      instanceType: "gpu-h100-8x",
      topologyMode: "MultiNode",
      replicas: "1",
      groupSize: "2",
      workerScript: "ray start --address=${LWS_LEADER_ADDRESS}:6379 --block",
      modelSource: "modeldock",
      modelRefName: "deepseek-r1",
    });
    expect(lws.error).toBeUndefined();
    const lwsRole = (lws.payload!.roles as Array<Record<string, unknown>>)[0]!;
    expect(lwsRole.groupSize).toBe(2);
    expect(lwsRole.worker).toEqual({ script: "ray start --address=${LWS_LEADER_ADDRESS}:6379 --block" });
    expect((lwsRole.podLabels as Record<string, string>)[RDMA_LABEL]).toBe("true");
    expect((lwsRole.podAnnotations as Record<string, string>)[MODELDOCK_MOUNTS_ANNOTATION]).toContain(
      "deepseek-r1",
    );

    const pd = buildInferenceDeploymentPayload({
      name: "ds-v3-pd",
      workspace: "team-a",
      image: "vllm/vllm-openai:v0.9.2",
      instanceType: "gpu-h100-8x",
      topologyMode: "Disaggregated",
      replicas: "1",
      prefillReplicas: "2",
      decodeReplicas: "4",
      modelSource: "none",
    });
    expect(pd.error).toBeUndefined();
    const pdRoles = pd.payload!.roles as Array<Record<string, unknown>>;
    expect(pdRoles.map((r) => ({ name: r.name, replicas: r.replicas, ingress: r.ingress }))).toEqual([
      { name: "prefill", replicas: 2, ingress: true },
      { name: "decode", replicas: 4, ingress: undefined },
    ]);
  });
});
