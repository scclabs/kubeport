import type {
  FlavorAvailability,
  InstanceTypeAvailability,
  ManagedCluster,
} from "../api";
import { NativeSelect } from "@/components/ui/native-select";
import { Pill } from "../ui";
import { formatFlavorAvailability } from "./definitions";

export type WorkloadKindId = "devboxes" | "trainjobs" | "inferservices";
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

export const VOLUME_KINDS_BY_WORKLOAD: Record<
  WorkloadKindId,
  Array<{ kind: string; zh: string; en: string; lookupKey: string }>
> = {
  devboxes: [
    // DevBoxVolume is a PVC reference only; there is no shared-volume,
    // cloud-disk or dataset mount kind in the devbox CRD.
    { kind: "pvc", zh: "自定义 PVC", en: "PVC", lookupKey: "" },
  ],
  trainjobs: [
    { kind: "sharedVolume", zh: "并行共享存储 (SharedVolume)", en: "SharedVolume", lookupKey: "sharedvolumes" },
    { kind: "datasetVersion", zh: "数据集版本 (DatasetVersion)", en: "DatasetVersion", lookupKey: "datasetversions" },
    { kind: "modelVersion", zh: "模型版本 (ModelVersion)", en: "ModelVersion", lookupKey: "modelversions" },
    { kind: "cloudDisk", zh: "云盘 (CloudDisk)", en: "CloudDisk", lookupKey: "clouddisks" },
    { kind: "pvc", zh: "自定义 PVC", en: "PVC", lookupKey: "" },
  ],
  inferservices: [
    { kind: "modelVersion", zh: "模型版本 (ModelVersion)", en: "ModelVersion", lookupKey: "modelversions" },
    { kind: "sharedVolume", zh: "并行共享存储 (SharedVolume)", en: "SharedVolume", lookupKey: "sharedvolumes" },
    { kind: "objectMount", zh: "对象存储挂载 (ObjectMount)", en: "ObjectMount", lookupKey: "objectmounts" },
    { kind: "cloudDisk", zh: "云盘 (CloudDisk)", en: "CloudDisk", lookupKey: "clouddisks" },
    { kind: "pvc", zh: "自定义 PVC", en: "PVC", lookupKey: "" },
  ],
};

export const INFER_PRESETS: Record<
  "vllm" | "sglang" | "tei" | "trtllm",
  { label: string; port: number; servePath: string; args: string; imageHint: string }
> = {
  vllm: {
    label: "+ vLLM (8000)",
    port: 8000,
    servePath: "/health",
    args: "--model /mnt/models --port 8000 --max-model-len 8192",
    imageHint: "vllm/vllm-openai:latest",
  },
  sglang: {
    label: "+ SGLang (30000)",
    port: 30000,
    servePath: "/health",
    args: "--model-path /mnt/models --host 0.0.0.0 --port 30000",
    imageHint: "lmsysorg/sglang:latest",
  },
  tei: {
    label: "+ TEI (8080)",
    port: 8080,
    servePath: "/health",
    args: "--model-id /mnt/models --port 8080",
    imageHint: "ghcr.io/huggingface/text-embeddings-inference:latest",
  },
  trtllm: {
    label: "+ TRT-LLM (8001)",
    port: 8001,
    servePath: "/v2/health/ready",
    args: "--model-repository /mnt/models --http-port 8001",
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
        {kindId !== "devboxes" ? <span className="req-star">*</span> : null}
      </div>
      <div className="ve-form-control">
        <div className="ve-pill-group">
          {(
            [
              ["preset", zh ? "预置镜像" : "Preset Images"],
              ["custom", zh ? "自定义镜像" : "Custom Images"],
              ["url", zh ? "镜像 URL" : "Image URL"],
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
                kindId === "inferservices"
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
              <option value="">{zh ? "请选择私有仓库镜像" : "Select workspace image"}</option>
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
                  ? "当前工作空间暂无已推送的私有镜像仓库，可直接输入镜像地址。"
                  : "No custom repositories found in this workspace; type an image ref directly."}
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
              kindId === "inferservices"
                ? "vllm/vllm-openai:latest"
                : "nvcr.io/nvidia/pytorch:24.10-py3"
            }
            onChange={(e) => onImageChange(e.target.value)}
          />
        )}

        {kindId === "devboxes" ? (
          <div className="ve-inline-alert">
            {zh
              ? "镜像归档提示：创建后支持一键将开发机系统盘导出为自定义镜像并推送至私有镜像仓库（:commitImage）。"
              : "Tip: After creation, you can snapshot the persistent system disk into a custom OCI image (:commitImage)."}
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
        <div className="ve-form-label">
          {zh ? "资源池" : "Resource Pool"}
          {kindId !== "devboxes" ? <span className="req-star">*</span> : null}
        </div>
        <div className="ve-form-control">
          {pools.length > 0 ? (
            <div className="ve-pill-group">
              {kindId === "devboxes" ? (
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
              ) : null}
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
                kindId === "devboxes"
                  ? zh
                    ? "留空由 Kueue 逻辑池自动调度"
                    : "Leave empty for Kueue logical pool routing"
                  : "gpu-h100"
              }
              onChange={(e) => onSelectPool(e.target.value)}
            />
          )}
          {targetCluster ? (
            <div className="row" style={{ gap: 6, marginTop: 6 }}>
              <Pill label={`${zh ? "目标集群" : "Target Cluster"}: ${targetCluster}`} tone="live" />
            </div>
          ) : null}
          {kindId === "devboxes" ? (
            <div className="field-hint">
              {zh
                ? "仅在需要固定调度到独占包机池时填写；留空则通过工作空间逻辑队列自动匹配兼容物理池。"
                : "Optional escape hatch to pin a dedicated pool; leave unset for Kueue logical pool routing."}
            </div>
          ) : null}
        </div>
      </div>

      <div className="ve-form-row">
        <div className="ve-form-label">{zh ? "资源队列" : "Queue"}</div>
        <div className="ve-form-control">
          {queues.length > 0 ? (
            <NativeSelect
              className="ve-input-md"
              value={queue}
              disabled={busy}
              onChange={(e) => onQueueChange(e.target.value)}
            >
              <option value="">{zh ? "默认按需队列（ondemand）" : "Default (ondemand)"}</option>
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
                ? "交互式开发机默认运行在 ondemand 队列（屏蔽 spot 抢占队列），仅在使用自定义子队列时调整。"
                : "DevBoxes use the non-preemptible ondemand queue (spot is disallowed)."}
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
          {zh ? "计算规格" : "Instance Type"}
          {kindId !== "devboxes" ? <span className="req-star">*</span> : null}
        </div>
        <div className="ve-form-control">
          {visibleFlavors.length > 0 ? (
            <div className="ve-flavor-grid">
              {visibleFlavors.map((f) => {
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
          ) : (
            <input
              type="text"
              className="ve-input-wide"
              value={instanceType}
              disabled={busy}
              placeholder="h100-1"
              onChange={(e) => onSelectInstanceType(e.target.value)}
            />
          )}
          {selectedFlavorFmt?.hint ? (
            <div className="field-hint">{selectedFlavorFmt.hint}</div>
          ) : null}
          {kindId === "devboxes" ? (
            <div className="field-hint">
              {zh
                ? "默认按 Kueue 逻辑池自动匹配兼容资源并结合工作空间配额展示可启动台数；创建后仍支持 CPU/GPU 无损改配（:resize）。"
                : "Routed via Kueue logical pool with workspace-aware startable counts; supports lossless CPU/GPU :resize after creation."}
            </div>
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
  // DevBoxVolume has no subPath and needs a mount path, unlike the workload
  // volume shapes the other kinds use.
  const showSubPath = kindId !== "devboxes";

  const addVolumeRow = () => {
    const first = volumeKindOptions[0];
    onChangeVolumes((prev) => [
      ...prev,
      {
        kind: first?.kind ?? "sharedVolume",
        name: (first?.lookupKey ? storageCatalog[first.lookupKey]?.[0] : "") ?? "",
        mountPath: "",
        subPath: "",
        readOnly: false,
      },
    ]);
  };

  return (
    <section className="ve-create-section" id="sec-storage">
      <div className="ve-create-section-head">
        <div>
          <h3 className="ve-create-section-title">{zh ? "存储挂载" : "Storage Mounts"}</h3>
          <p className="ve-create-section-sub">
            {kindId === "devboxes"
              ? zh
                ? "将同命名空间的 PVC 挂载到开发机目录（对应 API 字段 volumes[]）"
                : "Mount PersistentVolumeClaims from this namespace into the devbox (volumes[])"
              : zh
                ? "挂载并行共享存储、对象存储或公共数据集至容器目录（对应 API 字段 volumes[]）"
                : "Mount shared volumes, object storage, or datasets into the workload (volumes[])"}
            {targetCluster
              ? zh
                ? ` · 仅列出同集群 (${targetCluster}) 内可挂载存储`
                : ` · Showing volumes in cluster ${targetCluster}`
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
            ? "暂未配置额外存储挂载，点击右上角「+ 添加挂载」按需挂载存储卷。"
            : "No extra storage mounts configured yet. Click + Add Mount to attach volumes."}
        </div>
      ) : (
        <div className="ve-subtable-wrap">
          <table className="ve-subtable">
            <thead>
              <tr>
                <th>{zh ? "卷类型" : "Kind"}</th>
                <th>{zh ? "存储名称" : "Name"}</th>
                <th>{showSubPath ? (zh ? "挂载路径（可选）" : "Mount Path") : zh ? "挂载路径" : "Mount Path"}</th>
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
                                ? { ...item, kind: nextKind, name: nextOpts[0] ?? "" }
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
                          placeholder={zh ? "输入存储卷名称" : "Volume name"}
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
                        checked={row.readOnly}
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
  return (
    <div className="ve-form-row">
      <div className="ve-form-label">{zh ? "环境变量" : "Env Vars"}</div>
      <div className="ve-form-control">
        {envRows.map((row, idx) => (
          <div key={`${row.key}-${idx}`} className="row" style={{ gap: 8, marginBottom: 8 }}>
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
