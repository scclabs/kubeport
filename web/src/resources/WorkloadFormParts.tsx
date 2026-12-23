import { useMemo, useState } from "react";
import type {
  FlavorAvailability,
  InstanceTypeAvailability,
  ManagedCluster,
} from "../api";
import { NativeSelect } from "@/components/ui/native-select";
import { ML_ENV_PRESETS } from "../mlPrefs";
import { Pill } from "../ui";
import { formatFlavorAvailability } from "./definitions";

export type WorkloadKindId = "devboxes" | "traintasks" | "inferencedeployments";
export type ImageSourceMode = "preset" | "custom" | "url";

export interface VolumeRow {
  kind: string;
  name: string;
  mountPath: string;
  subPath: string;
  readOnly: boolean;
}

export interface EnvRow {
  key: string;
  value: string;
}

export interface PoolItem {
  name: string;
  displayName: string;
  poolType: string;
  freeGPU: number;
  totalGPU: number;
  allowedFlavors: string[];
  cluster?: string;
  region?: string;
  clusterDisplayName?: string;
}

export interface FlavorItem {
  name: string;
  displayName: string;
  gpuCount: number;
  gpuType: string;
  cpu: string;
  memoryGiB: string;
  rdma: boolean;
  pools: string[];
}

export interface PresetImageItem {
  name: string;
  displayName: string;
  image: string;
  category: string;
  recommended: boolean;
}

export interface CustomImageItem {
  name: string;
  ref: string;
  label: string;
}

export const BUILTIN_PRESET_IMAGES: Record<WorkloadKindId, PresetImageItem[]> = {
  devboxes: [
    {
      name: "pytorch-24-10",
      displayName: "NVIDIA PyTorch 24.10 (CUDA 12.6)",
      image: "nvcr.io/nvidia/pytorch:24.10-py3",
      category: "PyTorch",
      recommended: true,
    },
    {
      name: "ubuntu-24-04",
      displayName: "Ubuntu 24.04 LTS Base",
      image: "ubuntu:24.04",
      category: "Base",
      recommended: false,
    },
  ],
  traintasks: [
    {
      name: "pytorch-24-10",
      displayName: "NVIDIA PyTorch 24.10 (Torchrun + NCCL)",
      image: "nvcr.io/nvidia/pytorch:24.10-py3",
      category: "PyTorch",
      recommended: true,
    },
    {
      name: "megatron-core",
      displayName: "NVIDIA NeMo / Megatron-Core 24.09",
      image: "nvcr.io/nvidia/nemo:24.09",
      category: "LLM",
      recommended: false,
    },
  ],
  inferencedeployments: [
    {
      name: "vllm-openai",
      displayName: "vLLM OpenAI Server",
      image: "vllm/vllm-openai:latest",
      category: "vLLM",
      recommended: true,
    },
    {
      name: "sglang",
      displayName: "SGLang Runtime",
      image: "lmsysorg/sglang:latest",
      category: "SGLang",
      recommended: false,
    },
    {
      name: "triton-trtllm",
      displayName: "NVIDIA Triton + TensorRT-LLM",
      image: "nvcr.io/nvidia/tritonserver:24.10-trtllm-python-py3",
      category: "Triton",
      recommended: false,
    },
  ],
};

export const VOLUME_KINDS_BY_WORKLOAD: Record<
  WorkloadKindId,
  Array<{ kind: string; zh: string; en: string; lookupKey: string }>
> = {
  devboxes: [
    { kind: "pvc", zh: "持久卷声明 (PVC)", en: "PVC", lookupKey: "persistentvolumeclaims" },
  ],
  traintasks: [
    {
      kind: "pvc",
      zh: "共享存储卷 (PVC → sharedStorage)",
      en: "PVC (sharedStorage)",
      lookupKey: "persistentvolumeclaims",
    },
    {
      kind: "modelCache",
      zh: "模型缓存 (ModelDock → modelMounts)",
      en: "ModelCache (modelMounts)",
      lookupKey: "clustermodels",
    },
  ],
  inferencedeployments: [
    {
      kind: "pvc",
      zh: "持久卷声明 (PVC → volumes)",
      en: "PVC (volumes)",
      lookupKey: "persistentvolumeclaims",
    },
  ],
};

export const INFER_PRESETS: Record<
  "vllm" | "sglang" | "triton",
  { label: string; engineType: "vllm" | "sglang" | "triton"; args: string; imageHint: string }
> = {
  vllm: {
    label: "+ vLLM",
    engineType: "vllm",
    args: "--max-model-len 8192",
    imageHint: "vllm/vllm-openai:latest",
  },
  sglang: {
    label: "+ SGLang",
    engineType: "sglang",
    args: "--context-length 8192",
    imageHint: "lmsysorg/sglang:latest",
  },
  triton: {
    label: "+ Triton / TRT-LLM",
    engineType: "triton",
    args: "--model-repository /models",
    imageHint: "nvcr.io/nvidia/tritonserver:24.10-trtllm-python-py3",
  },
};

export function WorkloadImagePicker({
  kindId,
  zh,
  busy,
  imageMode,
  image,
  presetImages,
  customImages,
  onImageModeChange,
  onImageChange,
}: {
  kindId: WorkloadKindId;
  zh: boolean;
  busy: boolean;
  imageMode: ImageSourceMode;
  image: string;
  presetImages: PresetImageItem[];
  customImages: CustomImageItem[];
  onImageModeChange: (mode: ImageSourceMode) => void;
  onImageChange: (next: string) => void;
}) {
  return (
    <div className="ve-form-row">
      <div className="ve-form-label">
        {zh ? "容器镜像" : "Container Image"}
        <span className="req-star">*</span>
      </div>
      <div className="ve-form-control">
        <div className="ve-pill-group">
          {(
            [
              ["preset", zh ? "常用预置镜像" : "Preset Images"],
              ["custom", zh ? "空间构建镜像" : "Workspace Builds"],
              ["url", zh ? "自定义镜像 URL" : "Image URL"],
            ] as const
          ).map(([m, label]) => (
            <button
              key={m}
              type="button"
              className={`ve-pill-btn ${imageMode === m ? "active" : ""}`.trim()}
              onClick={() => {
                onImageModeChange(m);
                if (m === "preset" && presetImages[0]) onImageChange(presetImages[0].image);
                if (m === "custom" && customImages[0]) onImageChange(customImages[0].ref);
              }}
            >
              {label}
            </button>
          ))}
        </div>

        {imageMode === "preset" ? (
          presetImages.length > 0 ? (
            <NativeSelect
              className="ve-input-wide"
              value={image}
              disabled={busy}
              onChange={(e) => onImageChange(e.target.value)}
            >
              <option value="">{zh ? "请选择预置镜像" : "Select a preset image"}</option>
              {presetImages.map((ci) => (
                <option key={ci.name} value={ci.image}>
                  {ci.recommended ? "★ " : ""}
                  {ci.displayName} ({ci.image})
                </option>
              ))}
              {image && !presetImages.some((ci) => ci.image === image) ? (
                <option value={image}>{image}</option>
              ) : null}
            </NativeSelect>
          ) : (
            <input
              type="text"
              className="ve-input-wide mono"
              value={image}
              disabled={busy}
              placeholder={
                kindId === "inferencedeployments"
                  ? "vllm/vllm-openai:latest"
                  : "nvcr.io/nvidia/pytorch:24.10-py3"
              }
              onChange={(e) => onImageChange(e.target.value)}
            />
          )
        ) : imageMode === "custom" ? (
          customImages.length > 0 ? (
            <NativeSelect
              className="ve-input-wide"
              value={image}
              disabled={busy}
              onChange={(e) => onImageChange(e.target.value)}
            >
              <option value="">{zh ? "请选择 ImageBuild 构建产物" : "Select built image"}</option>
              {customImages.map((ci) => (
                <option key={ci.name} value={ci.ref}>
                  {ci.label}
                </option>
              ))}
              {image && !customImages.some((ci) => ci.ref === image) ? (
                <option value={image}>{image}</option>
              ) : null}
            </NativeSelect>
          ) : (
            <div className="stack" style={{ gap: 6 }}>
              <input
                type="text"
                className="ve-input-wide mono"
                value={image}
                disabled={busy}
                placeholder="registry.internal/workspace/my-image:v1"
                onChange={(e) => onImageChange(e.target.value)}
              />
              <span className="field-hint">
                {zh
                  ? "当前工作空间暂无已完成的 ImageBuild 产物，可直接输入镜像地址。"
                  : "No completed ImageBuild artifacts in this workspace; type an image ref directly."}
              </span>
            </div>
          )
        ) : (
          <input
            type="text"
            className="ve-input-wide mono"
            value={image}
            disabled={busy}
            placeholder={
              kindId === "inferencedeployments"
                ? "vllm/vllm-openai:latest"
                : "nvcr.io/nvidia/pytorch:24.10-py3"
            }
            onChange={(e) => onImageChange(e.target.value)}
          />
        )}

        {kindId === "devboxes" ? (
          <div className="ve-inline-alert">
            {zh
              ? "镜像归档提示：创建后可通过 DevBoxCommit 将开发机系统盘 overlay 导出为可复用的 OCI 镜像。"
              : "Tip: After creation, snapshot the DevBox overlay disk into a reusable OCI image via DevBoxCommit."}
          </div>
        ) : null}
      </div>
    </div>
  );
}

export function WorkloadPoolAndQueueSelector({
  kindId,
  zh,
  busy,
  pools,
  distinctPoolClusters,
  resourcePool,
  targetCluster,
  queues,
  queue,
  onSelectPool,
  onSelectCluster,
  onQueueChange,
}: {
  kindId: WorkloadKindId;
  zh: boolean;
  busy: boolean;
  pools: PoolItem[];
  distinctPoolClusters: number;
  resourcePool: string;
  targetCluster: string;
  queues: string[];
  queue: string;
  onSelectPool: (pool: string) => void;
  onSelectCluster: (cluster: string) => void;
  onQueueChange: (queue: string) => void;
}) {
  return (
    <>
      <div className="ve-form-row">
        <div className="ve-form-label">{zh ? "资源池筛选" : "Resource Pool"}</div>
        <div className="ve-form-control">
          {pools.length > 0 ? (
            <div className="ve-pill-group">
              <button
                type="button"
                className={`ve-pill-btn ${resourcePool === "" ? "active" : ""}`.trim()}
                onClick={() => onSelectPool("")}
              >
                <span>{zh ? "自动路由（Kueue 逻辑池）" : "Auto (Kueue Logical Pool)"}</span>
                <span className="ve-pill-meta">
                  {zh ? "推荐 · 按规格匹配物理资源" : "Recommended · routed by flavor"}
                </span>
              </button>
              {pools.map((p) => {
                const isSelected =
                  resourcePool === p.name &&
                  (!p.cluster || !targetCluster || p.cluster === targetCluster);
                const clPrefix =
                  p.cluster && (distinctPoolClusters > 1 || p.region)
                    ? `${p.region ? `${p.region} · ` : ""}${p.cluster} · `
                    : "";
                return (
                  <button
                    key={`${p.cluster ?? ""}:${p.name}`}
                    type="button"
                    className={`ve-pill-btn ${isSelected ? "active" : ""}`.trim()}
                    onClick={() => {
                      onSelectPool(p.name);
                      if (p.cluster && p.cluster !== targetCluster) {
                        onSelectCluster(p.cluster);
                      }
                    }}
                  >
                    <span>{p.displayName}</span>
                    <span className="ve-pill-meta">
                      {clPrefix}
                      {p.poolType}
                      {p.totalGPU > 0 ? ` · ${zh ? "空闲" : "free"} ${p.freeGPU}/${p.totalGPU} GPU` : ""}
                    </span>
                  </button>
                );
              })}
            </div>
          ) : (
            <input
              type="text"
              className="ve-input-wide"
              value={resourcePool}
              disabled={busy}
              placeholder={
                zh
                  ? "留空由 Kueue 逻辑池按 InstanceType 自动调度"
                  : "Leave empty for Kueue logical pool routing"
              }
              onChange={(e) => onSelectPool(e.target.value)}
            />
          )}
          {targetCluster ? (
            <div className="row" style={{ gap: 6, marginTop: 6 }}>
              <Pill label={`${zh ? "目标集群" : "Target Cluster"}: ${targetCluster}`} tone="live" />
            </div>
          ) : null}
        </div>
      </div>

      <div className="ve-form-row">
        <div className="ve-form-label">{zh ? "Kueue 队列" : "Kueue Queue"}</div>
        <div className="ve-form-control">
          {queues.length > 0 ? (
            <NativeSelect
              className="ve-input-md"
              value={queue}
              disabled={busy}
              onChange={(e) => onQueueChange(e.target.value)}
            >
              <option value="">{zh ? "默认队列（集群默认）" : "Default queue"}</option>
              {queues.map((q) => (
                <option key={q} value={q}>
                  {q}
                </option>
              ))}
            </NativeSelect>
          ) : (
            <input
              type="text"
              className="ve-input-md"
              value={queue}
              disabled={busy}
              placeholder={zh ? "可选，Kueue LocalQueue 名称" : "Optional Kueue LocalQueue"}
              onChange={(e) => onQueueChange(e.target.value)}
            />
          )}
          {kindId === "devboxes" ? (
            <div className="field-hint">
              {zh
                ? "交互式开发机默认注入 kueue.x-k8s.io/queue-name 标签。"
                : "Sets the kueue.x-k8s.io/queue-name label on the DevBox."}
            </div>
          ) : null}
        </div>
      </div>
    </>
  );
}

export function WorkloadInstanceTypeSelector({
  kindId,
  zh,
  busy,
  enabledClusters,
  targetCluster,
  visibleFlavors,
  instanceType,
  resourcePool,
  instanceAvailabilityMap,
  inventoryMap,
  onSelectCluster,
  onSelectInstanceType,
}: {
  kindId: WorkloadKindId;
  zh: boolean;
  busy: boolean;
  enabledClusters: ManagedCluster[];
  targetCluster: string;
  visibleFlavors: FlavorItem[];
  instanceType: string;
  resourcePool: string;
  instanceAvailabilityMap: Map<string, InstanceTypeAvailability>;
  inventoryMap: Map<string, FlavorAvailability>;
  onSelectCluster: (cluster: string) => void;
  onSelectInstanceType: (flavor: string) => void;
}) {
  const [gpuFilter, setGpuFilter] = useState<"all" | "cpu" | "1" | "2-4" | "8+" | "rdma">("all");
  const [onlyAvailable, setOnlyAvailable] = useState(false);

  const filterChips = useMemo(() => {
    const chips: Array<{ id: "all" | "cpu" | "1" | "2-4" | "8+" | "rdma"; label: string }> = [
      { id: "all", label: zh ? `全部 (${visibleFlavors.length})` : `All (${visibleFlavors.length})` },
    ];
    if (visibleFlavors.some((f) => f.gpuCount === 0)) {
      chips.push({ id: "cpu", label: zh ? "纯 CPU" : "CPU" });
    }
    if (visibleFlavors.some((f) => f.gpuCount === 1)) {
      chips.push({ id: "1", label: "1× GPU" });
    }
    if (visibleFlavors.some((f) => f.gpuCount >= 2 && f.gpuCount <= 4)) {
      chips.push({ id: "2-4", label: "2–4× GPU" });
    }
    if (visibleFlavors.some((f) => f.gpuCount >= 8)) {
      chips.push({ id: "8+", label: "8+ GPU" });
    }
    if (visibleFlavors.some((f) => f.rdma)) {
      chips.push({ id: "rdma", label: "RDMA" });
    }
    return chips;
  }, [visibleFlavors, zh]);

  const filteredFlavors = useMemo(() => {
    return visibleFlavors.filter((f) => {
      if (gpuFilter === "cpu" && f.gpuCount !== 0) return false;
      if (gpuFilter === "1" && f.gpuCount !== 1) return false;
      if (gpuFilter === "2-4" && (f.gpuCount < 2 || f.gpuCount > 4)) return false;
      if (gpuFilter === "8+" && f.gpuCount < 8) return false;
      if (gpuFilter === "rdma" && !f.rdma) return false;
      if (onlyAvailable) {
        const instAvail = instanceAvailabilityMap.get(f.name);
        const poolAvail = resourcePool ? inventoryMap.get(`${resourcePool}:${f.name}`) : undefined;
        const startable = instAvail?.startable ?? poolAvail?.startable ?? 1;
        if (instAvail?.state === "exceeds_quota" || startable <= 0) return false;
      }
      return true;
    });
  }, [visibleFlavors, gpuFilter, onlyAvailable, instanceAvailabilityMap, resourcePool, inventoryMap]);

  const selectedFlavorObj = visibleFlavors.find((f) => f.name === instanceType);
  const selectedFlavorAvail = instanceAvailabilityMap.get(instanceType.trim());
  const selectedPoolAvail = resourcePool
    ? inventoryMap.get(`${resourcePool}:${instanceType.trim()}`)
    : undefined;
  const selectedFlavorFmt = formatFlavorAvailability(
    selectedFlavorAvail,
    selectedPoolAvail,
    selectedFlavorObj?.gpuCount ?? 0,
    zh,
  );

  return (
    <>
      {kindId === "devboxes" && enabledClusters.length > 1 ? (
        <div className="ve-form-row">
          <div className="ve-form-label">{zh ? "目标集群" : "Target Cluster"}</div>
          <div className="ve-form-control">
            <div className="ve-pill-group">
              {enabledClusters.map((cl) => (
                <button
                  key={cl.name}
                  type="button"
                  className={`ve-pill-btn ${targetCluster === cl.name ? "active" : ""}`.trim()}
                  onClick={() => onSelectCluster(cl.name)}
                >
                  <span>{cl.displayName || cl.name}</span>
                  {cl.region ? <span className="ve-pill-meta">{cl.region}</span> : null}
                </button>
              ))}
            </div>
          </div>
        </div>
      ) : null}

      <div className="ve-form-row">
        <div className="ve-form-label">
          {zh ? "计算规格 (InstanceType)" : "Instance Type"}
          <span className="req-star">*</span>
        </div>
        <div className="ve-form-control">
          {visibleFlavors.length > 0 ? (
            <>
              {visibleFlavors.length > 2 ? (
                <div className="row" style={{ gap: 6, flexWrap: "wrap", marginBottom: 10 }}>
                  {filterChips.map((chip) => (
                    <button
                      key={chip.id}
                      type="button"
                      className={`ve-chip-btn ${gpuFilter === chip.id ? "active" : ""}`.trim()}
                      onClick={() => setGpuFilter(chip.id)}
                    >
                      {chip.label}
                    </button>
                  ))}
                  <button
                    type="button"
                    className={`ve-chip-btn ${onlyAvailable ? "active" : ""}`.trim()}
                    onClick={() => setOnlyAvailable((v) => !v)}
                  >
                    {zh ? "仅看当前可启动" : "Available now"}
                  </button>
                </div>
              ) : null}
              {filteredFlavors.length === 0 ? (
                <div className="ve-empty-inline">
                  {zh ? "当前筛选条件下无匹配规格。" : "No instance types match this filter."}{" "}
                  <button
                    type="button"
                    className="ve-link-action"
                    onClick={() => {
                      setGpuFilter("all");
                      setOnlyAvailable(false);
                    }}
                  >
                    {zh ? "重置筛选" : "Reset"}
                  </button>
                </div>
              ) : (
                <div className="ve-flavor-grid">
                  {filteredFlavors.map((f) => {
                    const instAvail = instanceAvailabilityMap.get(f.name);
                    const poolAvail = resourcePool ? inventoryMap.get(`${resourcePool}:${f.name}`) : undefined;
                    const fmt = formatFlavorAvailability(instAvail, poolAvail, f.gpuCount, zh);
                    const selected = instanceType === f.name;
                    return (
                      <button
                        key={f.name}
                        type="button"
                        disabled={fmt?.disabled}
                        className={`ve-flavor-card ${selected ? "active" : ""} ${fmt?.disabled ? "disabled" : ""}`.trim()}
                        onClick={() => {
                          if (!fmt?.disabled) onSelectInstanceType(f.name);
                        }}
                      >
                        <div className="ve-flavor-head">
                          <span className="ve-flavor-name mono">{f.name}</span>
                          {fmt ? (
                            <span className={`ve-avail-badge ${fmt.tone}`.trim()}>{fmt.badge}</span>
                          ) : null}
                        </div>
                        <div className="ve-flavor-spec">
                          {f.gpuCount > 0
                            ? `${f.gpuCount} × ${f.gpuType || "GPU"}`
                            : zh
                              ? "纯 CPU 规格"
                              : "CPU Only"}
                          {f.cpu ? ` · ${f.cpu}C` : ""}
                          {f.memoryGiB
                            ? ` · ${/^[0-9.]+$/.test(f.memoryGiB) ? `${f.memoryGiB}GiB` : f.memoryGiB}`
                            : ""}
                          {f.rdma ? " · RDMA" : ""}
                        </div>
                      </button>
                    );
                  })}
                </div>
              )}
            </>
          ) : (
            <input
              type="text"
              className="ve-input-wide"
              value={instanceType}
              disabled={busy}
              placeholder="h20-8"
              onChange={(e) => onSelectInstanceType(e.target.value)}
            />
          )}
          {selectedFlavorFmt?.hint ? (
            <div className="field-hint">{selectedFlavorFmt.hint}</div>
          ) : null}
        </div>
      </div>
    </>
  );
}

export function WorkloadVolumesSection({
  kindId,
  zh,
  targetCluster,
  volumes,
  storageCatalog,
  onChangeVolumes,
}: {
  kindId: WorkloadKindId;
  zh: boolean;
  targetCluster: string;
  volumes: VolumeRow[];
  storageCatalog: Record<string, string[]>;
  onChangeVolumes: (updater: (prev: VolumeRow[]) => VolumeRow[]) => void;
}) {
  const volumeKindOptions = VOLUME_KINDS_BY_WORKLOAD[kindId];
  const showSubPath = true;

  const addVolumeRow = () => {
    const first = volumeKindOptions[0];
    onChangeVolumes((prev) => [
      ...prev,
      {
        kind: first?.kind ?? "pvc",
        name: (first?.lookupKey ? storageCatalog[first.lookupKey]?.[0] : "") ?? "",
        mountPath: first?.kind === "modelCache" ? "/models" : "/mnt/data",
        subPath: "",
        readOnly: first?.kind === "modelCache",
      },
    ]);
  };

  return (
    <section className="ve-create-section" id="sec-storage">
      <div className="ve-create-section-head">
        <div>
          <h3 className="ve-create-section-title">{zh ? "存储与模型挂载" : "Storage & Model Mounts"}</h3>
          <p className="ve-create-section-sub">
            {kindId === "devboxes"
              ? zh
                ? "将同命名空间的 PersistentVolumeClaim 挂载到开发机目录（spec.volumes[]）"
                : "Mount PersistentVolumeClaims from this namespace into the DevBox (spec.volumes[])"
              : kindId === "traintasks"
                ? zh
                  ? "挂载同命名空间 PVC（spec.sharedStorage[]）或 ModelDock 缓存（spec.modelMounts[]）"
                  : "Attach namespace PVCs (spec.sharedStorage[]) or ModelDock caches (spec.modelMounts[])"
                : zh
                  ? "挂载同命名空间 PVC 到推理服务容器（spec.volumes[]）"
                  : "Mount namespace PVCs into serving worker containers (spec.volumes[])"}
            {targetCluster
              ? zh
                ? ` · 集群 (${targetCluster})`
                : ` · Cluster (${targetCluster})`
              : ""}
          </p>
        </div>
        <button type="button" className="btn btn-sm" onClick={addVolumeRow}>
          + {zh ? "添加挂载" : "Add Mount"}
        </button>
      </div>

      {volumes.length === 0 ? (
        <div className="ve-empty-inline">
          {zh
            ? "暂未配置额外存储挂载，点击右上角「+ 添加挂载」按需绑定 PVC 或模型缓存。"
            : "No extra storage mounts configured yet. Click + Add Mount to attach PVCs or model caches."}
        </div>
      ) : (
        <div className="ve-subtable-wrap">
          <table className="ve-subtable">
            <thead>
              <tr>
                <th>{zh ? "挂载类型" : "Type"}</th>
                <th>{zh ? "资源名称" : "Claim / Cache Name"}</th>
                <th>{zh ? "挂载路径" : "Mount Path"}</th>
                {showSubPath ? <th>{zh ? "子路径（可选）" : "SubPath"}</th> : null}
                <th>{zh ? "只读" : "RO"}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {volumes.map((row, idx) => {
                const kindMeta = volumeKindOptions.find((o) => o.kind === row.kind);
                const opts = kindMeta?.lookupKey ? storageCatalog[kindMeta.lookupKey] ?? [] : [];
                return (
                  <tr key={`${row.kind}-${idx}`}>
                    <td>
                      <select
                        value={row.kind}
                        onChange={(e) => {
                          const nextKind = e.target.value;
                          const nextMeta = volumeKindOptions.find((o) => o.kind === nextKind);
                          const nextOpts = nextMeta?.lookupKey
                            ? storageCatalog[nextMeta.lookupKey] ?? []
                            : [];
                          onChangeVolumes((prev) =>
                            prev.map((item, i) =>
                              i === idx
                                ? {
                                    ...item,
                                    kind: nextKind,
                                    name: nextOpts[0] ?? "",
                                    mountPath: nextKind === "modelCache" ? "/models" : "/mnt/data",
                                    readOnly: nextKind === "modelCache",
                                  }
                                : item,
                            ),
                          );
                        }}
                      >
                        {volumeKindOptions.map((o) => (
                          <option key={o.kind} value={o.kind}>
                            {zh ? o.zh : o.en}
                          </option>
                        ))}
                      </select>
                    </td>
                    <td>
                      {opts.length > 0 ? (
                        <select
                          value={row.name}
                          onChange={(e) =>
                            onChangeVolumes((prev) =>
                              prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                            )
                          }
                        >
                          <option value="">{zh ? "请选择" : "Select"}</option>
                          {opts.map((n) => (
                            <option key={n} value={n}>
                              {n}
                            </option>
                          ))}
                        </select>
                      ) : (
                        <input
                          type="text"
                          value={row.name}
                          placeholder={zh ? "输入 PVC / 缓存名称" : "PVC or cache name"}
                          onChange={(e) =>
                            onChangeVolumes((prev) =>
                              prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                            )
                          }
                        />
                      )}
                    </td>
                    <td>
                      <input
                        type="text"
                        className="mono"
                        value={row.mountPath}
                        placeholder="/mnt/data"
                        onChange={(e) =>
                          onChangeVolumes((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, mountPath: e.target.value } : item,
                            ),
                          )
                        }
                      />
                    </td>
                    {showSubPath ? (
                      <td>
                        <input
                          type="text"
                          className="mono"
                          value={row.subPath}
                          placeholder="sub/dir"
                          disabled={row.kind === "modelCache"}
                          onChange={(e) =>
                            onChangeVolumes((prev) =>
                              prev.map((item, i) =>
                                i === idx ? { ...item, subPath: e.target.value } : item,
                              ),
                            )
                          }
                        />
                      </td>
                    ) : null}
                    <td style={{ textAlign: "center" }}>
                      <input
                        type="checkbox"
                        checked={row.kind === "modelCache" ? true : row.readOnly}
                        disabled={row.kind === "modelCache"}
                        onChange={(e) =>
                          onChangeVolumes((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, readOnly: e.target.checked } : item,
                            ),
                          )
                        }
                      />
                    </td>
                    <td>
                      <button
                        type="button"
                        className="ve-link-action danger"
                        onClick={() => onChangeVolumes((prev) => prev.filter((_, i) => i !== idx))}
                      >
                        {zh ? "移除" : "Remove"}
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

export function WorkloadEnvEditor({
  zh,
  envRows,
  onChangeEnvRows,
}: {
  zh: boolean;
  envRows: EnvRow[];
  onChangeEnvRows: (updater: (prev: EnvRow[]) => EnvRow[]) => void;
}) {
  const applyPreset = (vars: EnvRow[]) => {
    onChangeEnvRows((prev) => {
      const next = [...prev];
      for (const v of vars) {
        const idx = next.findIndex((r) => r.key.trim() === v.key);
        if (idx >= 0) {
          next[idx] = { key: v.key, value: v.value };
        } else {
          next.push({ key: v.key, value: v.value });
        }
      }
      return next;
    });
  };

  return (
    <div className="ve-form-row">
      <div className="ve-form-label">{zh ? "环境变量" : "Env Vars"}</div>
      <div className="ve-form-control">
        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginBottom: 8 }}>
          {ML_ENV_PRESETS.map((preset) => {
            const active = preset.vars.every((v) =>
              envRows.some((r) => r.key.trim() === v.key && r.value.trim() === v.value),
            );
            return (
              <button
                key={preset.id}
                type="button"
                className={`ve-chip-btn ${active ? "active" : ""}`.trim()}
                title={preset.vars.map((v) => `${v.key}=${v.value}`).join("  ")}
                onClick={() => applyPreset(preset.vars)}
              >
                {zh ? preset.zh : preset.en}
              </button>
            );
          })}
        </div>
        {envRows.map((row, idx) => (
          <div key={idx} className="row" style={{ gap: 8, marginBottom: 8 }}>
            <input
              type="text"
              className="mono"
              style={{ width: 200 }}
              placeholder="KEY"
              value={row.key}
              onChange={(e) =>
                onChangeEnvRows((prev) =>
                  prev.map((item, i) => (i === idx ? { ...item, key: e.target.value } : item)),
                )
              }
            />
            <span className="faint">=</span>
            <input
              type="text"
              className="mono"
              style={{ width: 260 }}
              placeholder="VALUE"
              value={row.value}
              onChange={(e) =>
                onChangeEnvRows((prev) =>
                  prev.map((item, i) => (i === idx ? { ...item, value: e.target.value } : item)),
                )
              }
            />
            <button
              type="button"
              className="ve-link-action danger"
              onClick={() => onChangeEnvRows((prev) => prev.filter((_, i) => i !== idx))}
            >
              {zh ? "删除" : "Delete"}
            </button>
          </div>
        ))}
        <button
          type="button"
          className="btn btn-sm"
          onClick={() => onChangeEnvRows((prev) => [...prev, { key: "", value: "" }])}
        >
          + {zh ? "添加环境变量" : "Add Env Var"}
        </button>
      </div>
    </div>
  );
}
