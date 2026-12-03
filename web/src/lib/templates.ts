/** Starter manifests for native CRDs, mirroring contracts/examples.go. */

export const API_VERSIONS: Record<string, string> = {
  devboxes: "devbox.scclabs.dev/v1alpha1",
  devboxcommits: "devbox.scclabs.dev/v1alpha1",
  devboxoperations: "devbox.scclabs.dev/v1alpha1",
  imageprewarms: "devbox.scclabs.dev/v1alpha1",
  traintasks: "trainjob.scclabs.dev/v1alpha1",
  traintaskgroups: "trainjob.scclabs.dev/v1alpha1",
  benchmarksuites: "trainjob.scclabs.dev/v1alpha1",
  inferenceservices: "infer.scclabs.dev/v1alpha1",
  modelroutes: "infer.scclabs.dev/v1alpha1",
  lorabindings: "infer.scclabs.dev/v1alpha1",
  rolloutchannels: "infer.scclabs.dev/v1alpha1",
  tokenratelimitpolicies: "infer.scclabs.dev/v1alpha1",
  imagebuilds: "imgbuild.scclabs.dev/v1alpha1",
  fileservers: "fileserver.scclabs.dev/v1alpha1",
  clustermodels: "modelhub.scclabs.dev/v1alpha1",
  clustermodelpools: "modelhub.scclabs.dev/v1alpha1",
  clusterdatasets: "datadock.scclabs.dev/v1alpha1",
  clusterdatasetpools: "datadock.scclabs.dev/v1alpha1",
  sshroutes: "sshgw.scclabs.dev/v1alpha1",
  sshgateways: "sshgw.scclabs.dev/v1alpha1",
  sshgatewayclasses: "sshgw.scclabs.dev/v1alpha1",
  resourceusages: "metering.scclabs.dev/v1alpha1",
  resourcemeters: "metering.scclabs.dev/v1alpha1",
  workspaces: "workspace.scclabs.dev/v1alpha1",
  resourcepools: "workspace.scclabs.dev/v1alpha1",
  instancetypes: "workspace.scclabs.dev/v1alpha1",
  persistentvolumeclaims: "v1",
};

export function starter(plural: string, kind: string, namespaced: boolean, namespace?: string): Record<string, unknown> {
  const metadata: Record<string, unknown> = { name: "example" };
  if (namespaced && namespace) {
    metadata.namespace = namespace;
  }
  const base: Record<string, unknown> = {
    apiVersion: API_VERSIONS[plural] ?? "v1",
    kind,
    metadata,
  };

  switch (plural) {
    case "devboxes":
      return {
        ...base,
        metadata: {
          ...metadata,
          name: "pytorch-dev",
          labels: {
            "workspace.scclabs.dev/instance-type": "gpu-5090-1x",
            "kueue.x-k8s.io/queue-name": "ondemand",
          },
        },
        spec: {
          displayName: "PyTorch Dev",
          image: "nvcr.io/nvidia/pytorch:25.08-py3",
          desiredState: "Running",
          rootDisk: { size: "40Gi" },
        },
      };
    case "traintasks":
      return {
        ...base,
        metadata: { ...metadata, name: "sft-qwen3-8b" },
        spec: {
          description: "LoRA SFT on Qwen3-8B",
          image: "nvcr.io/nvidia/pytorch:25.08-py3",
          instanceTypeRef: "gpu-5090-1x",
          command: ["torchrun", "--nproc_per_node=1", "train.py"],
        },
      };
    case "inferenceservices":
      return {
        ...base,
        metadata: { ...metadata, name: "qwen3-8b" },
        spec: {
          displayName: "Qwen3 8B",
          instanceTypeRef: "gpu-5090-1x",
          desiredState: "Running",
          engine: { type: "vllm", image: "vllm/vllm-openai:v0.8.5", maxModelLen: 8192 },
          modelRef: { name: "qwen3-8b" },
        },
      };
    case "persistentvolumeclaims":
      return {
        ...base,
        metadata: { ...metadata, name: "data" },
        spec: {
          accessModes: ["ReadWriteMany"],
          resources: { requests: { storage: "20Gi" } },
        },
      };
    case "workspaces":
      return {
        ...base,
        metadata: { ...metadata, name: "team-a" },
        spec: { displayName: "Team A", resourcePools: ["pool-5090"] },
      };
    case "resourcepools":
      return {
        ...base,
        metadata: { ...metadata, name: "pool-5090" },
        spec: {
          displayName: "RTX 5090 Pool",
          gpuModel: "5090",
          rdma: true,
          nodeSelector: { "gpu.scclabs.dev/model": "5090" },
        },
      };
    case "instancetypes":
      return {
        ...base,
        metadata: { ...metadata, name: "gpu-5090-1x" },
        spec: {
          displayName: "RTX 5090 1x",
          cpu: "16",
          memory: "64Gi",
          gpu: 1,
          gpuModel: "5090",
          rdma: true,
        },
      };
    default:
      return { ...base, spec: {} };
  }
}

/** Strip server-managed fields before an edit round-trip. */
export function editableCopy(object: Record<string, unknown>): Record<string, unknown> {
  const clone = JSON.parse(JSON.stringify(object)) as Record<string, unknown>;
  delete clone.status;
  const metadata = clone.metadata as Record<string, unknown> | undefined;
  if (metadata) {
    for (const key of [
      "uid",
      "generation",
      "creationTimestamp",
      "managedFields",
      "selfLink",
      "deletionTimestamp",
      "deletionGracePeriodSeconds",
    ]) {
      delete metadata[key];
    }
    const annotations = metadata.annotations as Record<string, string> | undefined;
    if (annotations) {
      for (const key of Object.keys(annotations)) {
        if (key.startsWith("kubectl.kubernetes.io/") || key === "deployment.kubernetes.io/revision") {
          delete annotations[key];
        }
      }
      if (Object.keys(annotations).length === 0) {
        delete metadata.annotations;
      }
    }
  }
  return clone;
}
