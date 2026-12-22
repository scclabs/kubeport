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

describe("InferenceService OpenAI snippet builder", () => {
  it("prefers --served-model-name and status.eppServiceEndpoint", () => {
    const snippets = buildInferenceSnippets({
      metadata: { name: "qwen3-32b", namespace: "team-a" },
      spec: {
        modelRef: { name: "qwen3-32b-cache" },
        engine: {
          extraArgs: ["--tensor-parallel-size", "4", "--served-model-name", "qwen3-prod"],
        },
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

  it("falls back to cluster-internal service URL when status endpoint is absent", () => {
    const snippets = buildInferenceSnippets({
      metadata: { name: "llama-eval", namespace: "research" },
      spec: { modelRef: { name: "llama-3-8b" } },
    });
    expect(snippets.modelName).toBe("llama-3-8b");
    expect(snippets.baseUrl).toBe("http://llama-eval.research.svc.cluster.local:8000");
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

  it("extracts TrainTask clone draft including framework, checkpoint dir, sharedStorage and modelMounts", () => {
    const draft = extractWorkloadCloneDraft("traintasks", {
      metadata: { name: "qwen-sft-v2", namespace: "team-a" },
      spec: {
        instanceTypeRef: "gpu.h100.8x",
        queueName: "train-q",
        image: "cr.example.com/ml/sft:v1",
        workers: 4,
        framework: "PyTorch",
        capacityType: "Spot",
        rdma: true,
        command: ["torchrun --nproc_per_node=8 train.py"],
        workingDir: "/workspace",
        checkpoint: { dir: "/mnt/shared/checkpoints" },
        faultTolerance: { autoRestart: true, maxRestarts: 5, maxRuntimeSeconds: 86400 },
        sharedStorage: [{ claimName: "ckpt-pvc", mountPath: "/mnt/shared", readOnly: false }],
        modelMounts: [{ modelCache: "qwen3-32b", mountPath: "/models/qwen3" }],
      },
    });
    expect(draft.name).toBe("qwen-sft-v3");
    expect(draft.workers).toBe("4");
    expect(draft.trainFramework).toBe("PyTorch");
    expect(draft.capacityType).toBe("Spot");
    expect(draft.rdmaMode).toBe("true");
    expect(draft.checkpointDir).toBe("/mnt/shared/checkpoints");
    expect(draft.maxRestarts).toBe("5");
    expect(draft.volumes).toEqual([
      { kind: "pvc", name: "ckpt-pvc", mountPath: "/mnt/shared", subPath: "", readOnly: false },
      { kind: "modelCache", name: "qwen3-32b", mountPath: "/models/qwen3", subPath: "", readOnly: true },
    ]);
  });

  it("extracts InferenceService clone draft including topology, rollout, and autoscaling", () => {
    const draft = extractWorkloadCloneDraft("inferenceservices", {
      metadata: { name: "vllm-qwen", namespace: "team-a" },
      spec: {
        instanceTypeRef: "gpu.h100.4x",
        poolMode: "SharedMultiLoRA",
        billingMode: "OnDemand",
        modelRef: { name: "qwen3-32b", mountPath: "/models/qwen" },
        engine: { type: "vllm", image: "vllm/vllm-openai:latest", maxModelLen: 32768, extraArgs: ["--enable-lora"] },
        topology: { mode: "Disaggregated", prefillPool: { replicas: 2 }, decodePool: { replicas: 4 }, tensorParallelSize: 4, pipelineParallelSize: 1 },
        rollout: { strategy: "Canary", canaryWeight: 20 },
        autoscaling: { minReplicas: 1, maxReplicas: 6 },
      },
    });
    expect(draft.name).toBe("vllm-qwen-v2");
    expect(draft.engineType).toBe("vllm");
    expect(draft.poolMode).toBe("SharedMultiLoRA");
    expect(draft.modelSource).toBe("modeldock");
    expect(draft.modelRefName).toBe("qwen3-32b");
    expect(draft.topologyMode).toBe("Disaggregated");
    expect(draft.prefillReplicas).toBe("2");
    expect(draft.decodeReplicas).toBe("4");
    expect(draft.tpSize).toBe("4");
    expect(draft.maxModelLen).toBe("32768");
    expect(draft.inferArgsText).toBe("--enable-lora");
    expect(draft.rolloutStrategy).toBe("Canary");
    expect(draft.canaryWeight).toBe("20");
    expect(draft.autoscalingEnabled).toBe(true);
    expect(draft.minReplicas).toBe("1");
    expect(draft.maxReplicas).toBe("6");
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
