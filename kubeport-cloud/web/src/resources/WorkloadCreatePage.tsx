/**
 * Volcengine Machine Learning Platform (MLP) Full-Page Creation Flows for core
 * AI compute workloads (`devboxes`, `trainjobs`, `inferservices`):
 *
 *   - Submits clean semantic flat JSON payloads directly to kp-apiserver's
 *     canonical Google AIP REST API (`POST /v1/workspaces/{ws}/{collection}`).
 *   - 3-mode image picker (Preset ClusterImage filtered by workload scope /
 *     Custom workspace ImageRepository / Custom Image URL).
 *   - Linked ResourcePool -> InstanceType pill/card selector enriched with
 *     real-time per-flavor inventory (`startable` & `freeGPU` from `/inventory`).
 *   - Dynamic storage volume mounts (`volumes[]`) and environment variables (`env`).
 *   - Workload-specific Volcengine MLP UX:
 *       * DevBox: persistent system disk presets, SSH status, named access.ports presets,
 *         idle auto-shutdown presets, BuildKit & CPUSet toggles.
 *       * TrainJob: left anchor rail, shell/torchrun command editor with presets,
 *         framework + workers + RDMA, checkpoint persistence & fault-tolerance retries.
 *       * InferService: 2-step stepper header, model + modelVersion linkage,
 *         vLLM/SGLang/TEI/TRT-LLM quick presets, distributed LWS, rollout & autoscaling.
 *   - Sticky bottom footer with live configuration summary + Cancel / Create.
 */

import { useEffect, useMemo, useState } from "react";
import {
  createKind,
  getInventory,
  getKind,
  listFleetResourcePools,
  listFull,
  v1CollectionPath,
  type FlavorAvailability,
  type InstanceTypeAvailability,
  type ProjectedObject,
} from "../api";
import { useI18n } from "../i18n";
import { notify } from "../toast";
import { Notice, Pill } from "../ui";
import { errorLine, useMutation } from "../useMutation";
import type { Fleet } from "../viewprops";
import { storedSSHKeys } from "../views/Settings";
import {
  buildCheckpointSpec,
  formatFlavorAvailability,
  getPath,
  metaOf,
  parseArgv,
  poolMetrics,
  validateName,
  type ResourceDef,
} from "./definitions";

export type WorkloadKindId = "devboxes" | "trainjobs" | "inferservices";

export function isFullPageWorkload(id: string): id is WorkloadKindId {
  return id === "devboxes" || id === "trainjobs" || id === "inferservices";
}

type ImageSourceMode = "preset" | "custom" | "url";

interface VolumeRow {
  kind: string;
  name: string;
  mountPath: string;
  subPath: string;
  readOnly: boolean;
}

interface EnvRow {
  key: string;
  value: string;
}

interface PoolItem {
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

interface FlavorItem {
  name: string;
  displayName: string;
  gpuCount: number;
  gpuType: string;
  cpu: string;
  memoryGiB: string;
  rdma: boolean;
  pools: string[];
}

interface PresetImageItem {
  name: string;
  displayName: string;
  image: string;
  category: string;
  recommended: boolean;
}

interface CustomImageItem {
  name: string;
  ref: string;
  label: string;
}

function asString(v: unknown): string {
  return typeof v === "string" ? v.trim() : v != null ? String(v) : "";
}

function asNumber(v: unknown, fallback = 0): number {
  if (typeof v === "number" && Number.isFinite(v)) return v;
  if (typeof v === "string" && v.trim()) {
    const n = Number(v);
    if (Number.isFinite(n)) return n;
  }
  return fallback;
}

function asStringArray(v: unknown): string[] {
  return Array.isArray(v) ? v.map((x) => String(x)).filter(Boolean) : [];
}

function pickDefaultFlavor(
  candidates: FlavorItem[],
  availMap: Map<string, InstanceTypeAvailability>,
  isDevBox: boolean,
): string {
  const allowed = candidates.filter((f) => availMap.get(f.name)?.state !== "exceeds_quota");
  const list = allowed.length > 0 ? allowed : candidates;
  if (isDevBox) {
    const cpuStartable = list.find(
      (f) => f.gpuCount === 0 && (availMap.get(f.name)?.startable ?? 1) > 0,
    );
    if (cpuStartable) return cpuStartable.name;
    const cpuAny = list.find((f) => f.gpuCount === 0);
    if (cpuAny) return cpuAny.name;
  }
  const startable = list.find((f) => (availMap.get(f.name)?.startable ?? 1) > 0);
  return startable?.name || list[0]?.name || "";
}

function defaultScopeFor(kindId: WorkloadKindId): string {
  if (kindId === "devboxes") return "devbox";
  if (kindId === "trainjobs") return "train";
  return "infer";
}

const VOLUME_KINDS_BY_WORKLOAD: Record<
  WorkloadKindId,
  Array<{ kind: string; zh: string; en: string; lookupKey: string }>
> = {
  devboxes: [
    { kind: "sharedVolume", zh: "并行共享存储 (SharedVolume)", en: "SharedVolume", lookupKey: "sharedvolumes" },
    { kind: "cloudDisk", zh: "云盘 (CloudDisk)", en: "CloudDisk", lookupKey: "clouddisks" },
    { kind: "publicData", zh: "公共数据 (PublicData)", en: "PublicData", lookupKey: "publicdata" },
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

const INFER_PRESETS: Record<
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

export function WorkloadCreatePage({
  def,
  workspace,
  fleet,
  onCancel,
  onCreated,
}: {
  def: ResourceDef;
  workspace: string;
  fleet: Fleet;
  onCancel: () => void;
  onCreated: (created?: ProjectedObject & Record<string, unknown>, targetCluster?: string) => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const kindId = def.id as WorkloadKindId;
  const workspaces = fleet.workspaces;

  const [formError, setFormError] = useState("");
  const [activeAnchor, setActiveAnchor] = useState("sec-env");

  // Common basic fields
  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [targetWs, setTargetWs] = useState(() => workspace || workspaces[0] || "");
  const [displayName, setDisplayName] = useState("");
  const [owner, setOwner] = useState(() => fleet.whoami?.user || fleet.whoami?.principal || "");

  // Image 3-mode state
  const [imageMode, setImageMode] = useState<ImageSourceMode>("preset");
  const [image, setImage] = useState("");

  // Compute placement
  const [resourcePool, setResourcePool] = useState("");
  const [queue, setQueue] = useState("");
  const [instanceType, setInstanceType] = useState("");
  const [priority, setPriority] = useState("");

  // Volumes & Env
  const [volumes, setVolumes] = useState<VolumeRow[]>([]);
  const [envRows, setEnvRows] = useState<EnvRow[]>([]);
  const [showAdvanced, setShowAdvanced] = useState(false);

type DevBoxPortRow = {
  id: string;
  name: string;
  port: string;
  protocol: "HTTP" | "GRPC";
};

const DEVBOX_PORT_PRESETS: Array<{ name: string; port: number; protocol: "HTTP" | "GRPC"; label: string }> = [
  { name: "jupyter", port: 8888, protocol: "HTTP", label: "8888 · Jupyter" },
  { name: "tensorboard", port: 6006, protocol: "HTTP", label: "6006 · TensorBoard" },
  { name: "web", port: 8080, protocol: "HTTP", label: "8080 · Web" },
  { name: "vscode", port: 8443, protocol: "HTTP", label: "8443 · VS Code" },
  { name: "grpc", port: 9090, protocol: "GRPC", label: "9090 · gRPC" },
];

  // DevBox specific
  const [systemDiskGiB, setSystemDiskGiB] = useState("100");
  const [systemDiskStorageClass, setSystemDiskStorageClass] = useState("");
  const [retentionDaysAfterStop, setRetentionDaysAfterStop] = useState("");
  const [idleShutdownMinutes, setIdleShutdownMinutes] = useState("60");
  const [maxRuntimeHours, setMaxRuntimeHours] = useState("");
  const [sshEnabled, setSshEnabled] = useState(true);
  const [sshKeysText, setSshKeysText] = useState(() => storedSSHKeys().join("\n"));
  const [devboxPorts, setDevboxPorts] = useState<DevBoxPortRow[]>([
    { id: "p-init-1", name: "jupyter", port: "8888", protocol: "HTTP" },
  ]);
  const [suspend, setSuspend] = useState(false);

  // TrainJob specific
  const [framework, setFramework] = useState<"Torchrun" | "DDP" | "MPI" | "Ray">("Torchrun");
  const [workers, setWorkers] = useState("1");
  const [commandText, setCommandText] = useState("torchrun --nproc_per_node=1 train.py");
  const [trainArgsText, setTrainArgsText] = useState("");
  const [rdma, setRdma] = useState(false);
  const [preemptible, setPreemptible] = useState(false);
  const [maxRetries, setMaxRetries] = useState("0");
  const [maxRuntimeSeconds, setMaxRuntimeSeconds] = useState("");
  const [ckptEnabled, setCkptEnabled] = useState(false);
  const [ckptVolume, setCkptVolume] = useState("");
  const [ckptPath, setCkptPath] = useState("");
  const [ckptInterval, setCkptInterval] = useState("1800");

  // InferService specific
  const [model, setModel] = useState("");
  const [modelVersion, setModelVersion] = useState("");
  const [replicas, setReplicas] = useState("1");
  const [port, setPort] = useState("8000");
  const [servePath, setServePath] = useState("/health");
  const [inferArgsText, setInferArgsText] = useState("");
  const [distEnabled, setDistEnabled] = useState(false);
  const [distWorkers, setDistWorkers] = useState("1");
  const [distParallelism, setDistParallelism] = useState<"tensor" | "pipeline" | "expert" | "data">("tensor");
  const [distTpSize, setDistTpSize] = useState("8");
  const [distRdma, setDistRdma] = useState(true);
  const [rolloutStrategy, setRolloutStrategy] = useState<"RollingUpdate" | "Canary" | "ManualBatch">("RollingUpdate");
  const [drainSeconds, setDrainSeconds] = useState("15");
  const [canaryTrafficPercent, setCanaryTrafficPercent] = useState("20");
  const [autoscaleEnabled, setAutoscaleEnabled] = useState(false);
  const [minReplicas, setMinReplicas] = useState("1");
  const [maxReplicas, setMaxReplicas] = useState("4");
  const [autoscaleMetric, setAutoscaleMetric] = useState<"queue-depth" | "qps" | "gpu-cache" | "custom">("queue-depth");
  const [autoscaleTarget, setAutoscaleTarget] = useState("10");

  // Live cluster data
  const scope = targetWs.trim() || workspace || undefined;
  const defaultCluster = fleet.clusters?.[0]?.name || fleet.cluster?.name || "";
  const [targetCluster, setTargetCluster] = useState(defaultCluster);
  const [rawFleetPools, setRawFleetPools] = useState<
    Array<{
      cluster: string;
      region?: string;
      clusterDisplayName?: string;
      object: Record<string, unknown>;
    }>
  >([]);
  const [wsAllowedPools, setWsAllowedPools] = useState<string[]>([]);
  const [flavors, setFlavors] = useState<FlavorItem[]>([]);
  const [inventory, setInventory] = useState<FlavorAvailability[]>([]);
  const [instanceInventory, setInstanceInventory] = useState<InstanceTypeAvailability[]>([]);
  const [queues, setQueues] = useState<string[]>([]);
  const [presetImages, setPresetImages] = useState<PresetImageItem[]>([]);
  const [customImages, setCustomImages] = useState<CustomImageItem[]>([]);
  const [models, setModels] = useState<string[]>([]);
  const [modelVersions, setModelVersions] = useState<Array<{ name: string; model: string }>>([]);
  const [storageCatalog, setStorageCatalog] = useState<Record<string, string[]>>({});
  const [loadingLookups, setLoadingLookups] = useState(true);

  useEffect(() => {
    let live = true;
    listFleetResourcePools({ workspace: scope })
      .then((res) =>
        (res.items ?? []).map((it) => ({
          cluster: it.cluster,
          region: it.region,
          clusterDisplayName: it.clusterDisplayName,
          object: it.object,
        })),
      )
      .catch(async () => {
        const list = await listFull(
          "resourcepools",
          scope,
          undefined,
          defaultCluster || undefined,
        ).catch(() => []);
        return list.map((object) => ({ cluster: defaultCluster, object }));
      })
      .then((items) => {
        if (live) {
          setRawFleetPools(items);
        }
      });
    return () => {
      live = false;
    };
  }, [kindId, scope, defaultCluster]);

  const pools: PoolItem[] = useMemo(() => {
    return rawFleetPools
      .filter((entry) => {
        const p = entry.object;
        const m = metaOf(p);
        if (entry.cluster === targetCluster && wsAllowedPools.length > 0 && !wsAllowedPools.includes(m.name)) {
          return false;
        }
        const prov = asString(getPath(p, "spec.provisioning")) || "ondemand";
        if (prov === "shared-devbox" && kindId !== "devboxes") return false;
        if (prov === "iaas-spot" && kindId === "inferservices") return false;
        return true;
      })
      .map((entry) => {
        const p = entry.object;
        const m = metaOf(p);
        const pm = poolMetrics(p);
        const prov = asString(getPath(p, "spec.provisioning")) || "ondemand";
        const provTag =
          prov === "iaas-spot"
            ? "Spot"
            : prov === "tidal"
              ? zh
                ? "潮汐"
                : "Tidal"
              : prov === "shared-devbox"
                ? "SharedDevBox"
                : zh
                  ? "按需"
                  : "OnDemand";
        const availKind = asString(getPath(p, "spec.availability.kind"));
        const poolType = availKind === "Tidal" ? `${provTag} · Tidal` : provTag;
        return {
          name: m.name,
          displayName: asString(getPath(p, "spec.displayName")) || m.name,
          poolType,
          freeGPU: pm.freeGPU,
          totalGPU: pm.totalGPU,
          allowedFlavors: asStringArray(getPath(p, "spec.instanceTypes")),
          cluster: entry.cluster || undefined,
          region: entry.region || undefined,
          clusterDisplayName: entry.clusterDisplayName || undefined,
        };
      });
  }, [rawFleetPools, scope, targetCluster, wsAllowedPools, kindId, zh]);

  useEffect(() => {
    if (!targetCluster && (defaultCluster || pools[0]?.cluster)) {
      setTargetCluster(defaultCluster || pools[0]?.cluster || "");
    }
    if (pools.length === 0) return;
    if (kindId === "devboxes") {
      // DevBox defaults to Kueue logical pool routing (resourcePool omitted);
      // only clear an explicit pool pin if it no longer exists under the current scope/cluster.
      if (
        resourcePool &&
        !pools.some(
          (p) =>
            p.name === resourcePool &&
            (!targetCluster || !p.cluster || p.cluster === targetCluster),
        )
      ) {
        setResourcePool("");
      }
      return;
    }
    const match = pools.find(
      (p) => p.name === resourcePool && (!targetCluster || !p.cluster || p.cluster === targetCluster),
    );
    if (!match) {
      const samePool = pools.find((p) => p.name === resourcePool);
      const picked = samePool ?? pools[0];
      setResourcePool(picked.name);
      if (picked.cluster && picked.cluster !== targetCluster) {
        setTargetCluster(picked.cluster);
      }
    }
  }, [kindId, pools, resourcePool, targetCluster, defaultCluster]);

  const distinctPoolClusters = useMemo(() => {
    const s = new Set<string>();
    for (const p of pools) {
      if (p.cluster) s.add(p.cluster);
    }
    return s.size;
  }, [pools]);

  useEffect(() => {
    let live = true;
    setLoadingLookups(true);
    const imgScope = defaultScopeFor(kindId);
    const cl = targetCluster.trim() || undefined;

    const safe = <T,>(p: Promise<T>, fallback: T): Promise<T> => p.catch(() => fallback);

    Promise.all([
      scope ? safe(getKind("workspaces", scope, cl), null) : Promise.resolve(null),
      safe(listFull("imageregistries", undefined, undefined, cl), []),
      safe(listFull("instancetypes", undefined, undefined, cl), []),
      safe(listFull("clusterimages", undefined, { scope: imgScope }, cl), []),
      safe(listFull("imagerepositories", scope, undefined, cl), []),
      safe(listFull("sharedvolumes", scope, undefined, cl), []),
      safe(listFull("objectmounts", scope, undefined, cl), []),
      safe(listFull("publicdata", undefined, undefined, cl), []),
      safe(listFull("clouddisks", scope, undefined, cl), []),
      kindId !== "devboxes" ? safe(listFull("models", scope, undefined, cl), []) : Promise.resolve([]),
      kindId !== "devboxes" ? safe(listFull("modelversions", scope, undefined, cl), []) : Promise.resolve([]),
      kindId === "trainjobs" ? safe(listFull("datasetversions", scope, undefined, cl), []) : Promise.resolve([]),
    ]).then(
      ([
        wsObj,
        rawRegistries,
        rawFlavors,
        rawClusterImgs,
        rawRepos,
        rawShared,
        rawObjMounts,
        rawPublic,
        rawDisks,
        rawModels,
        rawModelVers,
        rawDatasetVers,
      ]) => {
        if (!live) return;

        setWsAllowedPools(wsObj ? asStringArray(getPath(wsObj, "spec.resourcePools")) : []);
        const statusQueueNames = Array.isArray(getPath(wsObj, "status.queues"))
          ? (getPath(wsObj, "status.queues") as Array<Record<string, unknown>>)
              .map((q) => asString(q?.name))
              .filter(Boolean)
          : [];
        const subQueueNames = Array.isArray(getPath(wsObj, "spec.subQueues"))
          ? (getPath(wsObj, "spec.subQueues") as Array<Record<string, unknown>>)
              .map((q) => asString(q?.name))
              .filter(Boolean)
          : [];
        const rawQueueNames = Array.from(
          new Set([...(statusQueueNames.length > 0 ? statusQueueNames : ["ondemand", "spot"]), ...subQueueNames]),
        );

        const parsedFlavors: FlavorItem[] = rawFlavors.map((f) => {
          const m = metaOf(f);
          return {
            name: m.name,
            displayName: asString(getPath(f, "spec.displayName")) || m.name,
            gpuCount: asNumber(getPath(f, "spec.gpuCount") ?? getPath(f, "spec.gpu"), 0),
            gpuType: asString(getPath(f, "spec.gpuType") ?? getPath(f, "spec.gpuModel")),
            cpu: asString(getPath(f, "spec.cpu") ?? getPath(f, "spec.cpuCores")),
            memoryGiB: asString(getPath(f, "spec.memoryGiB") ?? getPath(f, "spec.memory")),
            rdma: getPath(f, "spec.rdma") === true,
            pools: asStringArray(getPath(f, "spec.resourcePools")),
          };
        });

        const parsedPresets: PresetImageItem[] = rawClusterImgs
          .map((ci) => {
            const m = metaOf(ci);
            const img = asString(getPath(ci, "spec.image"));
            return {
              name: m.name,
              displayName: asString(getPath(ci, "spec.displayName")) || m.name,
              image: img || m.name,
              category: asString(getPath(ci, "spec.category")),
              recommended: getPath(ci, "spec.recommended") === true,
            };
          })
          .sort((a, b) => Number(b.recommended) - Number(a.recommended));

        const registryHosts = new Map<string, string>();
        for (const r of rawRegistries) {
          const rm = metaOf(r);
          const host = asString(getPath(r, "spec.host"));
          if (rm.name && host) {
            registryHosts.set(rm.name, host.replace(/\/+$/g, ""));
          }
        }

        const parsedCustom: CustomImageItem[] = rawRepos.map((repo) => {
          const m = metaOf(repo);
          const directRef =
            asString(getPath(repo, "status.latestRef")) ||
            asString(getPath(repo, "spec.repository"));
          const regName = asString(getPath(repo, "spec.registry"));
          const regHost = regName ? (registryHosts.get(regName) ?? "") : "";
          const projPath = asString(getPath(repo, "spec.project")) || scope || m.name;
          const ref =
            directRef ||
            (regHost ? `${regHost}/${projPath}:latest` : `${projPath}:latest`);
          return {
            name: m.name,
            ref,
            label: ref !== m.name ? `${m.name} (${ref})` : m.name,
          };
        });

        const nextQueues = rawQueueNames.filter((q) => Boolean(q) && (kindId !== "devboxes" || q !== "spot"));
        setFlavors(parsedFlavors);
        setQueues(nextQueues);
        setQueue((prev) => (prev && nextQueues.includes(prev) ? prev : ""));
        setPresetImages(parsedPresets);
        setCustomImages(parsedCustom);
        setModels(rawModels.map((mo) => metaOf(mo).name).filter(Boolean));
        setModelVersions(
          rawModelVers.map((mv) => ({
            name: metaOf(mv).name,
            model: asString(getPath(mv, "spec.model")),
          })),
        );
        setStorageCatalog({
          sharedvolumes: rawShared.map((x) => metaOf(x).name).filter(Boolean),
          objectmounts: rawObjMounts.map((x) => metaOf(x).name).filter(Boolean),
          publicdata: rawPublic.map((x) => metaOf(x).name).filter(Boolean),
          clouddisks: rawDisks.map((x) => metaOf(x).name).filter(Boolean),
          modelversions: rawModelVers.map((x) => metaOf(x).name).filter(Boolean),
          datasetversions: rawDatasetVers.map((x) => metaOf(x).name).filter(Boolean),
        });

        setImage((prev) => prev || parsedPresets[0]?.image || "");
        setCkptVolume((prev) => prev || metaOf(rawShared[0] ?? {}).name || "");
        setLoadingLookups(false);
      },
    );

    return () => {
      live = false;
    };
  }, [kindId, scope, targetCluster]);

  useEffect(() => {
    let live = true;
    const cl = targetCluster.trim() || undefined;
    const pool = resourcePool.trim() || undefined;
    getInventory({ cluster: cl, workspace: scope, resourcePool: pool })
      .catch(() => ({ cluster: "", synced: false, availability: [], instanceTypes: [] }))
      .then((invResp) => {
        if (!live) return;
        setInventory(invResp.availability ?? []);
        setInstanceInventory(invResp.instanceTypes ?? []);
      });
    return () => {
      live = false;
    };
  }, [scope, targetCluster, resourcePool]);

  // Inventory lookup map keyed by `${pool}:${flavor}`
  const inventoryMap = useMemo(() => {
    const m = new Map<string, FlavorAvailability>();
    for (const item of inventory) {
      m.set(`${item.pool}:${item.flavor}`, item);
    }
    return m;
  }, [inventory]);

  const instanceAvailabilityMap = useMemo(() => {
    const m = new Map<string, InstanceTypeAvailability>();
    for (const item of instanceInventory) {
      m.set(item.flavor, item);
    }
    return m;
  }, [instanceInventory]);

  // Filter flavors compatible with selected pool (if constraints declared)
  const visibleFlavors = useMemo(() => {
    if (!resourcePool) return flavors;
    const activePool = pools.find((p) => p.name === resourcePool);
    const filtered = flavors.filter((f) => {
      if (activePool && activePool.allowedFlavors.length > 0 && !activePool.allowedFlavors.includes(f.name)) {
        return false;
      }
      if (f.pools.length > 0 && !f.pools.includes(resourcePool)) {
        return false;
      }
      return true;
    });
    return filtered.length > 0 ? filtered : flavors;
  }, [flavors, pools, resourcePool]);

  // Keep instanceType valid when pool or quota headroom changes
  useEffect(() => {
    if (visibleFlavors.length === 0) return;
    const hasAllowed = visibleFlavors.some(
      (f) => instanceAvailabilityMap.get(f.name)?.state !== "exceeds_quota",
    );
    const currentInPool = visibleFlavors.some((f) => f.name === instanceType);
    const currentBlocked =
      hasAllowed && instanceAvailabilityMap.get(instanceType)?.state === "exceeds_quota";
    if (!currentInPool || currentBlocked) {
      const next = pickDefaultFlavor(visibleFlavors, instanceAvailabilityMap, kindId === "devboxes");
      if (next !== instanceType) {
        setInstanceType(next);
      }
    }
  }, [visibleFlavors, instanceType, instanceAvailabilityMap, kindId]);

  // Filter model versions by selected model
  const filteredModelVersions = useMemo(() => {
    if (!model) return modelVersions;
    const byModel = modelVersions.filter((mv) => !mv.model || mv.model === model);
    return byModel.length > 0 ? byModel : modelVersions;
  }, [model, modelVersions]);

  const endpointPath = v1CollectionPath(def.id, targetWs.trim() || "{workspace}");
  const nameError = nameTouched ? validateName(name, locale) : undefined;

  // Build flat kp-apiserver /v1 REST JSON payload from current form state
  const buildPayload = (): { payload?: Record<string, unknown>; error?: string } => {
    const trimmedName = name.trim();
    const nErr = validateName(trimmedName, locale);
    if (nErr) return { error: nErr };
    const ws = targetWs.trim();
    if (!ws) return { error: zh ? "请选择工作空间。" : "Select a workspace." };
    if (kindId !== "devboxes") {
      if (!image.trim()) {
        return { error: zh ? "请选择或输入容器镜像。" : "Select or enter a container image." };
      }
      if (!resourcePool.trim()) {
        return { error: zh ? "请选择资源池。" : "Select a resource pool." };
      }
      if (!instanceType.trim()) {
        return { error: zh ? "请选择计算规格。" : "Select an instance type." };
      }
    }
    if (
      instanceType.trim() &&
      instanceAvailabilityMap.get(instanceType.trim())?.state === "exceeds_quota"
    ) {
      return {
        error: zh
          ? "所选计算规格超出当前工作空间配额上限，请更换较小规格。"
          : "Selected instance type exceeds workspace quota ceiling.",
      };
    }

    const payload: Record<string, unknown> = {
      name: trimmedName,
      workspace: ws,
      ...(displayName.trim() ? { displayName: displayName.trim() } : {}),
      ...(image.trim() ? { image: image.trim() } : {}),
      ...(resourcePool.trim() ? { resourcePool: resourcePool.trim() } : {}),
      ...(queue.trim() ? { queue: queue.trim() } : {}),
      ...(instanceType.trim() ? { instanceType: instanceType.trim() } : {}),
      ...(priority.trim() ? { priority: priority.trim() } : {}),
    };

    const envMap: Record<string, string> = {};
    for (const row of envRows) {
      if (row.key.trim()) {
        envMap[row.key.trim()] = row.value;
      }
    }
    if (Object.keys(envMap).length > 0) {
      payload.env = envMap;
    }

    const cleanVolumes = volumes
      .filter((v) => v.name.trim())
      .map((v) =>
        kindId === "devboxes"
          ? {
              claimName: v.name.trim(),
              ...(v.mountPath.trim() ? { mountPath: v.mountPath.trim() } : {}),
              ...(v.subPath.trim() ? { subPath: v.subPath.trim() } : {}),
              ...(v.readOnly ? { readOnly: true } : {}),
            }
          : {
              kind: v.kind,
              name: v.name.trim(),
              ...(v.mountPath.trim() ? { mountPath: v.mountPath.trim() } : {}),
              ...(v.subPath.trim() ? { subPath: v.subPath.trim() } : {}),
              ...(v.readOnly ? { readOnly: true } : {}),
            },
      );
    if (cleanVolumes.length > 0) {
      payload.volumes = cleanVolumes;
    }

    if (kindId === "devboxes") {
      const disk = Number(systemDiskGiB);
      const systemDiskObj: Record<string, unknown> = {};
      if (Number.isFinite(disk) && disk > 0) systemDiskObj.sizeGiB = disk;
      if (systemDiskStorageClass.trim()) systemDiskObj.storageClassName = systemDiskStorageClass.trim();
      const retention = retentionDaysAfterStop.trim() ? Number(retentionDaysAfterStop) : 0;
      if (Number.isInteger(retention) && retention > 0) systemDiskObj.retentionDaysAfterStop = retention;
      if (Object.keys(systemDiskObj).length > 0) payload.systemDisk = systemDiskObj;

      const lifecycleObj: Record<string, unknown> = {};
      const idle = Number(idleShutdownMinutes);
      if (Number.isFinite(idle) && idle >= 0) lifecycleObj.idleShutdownMinutes = idle;
      const maxHrs = maxRuntimeHours.trim() ? Number(maxRuntimeHours) : 0;
      if (Number.isInteger(maxHrs) && maxHrs > 0) lifecycleObj.maxRuntimeHours = maxHrs;
      if (Object.keys(lifecycleObj).length > 0) payload.lifecycle = lifecycleObj;

      const sshObj: Record<string, unknown> = { enabled: sshEnabled };
      if (sshEnabled) {
        const keys = sshKeysText
          .split(/\r?\n/)
          .map((l) => l.trim())
          .filter((l) => l && !l.startsWith("#"));
        if (keys.length > 0) sshObj.publicKeys = keys;
      }
      const cleanPorts: Array<{ name: string; port: number; protocol: "HTTP" | "GRPC" }> = [];
      for (const row of devboxPorts) {
        const name = row.name.trim().toLowerCase();
        const portNum = Number(row.port.trim());
        if (!name && !row.port.trim()) continue;
        if (!/^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(name) || name.length > 15 || name === "ssh") {
          return {
            error: zh
              ? `端口名称 "${row.name}" 无效（需 1-15 位小写字母/数字/连字符，且不能为 ssh）。`
              : `Invalid port name "${row.name}" (1-15 lowercase alphanumeric/'-' chars, 'ssh' reserved).`,
          };
        }
        if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
          return {
            error: zh ? `端口号 "${row.port}" 必须在 1 到 65535 之间。` : `Port "${row.port}" must be 1..65535.`,
          };
        }
        if (sshEnabled && portNum === 22) {
          return {
            error: zh ? "启用 SSH 时端口 22 已被内置 SSH 占用。" : "Port 22 conflicts with built-in SSH while SSH is enabled.",
          };
        }
        if (cleanPorts.some((p) => p.name === name || p.port === portNum)) {
          return {
            error: zh ? `端口名称或端口号重复：${name}:${portNum}。` : `Duplicate port name or number: ${name}:${portNum}.`,
          };
        }
        cleanPorts.push({ name, port: portNum, protocol: row.protocol });
      }
      payload.access = {
        ssh: sshObj,
        ...(cleanPorts.length > 0 ? { ports: cleanPorts } : {}),
      };
      if (suspend) payload.suspend = true;
    } else if (kindId === "trainjobs") {
      payload.framework = framework;
      const w = Number(workers);
      if (!Number.isInteger(w) || w < 1) {
        return { error: zh ? "Worker 节点数必须为 >= 1 的整数。" : "Workers must be an integer >= 1." };
      }
      payload.workers = w;
      const cmd = parseArgv(commandText.trim());
      if (cmd.length === 0) {
        return { error: zh ? "请填写启动命令。" : "Command is required." };
      }
      payload.command = cmd;
      const args = parseArgv(trainArgsText.trim());
      if (args.length > 0) payload.args = args;
      if (rdma) payload.rdma = true;
      if (preemptible) payload.preemptible = true;
      const retries = Number(maxRetries);
      if (Number.isInteger(retries) && retries > 0) payload.maxRetries = retries;
      const maxRun = Number(maxRuntimeSeconds);
      if (Number.isInteger(maxRun) && maxRun > 0) payload.maxRuntimeSeconds = maxRun;
      if (ckptEnabled) {
        const checkpoint = buildCheckpointSpec(ckptVolume, ckptPath, ckptInterval);
        if (checkpoint) payload.checkpoint = checkpoint;
      }
    } else if (kindId === "inferservices") {
      if (model.trim()) payload.model = model.trim();
      if (modelVersion.trim()) payload.modelVersion = modelVersion.trim();
      const rep = Number(replicas);
      if (!Number.isInteger(rep) || rep < 0) {
        return { error: zh ? "副本数必须为 >= 0 的整数。" : "Replicas must be an integer >= 0." };
      }
      payload.replicas = rep;
      const p = Number(port);
      if (Number.isInteger(p) && p > 0) payload.port = p;
      if (servePath.trim()) payload.servePath = servePath.trim();
      const args = parseArgv(inferArgsText.trim());
      if (args.length > 0) payload.args = args;
      if (distEnabled) {
        payload.distributed = {
          workers: Math.max(1, Number(distWorkers) || 1),
          parallelism: distParallelism,
          ...(Number(distTpSize) > 0 ? { tensorParallelSize: Number(distTpSize) } : {}),
          ...(distRdma ? { rdma: true } : {}),
        };
      }
      payload.rollout = {
        strategy: rolloutStrategy,
        ...(Number(drainSeconds) >= 0 ? { drainSeconds: Number(drainSeconds) } : {}),
        ...(rolloutStrategy === "Canary" && Number(canaryTrafficPercent) > 0
          ? { canaryTrafficPercent: Number(canaryTrafficPercent) }
          : {}),
      };
      if (autoscaleEnabled) {
        payload.autoscaling = {
          minReplicas: Math.max(0, Number(minReplicas) || 1),
          maxReplicas: Math.max(1, Number(maxReplicas) || 4),
          metric: autoscaleMetric,
          ...(autoscaleTarget.trim() ? { target: autoscaleTarget.trim() } : {}),
        };
      }
    }

    return { payload };
  };

  const submitMutation = useMutation(
    async (req: { body: Record<string, unknown>; ws: string; cluster?: string }) =>
      createKind(def.id, req.body, req.ws, req.cluster),
    (created, req) => {
      const createdName = metaOf(created).name || created.name || name.trim() || def.kind;
      notify(
        zh ? `已创建 ${titleLabel} ${createdName}` : `Created ${def.kind} ${createdName}`,
        "success",
      );
      onCreated(created, req.cluster);
      onCancel();
    },
  );

  const handleSubmit = () => {
    setFormError("");
    setNameTouched(true);
    const { payload, error } = buildPayload();
    if (error || !payload) {
      setFormError(error ?? "Invalid configuration");
      return;
    }
    submitMutation.run(`created ${String(payload.name)}`, {
      body: payload,
      ws: targetWs.trim(),
      cluster: targetCluster.trim() || undefined,
    });
  };

  const titleLabel =
    kindId === "devboxes"
      ? zh
        ? "创建开发机"
        : "Create DevBox"
      : kindId === "trainjobs"
        ? zh
          ? "创建训练任务"
          : "Create Training Job"
        : zh
          ? "创建推理服务"
          : "Create Inference Service";

  const submitLabel =
    kindId === "inferservices"
      ? zh
        ? "确认部署推理服务"
        : "Deploy Service"
      : zh
        ? "立即创建"
        : "Create";

  const volumeKindOptions = VOLUME_KINDS_BY_WORKLOAD[kindId];

  const devboxClaimSuggestions = useMemo(() => {
    const sanitize = (s: string) =>
      s
        .toLowerCase()
        .replace(/[^a-z0-9-]+/g, "-")
        .replace(/^-+|-+$/g, "");
    const out: string[] = [];
    for (const n of storageCatalog.clouddisks ?? []) {
      if (n) out.push(`kp-clouddisk-${sanitize(n)}`);
    }
    for (const n of storageCatalog.sharedvolumes ?? []) {
      if (n) out.push(`kp-sharedvolume-${sanitize(n)}`);
    }
    for (const n of storageCatalog.publicdata ?? []) {
      if (n) out.push(`kp-publicdata-${sanitize(n)}`);
    }
    return out;
  }, [storageCatalog]);

  const addVolumeRow = () => {
    if (kindId === "devboxes") {
      setVolumes((prev) => [
        ...prev,
        {
          kind: "pvc",
          name: "",
          mountPath: "",
          subPath: "",
          readOnly: false,
        },
      ]);
      return;
    }
    const first = volumeKindOptions[0];
    setVolumes((prev) => [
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

  const toggleDevboxPort = (preset: { name: string; port: number; protocol: "HTTP" | "GRPC" }) => {
    setDevboxPorts((prev) => {
      const exists = prev.some((r) => Number(r.port.trim()) === preset.port);
      if (exists) {
        return prev.filter((r) => Number(r.port.trim()) !== preset.port);
      }
      return [
        ...prev,
        {
          id: `p-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
          name: preset.name,
          port: String(preset.port),
          protocol: preset.protocol,
        },
      ];
    });
  };

  const applyInferPreset = (presetKey: keyof typeof INFER_PRESETS) => {
    const preset = INFER_PRESETS[presetKey];
    setPort(String(preset.port));
    setServePath(preset.servePath);
    setInferArgsText(preset.args);
    if (!image.trim()) {
      setImageMode("url");
      setImage(preset.imageHint);
    }
  };

  const scrollToSection = (id: string) => {
    setActiveAnchor(id);
    const el = document.getElementById(id);
    el?.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  // Summary strip tokens for sticky footer
  const selectedFlavorObj = flavors.find((f) => f.name === instanceType);
  const summaryItems = useMemo(() => {
    const items: Array<{ label: string; value: string }> = [];
    if (targetCluster) items.push({ label: zh ? "集群" : "Cluster", value: targetCluster });
    if (targetWs) items.push({ label: zh ? "工作空间" : "Workspace", value: targetWs });
    if (resourcePool) items.push({ label: zh ? "资源池" : "Pool", value: resourcePool });
    if (instanceType) {
      const gpuTag =
        selectedFlavorObj && selectedFlavorObj.gpuCount > 0
          ? ` (${selectedFlavorObj.gpuCount}×${selectedFlavorObj.gpuType || "GPU"})`
          : "";
      items.push({ label: zh ? "规格" : "Flavor", value: `${instanceType}${gpuTag}` });
    }
    if (kindId === "devboxes") {
      const scTag = systemDiskStorageClass.trim() ? ` (${systemDiskStorageClass.trim()})` : "";
      items.push({ label: zh ? "系统盘" : "System Disk", value: `${systemDiskGiB || "100"} GiB${scTag}` });
      if (Number(retentionDaysAfterStop) > 0) {
        items.push({ label: zh ? "停机保留" : "Retention", value: `${retentionDaysAfterStop}d` });
      }
      items.push({
        label: zh ? "闲置关机" : "Idle",
        value: Number(idleShutdownMinutes) > 0 ? `${idleShutdownMinutes}m` : zh ? "不关机" : "Never",
      });
      if (Number(maxRuntimeHours) > 0) {
        items.push({ label: zh ? "最长运行" : "Max Runtime", value: `${maxRuntimeHours}h` });
      }
      const activePorts = devboxPorts.filter((p) => p.name.trim() && Number(p.port.trim()) > 0);
      if (activePorts.length > 0) {
        items.push({ label: zh ? "端口" : "Ports", value: `${activePorts.length}` });
      }
    } else if (kindId === "trainjobs") {
      items.push({ label: zh ? "框架" : "Framework", value: `${framework} × ${workers || "1"}` });
      if (rdma) items.push({ label: "RDMA", value: zh ? "开启" : "On" });
      if (preemptible) items.push({ label: zh ? "调度" : "QoS", value: "Spot" });
    } else {
      items.push({ label: zh ? "副本" : "Replicas", value: replicas || "1" });
      items.push({ label: zh ? "端口" : "Port", value: port || "8000" });
    }
    if (volumes.filter((v) => v.name.trim()).length > 0) {
      items.push({
        label: zh ? "挂载卷" : "Volumes",
        value: `${volumes.filter((v) => v.name.trim()).length}`,
      });
    }
    return items;
  }, [
    targetWs,
    resourcePool,
    instanceType,
    selectedFlavorObj,
    kindId,
    systemDiskGiB,
    systemDiskStorageClass,
    idleShutdownMinutes,
    maxRuntimeHours,
    retentionDaysAfterStop,
    devboxPorts,
    framework,
    workers,
    rdma,
    preemptible,
    replicas,
    port,
    volumes,
    targetCluster,
    zh,
  ]);

  const renderImagePicker = () => (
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
                setImageMode(m);
                if (m === "preset" && presetImages[0]) setImage(presetImages[0].image);
                if (m === "custom" && customImages[0]) setImage(customImages[0].ref);
              }}
            >
              {label}
            </button>
          ))}
        </div>

        {imageMode === "preset" ? (
          presetImages.length > 0 ? (
            <select
              className="ve-input-wide"
              value={image}
              disabled={submitMutation.pending}
              onChange={(e) => setImage(e.target.value)}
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
            </select>
          ) : (
            <input
              type="text"
              className="ve-input-wide mono"
              value={image}
              disabled={submitMutation.pending}
              placeholder={
                kindId === "inferservices"
                  ? "vllm/vllm-openai:latest"
                  : "nvcr.io/nvidia/pytorch:24.10-py3"
              }
              onChange={(e) => setImage(e.target.value)}
            />
          )
        ) : imageMode === "custom" ? (
          customImages.length > 0 ? (
            <select
              className="ve-input-wide"
              value={image}
              disabled={submitMutation.pending}
              onChange={(e) => setImage(e.target.value)}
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
            </select>
          ) : (
            <div className="stack" style={{ gap: 6 }}>
              <input
                type="text"
                className="ve-input-wide mono"
                value={image}
                disabled={submitMutation.pending}
                placeholder="registry.internal/workspace/my-image:v1"
                onChange={(e) => setImage(e.target.value)}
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
            disabled={submitMutation.pending}
            placeholder={
              kindId === "inferservices"
                ? "vllm/vllm-openai:latest"
                : "nvcr.io/nvidia/pytorch:24.10-py3"
            }
            onChange={(e) => setImage(e.target.value)}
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

  const renderPoolAndQueueSelector = () => (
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
                  onClick={() => setResourcePool("")}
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
                      setResourcePool(p.name);
                      if (p.cluster && p.cluster !== targetCluster) {
                        setTargetCluster(p.cluster);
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
              disabled={submitMutation.pending}
              placeholder={
                kindId === "devboxes"
                  ? zh
                    ? "留空由 Kueue 逻辑池自动调度"
                    : "Leave empty for Kueue logical pool routing"
                  : "gpu-h100"
              }
              onChange={(e) => setResourcePool(e.target.value)}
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
            <select
              className="ve-input-md"
              value={queue}
              disabled={submitMutation.pending}
              onChange={(e) => setQueue(e.target.value)}
            >
              <option value="">{zh ? "默认按需队列（ondemand）" : "Default (ondemand)"}</option>
              {queues.map((q) => (
                <option key={q} value={q}>
                  {q}
                </option>
              ))}
            </select>
          ) : (
            <input
              type="text"
              className="ve-input-md"
              value={queue}
              disabled={submitMutation.pending}
              placeholder={zh ? "可选，Kueue LocalQueue 名称" : "Optional Kueue LocalQueue"}
              onChange={(e) => setQueue(e.target.value)}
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

  const enabledClusters = (fleet.clusters ?? []).filter((c) => c.enabled !== false);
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

  const renderInstanceTypeSelector = () => (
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
                  onClick={() => setTargetCluster(cl.name)}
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
                      if (!fmt?.disabled) setInstanceType(f.name);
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
                      {f.memoryGiB ? ` · ${f.memoryGiB}GiB` : ""}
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
              disabled={submitMutation.pending}
              placeholder="h100-1"
              onChange={(e) => setInstanceType(e.target.value)}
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

  const renderComputeSelector = () => (
    <>
      {renderPoolAndQueueSelector()}
      {renderInstanceTypeSelector()}
    </>
  );

  const renderVolumesSection = () => (
    <section className="ve-create-section" id="sec-storage">
      <div className="ve-create-section-head">
        <div>
          <h3 className="ve-create-section-title">{zh ? "存储挂载" : "Storage Mounts"}</h3>
          <p className="ve-create-section-sub">
            {zh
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
          {kindId === "devboxes" && devboxClaimSuggestions.length > 0 ? (
            <datalist id="devbox-pvc-suggestions">
              {devboxClaimSuggestions.map((claim) => (
                <option key={claim} value={claim} />
              ))}
            </datalist>
          ) : null}
          <table className="ve-subtable">
            <thead>
              <tr>
                {kindId !== "devboxes" ? <th>{zh ? "卷类型" : "Kind"}</th> : null}
                <th>{kindId === "devboxes" ? (zh ? "PVC 声明名称 (claimName)" : "PVC Claim Name") : (zh ? "存储名称" : "Name")}</th>
                <th>{zh ? "挂载路径（可选）" : "Mount Path"}</th>
                <th>{zh ? "子路径（可选）" : "SubPath"}</th>
                <th>{zh ? "只读" : "RO"}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {volumes.map((row, idx) => {
                const kindMeta = volumeKindOptions.find((o) => o.kind === row.kind);
                const opts = kindMeta?.lookupKey ? storageCatalog[kindMeta.lookupKey] ?? [] : [];
                return (
                  <tr key={idx}>
                    {kindId !== "devboxes" ? (
                      <td>
                        <select
                          value={row.kind}
                          onChange={(e) => {
                            const nextKind = e.target.value;
                            const nextMeta = volumeKindOptions.find((o) => o.kind === nextKind);
                            const nextOpts = nextMeta?.lookupKey
                              ? storageCatalog[nextMeta.lookupKey] ?? []
                              : [];
                            setVolumes((prev) =>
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
                    ) : null}
                    <td>
                      {kindId === "devboxes" ? (
                        <input
                          type="text"
                          className="mono"
                          list={devboxClaimSuggestions.length > 0 ? "devbox-pvc-suggestions" : undefined}
                          value={row.name}
                          placeholder="kp-clouddisk-... / kp-sharedvolume-... / my-pvc"
                          onChange={(e) =>
                            setVolumes((prev) =>
                              prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                            )
                          }
                        />
                      ) : opts.length > 0 ? (
                        <select
                          value={row.name}
                          onChange={(e) =>
                            setVolumes((prev) =>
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
                            setVolumes((prev) =>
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
                          setVolumes((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, mountPath: e.target.value } : item,
                            ),
                          )
                        }
                      />
                    </td>
                    <td>
                      <input
                        type="text"
                        className="mono"
                        value={row.subPath}
                        placeholder="sub/dir"
                        onChange={(e) =>
                          setVolumes((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, subPath: e.target.value } : item,
                            ),
                          )
                        }
                      />
                    </td>
                    <td style={{ textAlign: "center" }}>
                      <input
                        type="checkbox"
                        checked={row.readOnly}
                        onChange={(e) =>
                          setVolumes((prev) =>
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
                        onClick={() => setVolumes((prev) => prev.filter((_, i) => i !== idx))}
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

  const renderEnvEditor = () => (
    <div className="ve-form-row">
      <div className="ve-form-label">{zh ? "环境变量" : "Env Vars"}</div>
      <div className="ve-form-control">
        {envRows.map((row, idx) => (
          <div key={idx} className="row" style={{ gap: 8, marginBottom: 8 }}>
            <input
              type="text"
              className="mono"
              style={{ width: 200 }}
              placeholder="KEY"
              value={row.key}
              onChange={(e) =>
                setEnvRows((prev) =>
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
                setEnvRows((prev) =>
                  prev.map((item, i) => (i === idx ? { ...item, value: e.target.value } : item)),
                )
              }
            />
            <button
              type="button"
              className="ve-link-action danger"
              onClick={() => setEnvRows((prev) => prev.filter((_, i) => i !== idx))}
            >
              {zh ? "删除" : "Delete"}
            </button>
          </div>
        ))}
        <button
          type="button"
          className="btn btn-sm"
          onClick={() => setEnvRows((prev) => [...prev, { key: "", value: "" }])}
        >
          + {zh ? "添加环境变量" : "Add Env Var"}
        </button>
      </div>
    </div>
  );

  const renderBasicInfoFields = () => (
    <>
      <div className="ve-form-row">
        <div className="ve-form-label">
          {zh ? "名称" : "Name"}
          <span className="req-star">*</span>
        </div>
        <div className="ve-form-control">
          <input
            type="text"
            className="ve-input-wide mono"
            value={name}
            disabled={submitMutation.pending}
            spellCheck={false}
            placeholder={`my-${def.singular}`}
            aria-invalid={nameError ? true : undefined}
            onChange={(e) => {
              setName(e.target.value);
              setNameTouched(true);
            }}
          />
          {nameError ? (
            <div className="field-hint error">{nameError}</div>
          ) : (
            <div className="field-hint">
              {zh
                ? "1–63 位小写字母、数字或短横线，需以字母或数字开头和结尾"
                : "1–63 lowercase alphanumeric characters or '-', starting/ending with alphanumeric"}
            </div>
          )}
        </div>
      </div>

      <div className="ve-form-row">
        <div className="ve-form-label">
          {zh ? "工作空间" : "Workspace"}
          <span className="req-star">*</span>
        </div>
        <div className="ve-form-control">
          {workspaces.length > 0 ? (
            <select
              className="ve-input-md"
              value={targetWs}
              disabled={submitMutation.pending}
              onChange={(e) => setTargetWs(e.target.value)}
            >
              <option value="">{zh ? "请选择工作空间" : "Select workspace"}</option>
              {workspaces.map((w) => (
                <option key={w} value={w}>
                  {w}
                </option>
              ))}
              {targetWs && !workspaces.includes(targetWs) ? (
                <option value={targetWs}>{targetWs}</option>
              ) : null}
            </select>
          ) : (
            <input
              type="text"
              className="ve-input-md"
              value={targetWs}
              disabled={submitMutation.pending}
              placeholder="workspace-name"
              onChange={(e) => setTargetWs(e.target.value)}
            />
          )}
        </div>
      </div>

      <div className="ve-form-row">
        <div className="ve-form-label">{zh ? "展示名称 / 描述" : "Display Name"}</div>
        <div className="ve-form-control">
          <input
            type="text"
            className="ve-input-wide"
            value={displayName}
            disabled={submitMutation.pending}
            placeholder={
              kindId === "devboxes"
                ? zh
                  ? "选填，例如：Qwen3 强化学习在线调试环境"
                  : "Optional, e.g. Qwen3 RL Debug Environment"
                : kindId === "trainjobs"
                  ? zh
                    ? "选填，例如：Qwen3-32B SFT 分布式训练"
                    : "Optional, e.g. Qwen3-32B SFT Run"
                  : zh
                    ? "选填，例如：Qwen3-32B vLLM 在线推理"
                    : "Optional, e.g. Qwen3-32B vLLM Serving"
            }
            onChange={(e) => setDisplayName(e.target.value)}
          />
        </div>
      </div>

      {kindId === "trainjobs" ? (
        <div className="ve-form-row">
          <div className="ve-form-label">{zh ? "归属人" : "Owner"}</div>
          <div className="ve-form-control">
            <input
              type="text"
              className="ve-input-md"
              value={owner}
              disabled={submitMutation.pending}
              placeholder="user@org"
              onChange={(e) => setOwner(e.target.value)}
            />
          </div>
        </div>
      ) : null}
    </>
  );

  return (
    <div className="ve-create-page">
      <div className="ve-create-topbar">
        <div className="row" style={{ gap: 12 }}>
          <button type="button" className="ve-create-back" onClick={onCancel}>
            <span aria-hidden="true">‹</span>
            <span>{titleLabel}</span>
          </button>
          <span className="ve-endpoint-pill mono">
            POST {endpointPath}
            {targetCluster ? ` · cluster=${targetCluster}` : ""}
          </span>
          {loadingLookups ? (
            <span className="faint" style={{ fontSize: 12 }}>
              {zh ? "正在同步集群资源与库存…" : "Loading cluster inventory…"}
            </span>
          ) : null}
        </div>
      </div>

      {kindId === "inferservices" ? (
        <div className="ve-create-stepper">
          <div className="ve-step-item active">
            <span className="ve-step-circle">1</span>
            <span>{zh ? "服务与引擎配置" : "Service & Engine"}</span>
          </div>
          <span className="ve-step-line" />
          <div className="ve-step-item active">
            <span className="ve-step-circle">2</span>
            <span>{zh ? "算力部署与发布策略" : "Deployment & Rollout"}</span>
          </div>
        </div>
      ) : null}

      <div className="ve-create-scroll">
        <div className="ve-create-shell">
          {kindId === "devboxes" ? (
            <>
              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "基础信息" : "Basic Information"}</h3>
                {renderBasicInfoFields()}
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "环境与算力配置" : "Environment & Compute"}</h3>
                {renderImagePicker()}
                {renderInstanceTypeSelector()}
                <div className="ve-form-row">
                  <div className="ve-form-label">
                    {zh ? "系统盘容量" : "System Disk"}
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                      <input
                        type="number"
                        min={20}
                        max={4096}
                        style={{ width: 120 }}
                        value={systemDiskGiB}
                        disabled={submitMutation.pending}
                        onChange={(e) => setSystemDiskGiB(e.target.value)}
                      />
                      <span className="faint">GiB</span>
                      {["50", "100", "200", "500"].map((sz) => (
                        <button
                          key={sz}
                          type="button"
                          className={`ve-chip-btn ${systemDiskGiB === sz ? "active" : ""}`.trim()}
                          onClick={() => setSystemDiskGiB(sz)}
                        >
                          {sz} GiB
                        </button>
                      ))}
                    </div>
                    <div className="field-hint">
                      {zh
                        ? "持久化 overlay 系统盘，支持单向扩容，关机或跨池改配后已安装依赖与代码完整保留。"
                        : "Persistent overlay system disk; grows online and survives stop/start or resize."}
                    </div>
                  </div>
                </div>
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">
                  {zh ? "访问配置与闲置策略" : "Access & Idle Policy"}
                </h3>
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "SSH 接入" : "SSH Access"}</div>
                  <div className="ve-form-control stack" style={{ gap: 8 }}>
                    <label className="ve-check-label">
                      <input
                        type="checkbox"
                        checked={sshEnabled}
                        onChange={(e) => setSshEnabled(e.target.checked)}
                      />
                      <span>
                        {zh
                          ? "开启内置 SSH 直连（通过下方填入的实例公钥认证，支持热更新无需重启）"
                          : "Enable built-in SSH access (authenticates with per-DevBox public keys below; hot-reloads)"}
                      </span>
                    </label>
                    {sshEnabled ? (
                      <>
                        <textarea
                          className="mono"
                          rows={3}
                          value={sshKeysText}
                          disabled={submitMutation.pending}
                          spellCheck={false}
                          placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA… you@laptop"
                          onChange={(e) => setSshKeysText(e.target.value)}
                        />
                        <div className="field-hint">
                          {zh
                            ? "每行一个 OpenSSH 公钥（写入 spec.access.ssh.publicKeys）；默认自动填入「系统设置」中保存的个人公钥。"
                            : "One OpenSSH public key per line (written to spec.access.ssh.publicKeys); prefilled from your saved personal keys in Settings."}
                        </div>
                      </>
                    ) : null}
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "开放端口" : "Exposed Ports"}</div>
                  <div className="ve-form-control">
                    <div className="row" style={{ gap: 8, flexWrap: "wrap", marginBottom: 8 }}>
                      {DEVBOX_PORT_PRESETS.map((item) => {
                        const active = devboxPorts.some((r) => Number(r.port.trim()) === item.port);
                        return (
                          <button
                            key={item.name}
                            type="button"
                            className={`ve-chip-btn ${active ? "active" : ""}`.trim()}
                            onClick={() => toggleDevboxPort(item)}
                          >
                            {item.label}
                          </button>
                        );
                      })}
                      <button
                        type="button"
                        className="ve-chip-btn"
                        onClick={() =>
                          setDevboxPorts((prev) => [
                            ...prev,
                            {
                              id: `p-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
                              name: "",
                              port: "",
                              protocol: "HTTP",
                            },
                          ])
                        }
                      >
                        {zh ? "+ 添加端口" : "+ Add Port"}
                      </button>
                    </div>
                    {devboxPorts.map((row) => (
                      <div key={row.id} className="row" style={{ gap: 8, marginBottom: 6, flexWrap: "wrap" }}>
                        <input
                          type="text"
                          className="ve-input-sm mono"
                          style={{ width: 120 }}
                          value={row.name}
                          placeholder="web"
                          onChange={(e) =>
                            setDevboxPorts((prev) =>
                              prev.map((r) => (r.id === row.id ? { ...r, name: e.target.value } : r)),
                            )
                          }
                        />
                        <input
                          type="number"
                          className="ve-input-sm mono"
                          style={{ width: 96 }}
                          value={row.port}
                          min={1}
                          max={65535}
                          placeholder="8080"
                          onChange={(e) =>
                            setDevboxPorts((prev) =>
                              prev.map((r) => (r.id === row.id ? { ...r, port: e.target.value } : r)),
                            )
                          }
                        />
                        <select
                          className="ve-input-sm"
                          value={row.protocol}
                          onChange={(e) =>
                            setDevboxPorts((prev) =>
                              prev.map((r) =>
                                r.id === row.id ? { ...r, protocol: e.target.value as "HTTP" | "GRPC" } : r,
                              ),
                            )
                          }
                        >
                          <option value="HTTP">HTTP</option>
                          <option value="GRPC">GRPC</option>
                        </select>
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => setDevboxPorts((prev) => prev.filter((r) => r.id !== row.id))}
                        >
                          {zh ? "移除" : "Remove"}
                        </button>
                      </div>
                    ))}
                    <div className="field-hint">
                      {zh
                        ? "写入 spec.access.ports[]（命名、端口 1-65535 均唯一，ssh 为保留名）。"
                        : "Written to spec.access.ports[] (unique name & port; 'ssh' reserved)."}
                    </div>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "闲置自动关机" : "Idle Auto-Shutdown"}</div>
                  <div className="ve-form-control">
                    <select
                      className="ve-input-md"
                      value={idleShutdownMinutes}
                      onChange={(e) => setIdleShutdownMinutes(e.target.value)}
                    >
                      <option value="30">{zh ? "30 分钟无活跃自动关机" : "30 minutes idle"}</option>
                      <option value="60">{zh ? "60 分钟无活跃自动关机" : "60 minutes idle"}</option>
                      <option value="120">{zh ? "120 分钟无活跃自动关机" : "120 minutes idle"}</option>
                      <option value="240">{zh ? "240 分钟无活跃自动关机" : "240 minutes idle"}</option>
                      <option value="0">{zh ? "不自动关机" : "Never auto-shutdown"}</option>
                    </select>
                    <div className="field-hint">
                      {zh
                        ? "超时自动关机释放 GPU/CPU 算力与队列配额，系统盘与挂载卷数据完整保留。"
                        : "Releases compute quota on idle timeout while preserving disk and volume data."}
                    </div>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "最长连续运行（小时）" : "Max Runtime (Hours)"}</div>
                  <div className="ve-form-control">
                    <input
                      type="number"
                      className="ve-input-sm mono"
                      min={0}
                      value={maxRuntimeHours}
                      placeholder={zh ? "留空或 0 表示不限制" : "0 or empty = unlimited"}
                      onChange={(e) => setMaxRuntimeHours(e.target.value)}
                    />
                    <div className="field-hint">
                      {zh
                        ? "对应 spec.lifecycle.maxRuntimeHours，超过上限自动挂起。"
                        : "Written to spec.lifecycle.maxRuntimeHours; auto-suspends after continuous runtime."}
                    </div>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "停机系统盘保留天数" : "Retention After Stop (Days)"}</div>
                  <div className="ve-form-control">
                    <input
                      type="number"
                      className="ve-input-sm mono"
                      min={0}
                      value={retentionDaysAfterStop}
                      placeholder={zh ? "留空或 0 表示永久保留" : "0 or empty = retain forever"}
                      onChange={(e) => setRetentionDaysAfterStop(e.target.value)}
                    />
                    <div className="field-hint">
                      {zh
                        ? "对应 spec.systemDisk.retentionDaysAfterStop；到期后自动释放停机开发机及其系统盘。"
                        : "Written to spec.systemDisk.retentionDaysAfterStop; auto-deletes stopped box and system disk."}
                    </div>
                  </div>
                </div>
              </section>

              {renderVolumesSection()}

              <section className="ve-create-section">
                <div className="ve-create-section-head">
                  <h3 className="ve-create-section-title">{zh ? "高级选项" : "Advanced Options"}</h3>
                  <button
                    type="button"
                    className="ve-link-action"
                    onClick={() => setShowAdvanced((v) => !v)}
                  >
                    {showAdvanced ? (zh ? "收起" : "Hide") : zh ? "展开" : "Expand"}
                  </button>
                </div>
                {showAdvanced ? (
                  <>
                    {renderPoolAndQueueSelector()}
                    <div className="ve-form-row">
                      <div className="ve-form-label">{zh ? "系统盘 StorageClass" : "System Disk StorageClass"}</div>
                      <div className="ve-form-control">
                        <input
                          type="text"
                          className="ve-input-md mono"
                          value={systemDiskStorageClass}
                          disabled={submitMutation.pending}
                          placeholder={zh ? "可选，留空使用集群默认类" : "Optional; defaults to cluster config"}
                          onChange={(e) => setSystemDiskStorageClass(e.target.value)}
                        />
                        <div className="field-hint">
                          {zh
                            ? "对应 spec.systemDisk.storageClassName，创建后不可修改。"
                            : "Written to spec.systemDisk.storageClassName; immutable after creation."}
                        </div>
                      </div>
                    </div>
                    {renderEnvEditor()}
                    <div className="ve-form-row">
                      <div className="ve-form-label">{zh ? "调度优先级" : "Priority Class"}</div>
                      <div className="ve-form-control">
                        <input
                          type="text"
                          className="ve-input-md"
                          value={priority}
                          placeholder={zh ? "可选，例如 devbox-normal" : "Optional PriorityClassName"}
                          onChange={(e) => setPriority(e.target.value)}
                        />
                      </div>
                    </div>
                    <div className="ve-form-row">
                      <div className="ve-form-label">{zh ? "创建后暂不启动" : "Start Suspended"}</div>
                      <div className="ve-form-control">
                        <label className="ve-check-label">
                          <input
                            type="checkbox"
                            checked={suspend}
                            onChange={(e) => setSuspend(e.target.checked)}
                          />
                          <span>
                            {zh ? "仅创建开发机对象，稍后手动开机" : "Create in suspended state"}
                          </span>
                        </label>
                      </div>
                    </div>
                  </>
                ) : null}
              </section>
            </>
          ) : kindId === "trainjobs" ? (
            <div className="ve-anchor-layout">
              <nav className="ve-create-anchor-rail" aria-label="Sections">
                {[
                  ["sec-env", zh ? "环境配置" : "Environment"],
                  ["sec-res", zh ? "资源配置" : "Resources"],
                  ["sec-storage", zh ? "存储与 Checkpoint" : "Storage & Ckpt"],
                  ["sec-fault", zh ? "容错策略" : "Fault Tolerance"],
                  ["sec-basic", zh ? "基础信息" : "Basic Info"],
                ].map(([id, label]) => (
                  <button
                    key={id}
                    type="button"
                    className={`ve-anchor-item ${activeAnchor === id ? "active" : ""}`.trim()}
                    onClick={() => scrollToSection(id)}
                  >
                    {label}
                  </button>
                ))}
              </nav>

              <div className="ve-anchor-content">
                <section className="ve-create-section" id="sec-env">
                  <h3 className="ve-create-section-title">{zh ? "环境配置" : "Environment"}</h3>
                  {renderImagePicker()}
                  <div className="ve-form-row">
                    <div className="ve-form-label">
                      {zh ? "入口命令" : "Entrypoint Command"}
                      <span className="req-star">*</span>
                    </div>
                    <div className="ve-form-control">
                      <div className="ve-code-box">
                        <div className="ve-code-box-bar">
                          <span>Shell / Torchrun</span>
                          <div className="row" style={{ gap: 10 }}>
                            <button
                              type="button"
                              className="ve-link-action"
                              onClick={() =>
                                setCommandText(
                                  "torchrun --nnodes=$WORLD_SIZE --nproc_per_node=8 train.py --ckpt $KP_CHECKPOINT_PATH",
                                )
                              }
                            >
                              {zh ? "填入分布式 Torchrun 示例" : "Torchrun preset"}
                            </button>
                            <button
                              type="button"
                              className="ve-link-action"
                              onClick={() => setCommandText("python3 train.py --epochs 3")}
                            >
                              {zh ? "填入单机示例" : "Single-node preset"}
                            </button>
                          </div>
                        </div>
                        <textarea
                          className="mono"
                          rows={3}
                          value={commandText}
                          onChange={(e) => setCommandText(e.target.value)}
                        />
                      </div>
                    </div>
                  </div>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "附加参数 (args)" : "Extra Args"}</div>
                    <div className="ve-form-control">
                      <input
                        type="text"
                        className="ve-input-wide mono"
                        value={trainArgsText}
                        placeholder="--lr 2e-5 --batch-size 16"
                        onChange={(e) => setTrainArgsText(e.target.value)}
                      />
                    </div>
                  </div>
                  {renderEnvEditor()}
                </section>

                <section className="ve-create-section" id="sec-res">
                  <h3 className="ve-create-section-title">{zh ? "资源配置" : "Compute Resources"}</h3>
                  <div className="ve-form-row">
                    <div className="ve-form-label">
                      {zh ? "分布式框架" : "Framework"}
                      <span className="req-star">*</span>
                    </div>
                    <div className="ve-form-control">
                      <div className="ve-pill-group">
                        {(["Torchrun", "DDP", "Ray", "MPI"] as const).map((fw) => (
                          <button
                            key={fw}
                            type="button"
                            className={`ve-pill-btn ${framework === fw ? "active" : ""}`.trim()}
                            onClick={() => setFramework(fw)}
                          >
                            {fw}
                          </button>
                        ))}
                      </div>
                    </div>
                  </div>
                  {renderComputeSelector()}
                  <div className="ve-form-row">
                    <div className="ve-form-label">
                      {zh ? "实例节点数" : "Workers"}
                      <span className="req-star">*</span>
                    </div>
                    <div className="ve-form-control">
                      <div className="row" style={{ gap: 12, flexWrap: "wrap" }}>
                        <input
                          type="number"
                          min={1}
                          max={256}
                          style={{ width: 110 }}
                          value={workers}
                          onChange={(e) => setWorkers(e.target.value)}
                        />
                        <label className="ve-check-label">
                          <input
                            type="checkbox"
                            checked={rdma}
                            onChange={(e) => setRdma(e.target.checked)}
                          />
                          <span>{zh ? "启用 IB / RoCE RDMA 高速互联" : "Enable RDMA interconnect"}</span>
                        </label>
                      </div>
                    </div>
                  </div>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "抢占式算力 (Spot)" : "Preemptible (Spot)"}</div>
                    <div className="ve-form-control">
                      <label className="ve-check-label">
                        <input
                          type="checkbox"
                          checked={preemptible}
                          onChange={(e) => {
                            const next = e.target.checked;
                            setPreemptible(next);
                            if (next && maxRetries === "0") {
                              setMaxRetries("3");
                            }
                          }}
                        />
                        <span>
                          {zh
                            ? "以抢占式低优任务运行（复用共享弹性池或同 Cohort 闲置算力，按 Spot 计费；建议配合 Checkpoint 与自动重试）"
                            : "Run as preemptible Spot workload on elastic/borrowable pools (kp-spot-opportunistic priority, Spot billing)"}
                        </span>
                      </label>
                    </div>
                  </div>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "调度优先级" : "Priority"}</div>
                    <div className="ve-form-control">
                      <input
                        type="text"
                        className="ve-input-md"
                        value={priority}
                        placeholder={zh ? "可选，PriorityClassName" : "Optional PriorityClassName"}
                        onChange={(e) => setPriority(e.target.value)}
                      />
                    </div>
                  </div>
                </section>

                {renderVolumesSection()}

                <section className="ve-create-section">
                  <div className="ve-create-section-head">
                    <h3 className="ve-create-section-title">
                      {zh ? "Checkpoint 自动持久化" : "Checkpoint Persistence"}
                    </h3>
                    <label className="ve-check-label">
                      <input
                        type="checkbox"
                        checked={ckptEnabled}
                        onChange={(e) => setCkptEnabled(e.target.checked)}
                      />
                      <span>{zh ? "开启" : "Enable"}</span>
                    </label>
                  </div>
                  {ckptEnabled ? (
                    <>
                      <div className="ve-form-row">
                        <div className="ve-form-label">{zh ? "目标共享卷" : "Shared Volume"}</div>
                        <div className="ve-form-control">
                          {(storageCatalog.sharedvolumes?.length ?? 0) > 0 ? (
                            <select
                              className="ve-input-md"
                              value={ckptVolume}
                              onChange={(e) => setCkptVolume(e.target.value)}
                            >
                              <option value="">{zh ? "请选择共享存储卷" : "Select SharedVolume"}</option>
                              {(storageCatalog.sharedvolumes ?? []).map((v) => (
                                <option key={v} value={v}>
                                  {v}
                                </option>
                              ))}
                            </select>
                          ) : (
                            <input
                              type="text"
                              className="ve-input-md"
                              value={ckptVolume}
                              placeholder="shared-checkpoints"
                              onChange={(e) => setCkptVolume(e.target.value)}
                            />
                          )}
                        </div>
                      </div>
                      <div className="ve-form-row">
                        <div className="ve-form-label">{zh ? "保存路径 / 周期" : "Path / Cadence"}</div>
                        <div className="ve-form-control row" style={{ gap: 8, flexWrap: "wrap" }}>
                          <input
                            type="text"
                            className="mono"
                            style={{ width: 260 }}
                            value={ckptPath}
                            placeholder={
                              zh
                                ? "留空：/mnt/shared/checkpoints/<作业名>"
                                : "Empty: /mnt/shared/checkpoints/<job name>"
                            }
                            onChange={(e) => setCkptPath(e.target.value)}
                          />
                          <input
                            type="number"
                            style={{ width: 110 }}
                            value={ckptInterval}
                            title={zh ? "保存间隔(秒)" : "Interval (s)"}
                            onChange={(e) => setCkptInterval(e.target.value)}
                          />
                          <span className="faint">{zh ? "秒" : "s"}</span>
                        </div>
                      </div>
                    </>
                  ) : null}
                </section>

                <section className="ve-create-section" id="sec-fault">
                  <h3 className="ve-create-section-title">{zh ? "容错策略" : "Fault Tolerance"}</h3>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "最大重试次数" : "Max Retries"}</div>
                    <div className="ve-form-control">
                      <div className="row" style={{ gap: 10 }}>
                        <input
                          type="number"
                          min={0}
                          max={20}
                          style={{ width: 100 }}
                          value={maxRetries}
                          onChange={(e) => setMaxRetries(e.target.value)}
                        />
                        <span className="field-hint" style={{ margin: 0 }}>
                          {zh
                            ? "发生节点故障时自动反亲和避让疑似坏机并全组重启续训（0 表示不重试）"
                            : "Automatically anti-affines suspected bad nodes on gang restart (0 = disabled)"}
                        </span>
                      </div>
                    </div>
                  </div>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "最大运行时长 (秒)" : "Max Runtime (s)"}</div>
                    <div className="ve-form-control">
                      <input
                        type="number"
                        min={0}
                        style={{ width: 160 }}
                        value={maxRuntimeSeconds}
                        placeholder={zh ? "0 = 不限制" : "0 = unlimited"}
                        onChange={(e) => setMaxRuntimeSeconds(e.target.value)}
                      />
                    </div>
                  </div>
                </section>

                <section className="ve-create-section" id="sec-basic">
                  <h3 className="ve-create-section-title">{zh ? "基础信息" : "Basic Information"}</h3>
                  {renderBasicInfoFields()}
                </section>
              </div>
            </div>
          ) : (
            <>
              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "服务基本信息与模型" : "Service & Model"}</h3>
                {renderBasicInfoFields()}
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "挂载模型" : "Model"}</div>
                  <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                    {models.length > 0 ? (
                      <select
                        className="ve-input-md"
                        value={model}
                        onChange={(e) => {
                          setModel(e.target.value);
                          setModelVersion("");
                        }}
                      >
                        <option value="">{zh ? "不挂载模型目录" : "None"}</option>
                        {models.map((m) => (
                          <option key={m} value={m}>
                            {m}
                          </option>
                        ))}
                      </select>
                    ) : (
                      <input
                        type="text"
                        className="ve-input-md"
                        value={model}
                        placeholder={zh ? "可选，模型名称" : "Optional model name"}
                        onChange={(e) => setModel(e.target.value)}
                      />
                    )}
                    {filteredModelVersions.length > 0 ? (
                      <select
                        style={{ width: 200 }}
                        value={modelVersion}
                        onChange={(e) => setModelVersion(e.target.value)}
                      >
                        <option value="">{zh ? "默认版本" : "Default version"}</option>
                        {filteredModelVersions.map((mv) => (
                          <option key={mv.name} value={mv.name}>
                            {mv.name}
                          </option>
                        ))}
                      </select>
                    ) : (
                      <input
                        type="text"
                        style={{ width: 180 }}
                        value={modelVersion}
                        placeholder={zh ? "模型版本（可选）" : "Model version"}
                        onChange={(e) => setModelVersion(e.target.value)}
                      />
                    )}
                  </div>
                </div>
                {renderImagePicker()}
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">
                  {zh ? "推理引擎启动参数与端口" : "Engine Args & Port"}
                </h3>
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "启动参数 (args)" : "Server Args"}</div>
                  <div className="ve-form-control">
                    <input
                      type="text"
                      className="ve-input-wide mono"
                      value={inferArgsText}
                      placeholder="--model /mnt/models --port 8000 --max-model-len 8192"
                      onChange={(e) => setInferArgsText(e.target.value)}
                    />
                    <div className="row" style={{ gap: 8, marginTop: 8, flexWrap: "wrap" }}>
                      <span className="field-hint" style={{ margin: 0 }}>
                        {zh ? "快捷填入常用推理引擎：" : "Quick presets:"}
                      </span>
                      {(Object.keys(INFER_PRESETS) as Array<keyof typeof INFER_PRESETS>).map((k) => (
                        <button
                          key={k}
                          type="button"
                          className="ve-chip-btn"
                          onClick={() => applyInferPreset(k)}
                        >
                          {INFER_PRESETS[k].label}
                        </button>
                      ))}
                    </div>
                  </div>
                </div>
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "服务端口 / 健康检查" : "Port & Health Path"}</div>
                  <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                    <input
                      type="number"
                      style={{ width: 110 }}
                      value={port}
                      onChange={(e) => setPort(e.target.value)}
                    />
                    <input
                      type="text"
                      className="mono"
                      style={{ width: 220 }}
                      value={servePath}
                      placeholder="/health"
                      onChange={(e) => setServePath(e.target.value)}
                    />
                  </div>
                </div>
                {renderEnvEditor()}
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "部署与发布配置" : "Deployment & Rollout"}</h3>
                {renderComputeSelector()}
                <div className="ve-form-row">
                  <div className="ve-form-label">
                    {zh ? "实例副本数" : "Replicas"}
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    <input
                      type="number"
                      min={0}
                      max={64}
                      style={{ width: 110 }}
                      value={replicas}
                      onChange={(e) => setReplicas(e.target.value)}
                    />
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "多机分布式推理" : "Distributed Serving"}</div>
                  <div className="ve-form-control stack" style={{ gap: 8 }}>
                    <label className="ve-check-label">
                      <input
                        type="checkbox"
                        checked={distEnabled}
                        onChange={(e) => setDistEnabled(e.target.checked)}
                      />
                      <span>
                        {zh
                          ? "开启跨机并行显存分片（LeaderWorkerSet）"
                          : "Enable multi-node tensor/pipeline parallelism (LeaderWorkerSet)"}
                      </span>
                    </label>
                    {distEnabled ? (
                      <div className="row" style={{ gap: 10, flexWrap: "wrap" }}>
                        <select
                          value={distParallelism}
                          onChange={(e) =>
                            setDistParallelism(
                              e.target.value as "tensor" | "pipeline" | "expert" | "data",
                            )
                          }
                        >
                          <option value="tensor">tensor</option>
                          <option value="pipeline">pipeline</option>
                          <option value="expert">expert</option>
                          <option value="data">data</option>
                        </select>
                        <input
                          type="number"
                          min={1}
                          style={{ width: 90 }}
                          value={distWorkers}
                          title="Workers per replica"
                          onChange={(e) => setDistWorkers(e.target.value)}
                        />
                        <span className="faint">workers</span>
                        <input
                          type="number"
                          min={1}
                          style={{ width: 90 }}
                          value={distTpSize}
                          title="Tensor parallel size"
                          onChange={(e) => setDistTpSize(e.target.value)}
                        />
                        <span className="faint">TP</span>
                        <label className="ve-check-label">
                          <input
                            type="checkbox"
                            checked={distRdma}
                            onChange={(e) => setDistRdma(e.target.checked)}
                          />
                          <span>RDMA</span>
                        </label>
                      </div>
                    ) : null}
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "发布策略" : "Rollout Strategy"}</div>
                  <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                    <select
                      style={{ width: 180 }}
                      value={rolloutStrategy}
                      onChange={(e) =>
                        setRolloutStrategy(
                          e.target.value as "RollingUpdate" | "Canary" | "ManualBatch",
                        )
                      }
                    >
                      <option value="RollingUpdate">{zh ? "滚动更新 (RollingUpdate)" : "RollingUpdate"}</option>
                      <option value="Canary">{zh ? "金丝雀灰度 (Canary)" : "Canary"}</option>
                      <option value="ManualBatch">{zh ? "手动分批 (ManualBatch)" : "ManualBatch"}</option>
                    </select>
                    <span className="faint">{zh ? "摘流(秒):" : "Drain(s):"}</span>
                    <input
                      type="number"
                      min={0}
                      max={300}
                      style={{ width: 80 }}
                      value={drainSeconds}
                      onChange={(e) => setDrainSeconds(e.target.value)}
                    />
                    {rolloutStrategy === "Canary" ? (
                      <>
                        <span className="faint">{zh ? "灰度流量%:" : "Canary %:"}</span>
                        <input
                          type="number"
                          min={1}
                          max={100}
                          style={{ width: 80 }}
                          value={canaryTrafficPercent}
                          onChange={(e) => setCanaryTrafficPercent(e.target.value)}
                        />
                      </>
                    ) : null}
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "弹性扩缩容" : "Autoscaling"}</div>
                  <div className="ve-form-control stack" style={{ gap: 8 }}>
                    <label className="ve-check-label">
                      <input
                        type="checkbox"
                        checked={autoscaleEnabled}
                        onChange={(e) => setAutoscaleEnabled(e.target.checked)}
                      />
                      <span>{zh ? "启用按负载自动扩缩副本数" : "Enable load-based autoscaling"}</span>
                    </label>
                    {autoscaleEnabled ? (
                      <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                        <input
                          type="number"
                          min={0}
                          style={{ width: 80 }}
                          value={minReplicas}
                          title="Min replicas"
                          onChange={(e) => setMinReplicas(e.target.value)}
                        />
                        <span className="faint">~</span>
                        <input
                          type="number"
                          min={1}
                          style={{ width: 80 }}
                          value={maxReplicas}
                          title="Max replicas"
                          onChange={(e) => setMaxReplicas(e.target.value)}
                        />
                        <select
                          value={autoscaleMetric}
                          onChange={(e) =>
                            setAutoscaleMetric(
                              e.target.value as "queue-depth" | "qps" | "gpu-cache" | "custom",
                            )
                          }
                        >
                          <option value="queue-depth">queue-depth</option>
                          <option value="qps">qps</option>
                          <option value="gpu-cache">gpu-cache</option>
                          <option value="custom">custom</option>
                        </select>
                        <input
                          type="text"
                          style={{ width: 90 }}
                          value={autoscaleTarget}
                          placeholder="target"
                          onChange={(e) => setAutoscaleTarget(e.target.value)}
                        />
                      </div>
                    ) : null}
                  </div>
                </div>
              </section>

              {renderVolumesSection()}
            </>
          )}

          {formError ? (
            <div className="field-hint error" role="alert" style={{ marginTop: 8 }}>
              {formError}
            </div>
          ) : null}
          {submitMutation.error ? (
            <Notice
              kind="error"
              message={zh ? `创建 ${def.kind} 失败` : `Could not create ${def.kind}.`}
              hint={errorLine(submitMutation.error)}
            />
          ) : null}
        </div>
      </div>

      <footer className="ve-create-footer">
        <div className="ve-create-summary">
          {summaryItems.map((it) => (
            <span key={it.label} className="ve-summary-chip">
              <span className="faint">{it.label}:</span> <strong>{it.value}</strong>
            </span>
          ))}
        </div>
        <div className="row" style={{ gap: 10 }}>
          <button type="button" className="btn" disabled={submitMutation.pending} onClick={onCancel}>
            {zh ? "取消" : "Cancel"}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={submitMutation.pending}
            onClick={handleSubmit}
          >
            {submitMutation.pending ? (zh ? "正在提交…" : "Submitting…") : submitLabel}
          </button>
        </div>
      </footer>
    </div>
  );
}
