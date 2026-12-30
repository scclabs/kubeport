import { beforeEach, describe, expect, it } from "bun:test";
import {
  addSshKey,
  buildInferenceSnippets,
  extractWorkloadCloneDraft,
  formatBytesCompact,
  formatGpuHours,
  isLikelySshPublicKey,
  matchLogLine,
  parseSshEndpoint,
  removeSshKey,
  sshKeyDisplay,
  storedSshKeys,
  suggestCloneName,
} from "../src/mlPrefs";

describe("Personal SSH Public Key Vault", () => {
  let store: Map<string, string>;

  beforeEach(() => {
    store = new Map();
    Object.defineProperty(globalThis, "localStorage", {
      value: {
        getItem: (k: string) => store.get(k) ?? null,
        setItem: (k: string, v: string) => {
          store.set(k, v);
        },
        removeItem: (k: string) => {
          store.delete(k);
        },
      },
      configurable: true,
    });
    Object.defineProperty(globalThis, "window", {
      value: {
        dispatchEvent: () => true,
        addEventListener: () => {},
        removeEventListener: () => {},
      },
      configurable: true,
    });
  });

  it("accepts standard OpenSSH public keys and rejects private keys or garbage", () => {
    expect(isLikelySshPublicKey("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockKey alice@mbp")).toBe(true);
    expect(isLikelySshPublicKey("ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQMock bob@work")).toBe(true);
    expect(isLikelySshPublicKey("ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTI= ops")).toBe(true);
    expect(isLikelySshPublicKey("-----BEGIN OPENSSH PRIVATE KEY-----")).toBe(false);
    expect(isLikelySshPublicKey("ssh-ed25519")).toBe(false);
    expect(isLikelySshPublicKey("not a key")).toBe(false);
  });

  it("adds, deduplicates, formats, and removes SSH public keys", () => {
    const key1 = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockKey1234567890abcdef alice@mbp";
    const key2 = "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQMockKey9876543210 bob@linux";

    const r1 = addSshKey(`${key1}\n${key2}`);
    expect(r1.error).toBeUndefined();
    expect(r1.added).toBe(2);
    expect(storedSshKeys()).toEqual([key1, key2]);

    const rDup = addSshKey(key1);
    expect(rDup.added).toBe(0);
    expect(storedSshKeys()).toEqual([key1, key2]);

    const rBad = addSshKey("-----BEGIN RSA PRIVATE KEY-----", true);
    expect(rBad.error).toContain("公钥格式无效");
    expect(storedSshKeys()).toEqual([key1, key2]);

    const disp = sshKeyDisplay(key1);
    expect(disp.algo).toBe("ssh-ed25519");
    expect(disp.comment).toBe("alice@mbp");
    expect(disp.preview).toContain("…");

    const afterRemove = removeSshKey(key1);
    expect(afterRemove).toEqual([key2]);
    expect(storedSshKeys()).toEqual([key2]);
  });
});

describe("DevBox SSH & Remote-IDE endpoint parser", () => {
  it("parses ssh:// URI with custom port into ssh, config, VS Code and Cursor URIs", () => {
    const parsed = parseSshEndpoint("ssh://devbox@ssh.bz1.example.com:30222", "qwen-debug", "team-llm");
    expect(parsed).not.toBeNull();
    expect(parsed!.user).toBe("devbox");
    expect(parsed!.host).toBe("ssh.bz1.example.com");
    expect(parsed!.port).toBe(30222);
    expect(parsed!.alias).toBe("kp-team-llm-qwen-debug");
    expect(parsed!.sshCommand).toBe("ssh -p 30222 devbox@ssh.bz1.example.com");
    expect(parsed!.sshConfigBlock).toContain("Host kp-team-llm-qwen-debug");
    expect(parsed!.sshConfigBlock).toContain("Port 30222");
    expect(parsed!.vscodeUri).toBe("vscode://vscode-remote/ssh-remote+devbox@ssh.bz1.example.com:30222/workspace");
    expect(parsed!.cursorUri).toBe("cursor://vscode-remote/ssh-remote+devbox@ssh.bz1.example.com:30222/workspace");
  });

  it("parses ssh -p commands and user@host:port strings", () => {
    const fromCmd = parseSshEndpoint("ssh -p 2200 root@10.0.1.5", "box1");
    expect(fromCmd?.sshCommand).toBe("ssh -p 2200 root@10.0.1.5");
    expect(fromCmd?.alias).toBe("kp-box1");

    const defaultPort = parseSshEndpoint("alice@gpu-gw.internal", "box2");
    expect(defaultPort?.port).toBe(22);
    expect(defaultPort?.sshCommand).toBe("ssh alice@gpu-gw.internal");
    expect(defaultPort?.sshConfigBlock).not.toContain("Port ");
    expect(defaultPort?.vscodeUri).toBe("vscode://vscode-remote/ssh-remote+alice@gpu-gw.internal/workspace");

    expect(parseSshEndpoint("", "box3")).toBeNull();
  });
});

describe("InferenceDeployment OpenAI snippet builder", () => {
  it("prefers roles[].args --served-model-name and status.eppServiceEndpoint", () => {
    const snippets = buildInferenceSnippets({
      metadata: { name: "qwen3-32b", namespace: "team-a" },
      spec: {
        servingPorts: [8000],
        expose: { modelNames: ["qwen3-32b-cache"] },
        roles: [
          {
            name: "serving",
            image: "vllm/vllm-openai:v0.9.2",
            args: ["--tensor-parallel-size", "4", "--served-model-name", "qwen3-prod"],
          },
        ],
      },
      status: {
        eppServiceEndpoint: "https://infer.bz1.example.com/qwen3-32b/",
      },
    });
    expect(snippets.modelName).toBe("qwen3-prod");
    expect(snippets.baseUrl).toBe("https://infer.bz1.example.com/qwen3-32b");
    expect(snippets.isClusterInternal).toBe(false);
    expect(snippets.curlModels).toBe('curl -sS "https://infer.bz1.example.com/qwen3-32b/v1/models"');
    expect(snippets.curlChat).toContain('"model": "qwen3-prod"');
    expect(snippets.pythonOpenAI).toContain('base_url="https://infer.bz1.example.com/qwen3-32b/v1"');
  });

  it("uses spec.expose.hostnames when set and falls back to cluster-internal URL otherwise", () => {
    const exposed = buildInferenceSnippets({
      metadata: { name: "qwen3-8b", namespace: "team-a" },
      spec: { expose: { hostnames: ["qwen3.example.com"], modelNames: ["Qwen/Qwen3-8B"] } },
    });
    expect(exposed.baseUrl).toBe("https://qwen3.example.com");
    expect(exposed.isClusterInternal).toBe(false);

    const snippets = buildInferenceSnippets({
      metadata: { name: "llama-eval", namespace: "research" },
      spec: { servingPorts: [8080], expose: { modelNames: ["llama-3-8b"] } },
    });
    expect(snippets.modelName).toBe("llama-3-8b");
    expect(snippets.baseUrl).toBe("http://llama-eval.research.svc.cluster.local:8080");
    expect(snippets.isClusterInternal).toBe(true);
  });
});

describe("Workload clone draft extractor", () => {
  it("increments version suffix cleanly within 63 characters", () => {
    expect(suggestCloneName("qwen-sft")).toBe("qwen-sft-v2");
    expect(suggestCloneName("qwen-sft-v2")).toBe("qwen-sft-v3");
    expect(suggestCloneName("qwen-sft-v9")).toBe("qwen-sft-v10");
    const longName = "a".repeat(63);
    expect(suggestCloneName(longName).length).toBeLessThanOrEqual(63);
    expect(suggestCloneName(longName).endsWith("-v2")).toBe(true);
  });

  it("extracts DevBox clone draft including SSH keys, root disk, ports, env and volumes", () => {
    const draft = extractWorkloadCloneDraft("devboxes", {
      metadata: {
        name: "algo-dev",
        namespace: "team-a",
        labels: {
          "workspace.scclabs.dev/instance-type": "gpu.h100.1x",
          "kueue.x-k8s.io/queue-name": "default-queue",
        },
      },
      spec: {
        displayName: "Algo Dev",
        image: "cr.example.com/ml/pytorch:2.6",
        rootDisk: { size: "120Gi", storageClassName: "local-nvme" },
        lifecycle: { idleShutdownMinutes: 90 },
        docker: { enabled: true, dataDisk: { size: "200Gi" } },
        access: {
          autoWake: true,
          ssh: { authorizedKeys: ["ssh-ed25519 AAAAC3Mock user@mac"] },
          ports: [{ port: 8888 }, { port: 6006 }],
        },
        env: [{ name: "HF_ENDPOINT", value: "https://hf-mirror.com" }],
        volumes: [{ persistentVolumeClaim: { claimName: "datasets" }, mountPath: "/data", readOnly: true }],
      },
    });
    expect(draft.name).toBe("algo-dev-v2");
    expect(draft.instanceType).toBe("gpu.h100.1x");
    expect(draft.queue).toBe("default-queue");
    expect(draft.systemDiskGiB).toBe("120");
    expect(draft.rootDiskStorageClass).toBe("local-nvme");
    expect(draft.idleShutdownMinutes).toBe("90");
    expect(draft.dockerEnabled).toBe(true);
    expect(draft.dockerDataDiskGiB).toBe("200");
    expect(draft.autoWake).toBe(true);
    expect(draft.sshPublicKeysText).toBe("ssh-ed25519 AAAAC3Mock user@mac");
    expect(draft.extraPortsText).toBe("8888, 6006");
    expect(draft.envRows).toEqual([{ key: "HF_ENDPOINT", value: "https://hf-mirror.com" }]);
    expect(draft.volumes).toEqual([
      { kind: "pvc", name: "datasets", mountPath: "/data", subPath: "", readOnly: true },
    ]);
  });

  it("extracts TrainTask v0.13 clone draft including roles[], volumes[], podAnnotations, checkpoint and preStopCommand", () => {
    const draft = extractWorkloadCloneDraft("traintasks", {
      metadata: {
        name: "qwen-sft-v2",
        namespace: "team-a",
        labels: { "kueue.x-k8s.io/queue-name": "spot" },
      },
      spec: {
        image: "cr.example.com/ml/sft:v1",
        rdma: true,
        workingDir: "/workspace",
        preStopCommand: "kill -USR1 1 && sleep 10",
        checkpoint: { dir: "/mnt/shared/checkpoints" },
        debug: { retainOnFailureSeconds: 1800 },
        faultTolerance: { autoRestart: true, maxRestarts: 5, maxRuntimeSeconds: 86400 },
        podAnnotations: {
          "modeldock.scclabs.dev/mounts": JSON.stringify([
            { name: "qwen3-32b", mountPath: "/models/qwen3" },
          ]),
          "datadock.scclabs.dev/mounts": JSON.stringify([
            { name: "fineweb", mountPath: "/datasets/fineweb" },
          ]),
        },
        volumes: [
          {
            name: "ckpt-pvc",
            mountPath: "/mnt/shared",
            persistentVolumeClaim: { claimName: "ckpt-pvc" },
          },
        ],
        roles: [
          {
            name: "worker",
            replicas: 4,
            script: "torchrun --nproc_per_node=8 train.py",
            podLabels: { "workspace.scclabs.dev/instance-type": "gpu.h100.8x" },
          },
        ],
      },
    });
    expect(draft.name).toBe("qwen-sft-v3");
    expect(draft.queue).toBe("spot");
    expect(draft.instanceType).toBe("gpu.h100.8x");
    expect(draft.workers).toBe("4");
    expect(draft.trainFramework).toBe("PyTorch");
    expect(draft.rdmaMode).toBe("true");
    expect(draft.checkpointDir).toBe("/mnt/shared/checkpoints");
    expect(draft.checkpointPreStopCommand).toBe("kill -USR1 1 && sleep 10");
    expect(draft.retainOnFailureSeconds).toBe("1800");
    expect(draft.maxRestarts).toBe("5");
    expect(draft.volumes).toEqual([
      { kind: "pvc", name: "ckpt-pvc", mountPath: "/mnt/shared", subPath: "", readOnly: false },
      { kind: "modelCache", name: "qwen3-32b", mountPath: "/models/qwen3", subPath: "", readOnly: true },
      { kind: "dataset", name: "fineweb", mountPath: "/datasets/fineweb", subPath: "", readOnly: true },
    ]);
  });

  it("extracts InferenceDeployment v0.10 clone draft including roles[], expose, epp, modelDock and autoscaling", () => {
    const draft = extractWorkloadCloneDraft("inferencedeployments", {
      metadata: {
        name: "vllm-qwen",
        namespace: "team-a",
        labels: { "kueue.x-k8s.io/queue-name": "prod-gpu" },
      },
      spec: {
        servingPorts: [8000],
        suspend: true,
        headlessService: true,
        epp: { enabled: true, replicas: 2 },
        expose: { modelNames: ["Qwen/Qwen3-32B"], hostnames: ["qwen.example.com"] },
        roles: [
          {
            name: "prefill",
            ingress: true,
            replicas: 2,
            image: "vllm/vllm-openai:v0.9.2",
            args: ["--model=/models", "--enable-prefix-caching"],
            podLabels: { "workspace.scclabs.dev/instance-type": "gpu.h100.4x" },
            podAnnotations: {
              "modeldock.scclabs.dev/mounts": JSON.stringify([
                { name: "qwen3-32b", mountPath: "/models/qwen" },
              ]),
            },
          },
          {
            name: "decode",
            replicas: 4,
            image: "vllm/vllm-openai:v0.9.2",
            args: ["--model=/models", "--enable-prefix-caching"],
            podLabels: { "workspace.scclabs.dev/instance-type": "gpu.h100.4x" },
            autoscaling: {
              minReplicas: 1,
              maxReplicas: 6,
              triggers: [{ type: "prometheus", metadata: { query: "q", threshold: "15" } }],
            },
          },
        ],
      },
    });
    expect(draft.name).toBe("vllm-qwen-v2");
    expect(draft.queue).toBe("prod-gpu");
    expect(draft.instanceType).toBe("gpu.h100.4x");
    expect(draft.suspend).toBe(true);
    expect(draft.modelSource).toBe("modeldock");
    expect(draft.modelRefName).toBe("qwen3-32b");
    expect(draft.modelMountPath).toBe("/models/qwen");
    expect(draft.topologyMode).toBe("Disaggregated");
    expect(draft.prefillReplicas).toBe("2");
    expect(draft.decodeReplicas).toBe("4");
    expect(draft.inferArgsText).toBe("--model=/models --enable-prefix-caching");
    expect(draft.exposeEnabled).toBe(true);
    expect(draft.exposeModelNamesText).toBe("Qwen/Qwen3-32B");
    expect(draft.exposeHostnamesText).toBe("qwen.example.com");
    expect(draft.eppEnabled).toBe(true);
    expect(draft.eppReplicas).toBe("2");
    expect(draft.headlessService).toBe(true);
    expect(draft.autoscalingEnabled).toBe(true);
    expect(draft.minReplicas).toBe("1");
    expect(draft.maxReplicas).toBe("6");
    expect(draft.queueDepthThreshold).toBe("15");
  });
});

describe("Log filter & resource formatters", () => {
  it("matches case-insensitive OR terms separated by |", () => {
    expect(matchLogLine("Step 120 | loss=1.432 | lr=2e-5", "loss|oom")).toBe(true);
    expect(matchLogLine("CUDA out of memory: Tried to allocate 2.00 GiB", "error|out of memory")).toBe(true);
    expect(matchLogLine("NCCL WARN Call to connect returned Connection refused", "oom|nccl")).toBe(true);
    expect(matchLogLine("INFO Starting dataloader workers", "oom|nccl|loss")).toBe(false);
    expect(matchLogLine("anything", "")).toBe(true);
    expect(matchLogLine("anything", "   |  ")).toBe(true);
  });

  it("formats byte counts and GPU hours cleanly", () => {
    expect(formatBytesCompact(undefined)).toBe("—");
    expect(formatBytesCompact(512)).toBe("512 B");
    expect(formatBytesCompact(5 * 1024 * 1024 * 1024)).toBe("5.0 GiB");
    expect(formatBytesCompact(120 * 1024 * 1024 * 1024)).toBe("120 GiB");
    expect(formatGpuHours(0)).toBe("0h");
    expect(formatGpuHours(180)).toBe("3m");
    expect(formatGpuHours(5400)).toBe("1.50 GPU·h");
    expect(formatGpuHours(43200)).toBe("12.0 GPU·h");
  });
});
