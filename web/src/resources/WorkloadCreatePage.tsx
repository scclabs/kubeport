import { useEffect, useMemo, useState } from "react";
import { ChevronLeftIcon } from "lucide-react";
import {
  createKind,
  getInventory,
  getKind,
  listFleetResourcePools,
  listFull,
  listPublicImages,
  listStorageClasses,
  v1CollectionPath,
  type FlavorAvailability,
  type InstanceTypeAvailability,
  type ProjectedObject,
  type StorageClassView,
} from "../api";
import { isClusterFeatureEnabled } from "../rbac";
import { Page, PageFooterBar, PageHeader } from "@/components/console/page";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { NativeSelect } from "@/components/ui/native-select";
import { useI18n } from "../i18n";
import {
  addSshKey,
  storedSshKeys,
  TRAIN_SCRIPT_PRESETS,
  type WorkloadCloneDraft,
} from "../mlPrefs";
import { notify } from "../toast";
import { Notice } from "../ui";
import { errorLine, useMutation } from "../useMutation";
import type { Fleet } from "../viewprops";
import {
  getPath,
  metaOf,
  parseArgv,
  poolMetrics,
  validateName,
  type ResourceDef,
} from "./definitions";
import {
  BUILTIN_PRESET_IMAGES,
  INFER_PRESETS,
  WorkloadEnvEditor,
  WorkloadImagePicker,
  WorkloadInstanceTypeSelector,
  WorkloadPoolAndQueueSelector,
  WorkloadVolumesSection,
  type CustomImageItem,
  type EnvRow,
  type FlavorItem,
  type ImageSourceMode,
  type PoolItem,
  type PresetImageItem,
  type VolumeRow,
  type WorkloadKindId,
} from "./WorkloadFormParts";
import { buildDevBoxPayload, QUEUE_LABEL } from "./devboxPayload";

export type { WorkloadKindId };

export function isFullPageWorkload(id: string): id is WorkloadKindId {
  return id === "devboxes" || id === "traintasks" || id === "inferenceservices";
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

export function WorkloadCreatePage({
  def,
  workspace,
  fleet,
  cloneFrom,
  onCancel,
  onCreated,
}: {
  def: ResourceDef;
  workspace: string;
  fleet: Fleet;
  cloneFrom?: WorkloadCloneDraft;
  onCancel: () => void;
  onCreated: (created?: ProjectedObject & Record<string, unknown>, targetCluster?: string) => void;
}) {
  const { tRes, locale } = useI18n();
  const zh = locale === "zh";
  const kindId = def.id as WorkloadKindId;
  const resTitle = tRes(def.id, def.kind);
  const workspaces = fleet.workspaces;

  const [formError, setFormError] = useState("");
  const [activeAnchor, setActiveAnchor] = useState("sec-env");

  const [name, setName] = useState(() => cloneFrom?.name ?? "");
  const [nameTouched, setNameTouched] = useState(() => Boolean(cloneFrom?.name));
  const [targetWs, setTargetWs] = useState(() => cloneFrom?.workspace || workspace || workspaces[0] || "");
  const [displayName, setDisplayName] = useState(() => cloneFrom?.displayName ?? "");

  const [imageMode, setImageMode] = useState<ImageSourceMode>(() => (cloneFrom?.image ? "url" : "preset"));
  const [image, setImage] = useState(() => cloneFrom?.image ?? BUILTIN_PRESET_IMAGES[kindId]?.[0]?.image ?? "");

  const [resourcePool, setResourcePool] = useState("");
  const [queue, setQueue] = useState(() => cloneFrom?.queue ?? "");
  const [instanceType, setInstanceType] = useState(() => cloneFrom?.instanceType ?? "");

  const [volumes, setVolumes] = useState<VolumeRow[]>(() => cloneFrom?.volumes ?? []);
  const [envRows, setEnvRows] = useState<EnvRow[]>(() => cloneFrom?.envRows ?? []);
  const [showAdvanced, setShowAdvanced] = useState(() =>
    Boolean(cloneFrom?.dockerEnabled || cloneFrom?.autoWake || cloneFrom?.suspend || cloneFrom?.queue),
  );

  // DevBox specific
  const [devboxTemplate, setDevboxTemplate] = useState(() => cloneFrom?.devboxTemplate ?? "");
  const [systemDiskGiB, setSystemDiskGiB] = useState(() => cloneFrom?.systemDiskGiB ?? "100");
  const [rootDiskStorageClass, setRootDiskStorageClass] = useState(() => cloneFrom?.rootDiskStorageClass ?? "");
  const [idleShutdownMinutes, setIdleShutdownMinutes] = useState(() => cloneFrom?.idleShutdownMinutes ?? "60");
  const [dockerEnabled, setDockerEnabled] = useState(() => cloneFrom?.dockerEnabled ?? false);
  const [dockerDataDiskGiB, setDockerDataDiskGiB] = useState(() => cloneFrom?.dockerDataDiskGiB ?? "100");
  const [autoWake, setAutoWake] = useState(() => cloneFrom?.autoWake ?? false);
  const savedVaultKeys = storedSshKeys();
  const [sshPublicKeysText, setSshPublicKeysText] = useState(
    () => cloneFrom?.sshPublicKeysText ?? savedVaultKeys.join("\n"),
  );
  const [extraPortsText, setExtraPortsText] = useState(() => cloneFrom?.extraPortsText ?? "8888");
  const [suspend, setSuspend] = useState(() => cloneFrom?.suspend ?? false);
  const [devboxCommandText, setDevboxCommandText] = useState(() => cloneFrom?.devboxCommandText ?? "");

  // TrainTask specific (`training.scclabs.dev/v1alpha1`)
  const [workers, setWorkers] = useState(() => cloneFrom?.workers ?? "1");
  const [trainFramework, setTrainFramework] = useState<"PyTorch" | "Ray" | "MPI" | "Plain">(
    () => cloneFrom?.trainFramework ?? "PyTorch",
  );
  const [capacityType, setCapacityType] = useState<"Guaranteed" | "Spot">(
    () => cloneFrom?.capacityType ?? "Guaranteed",
  );
  const [commandText, setCommandText] = useState(
    () =>
      cloneFrom?.commandText ??
      "torchrun --nnodes=$NNODES --node_rank=$NODE_RANK --master_addr=$MASTER_ADDR --master_port=$MASTER_PORT train.py",
  );
  const [workingDir, setWorkingDir] = useState(() => cloneFrom?.workingDir ?? "");
  const [rdmaMode, setRdmaMode] = useState<"auto" | "true" | "false">(() => cloneFrom?.rdmaMode ?? "auto");
  const [autoRestart, setAutoRestart] = useState(() => cloneFrom?.autoRestart ?? true);
  const [maxRestarts, setMaxRestarts] = useState(() => cloneFrom?.maxRestarts ?? "10");
  const [maxRuntimeSeconds, setMaxRuntimeSeconds] = useState(() => cloneFrom?.maxRuntimeSeconds ?? "");
  const [checkpointDir, setCheckpointDir] = useState(() => cloneFrom?.checkpointDir ?? "");

  // InferenceService specific (`infer.scclabs.dev/v1alpha1`)
  const [engineType, setEngineType] = useState<"vllm" | "sglang" | "triton">(
    () => cloneFrom?.engineType ?? "vllm",
  );
  const [poolMode, setPoolMode] = useState<
    "DedicatedTenant" | "PublicMaaS" | "SharedMultiLoRA" | "RLRollout"
  >(() => cloneFrom?.poolMode ?? "DedicatedTenant");
  const [billingMode, setBillingMode] = useState<"OnDemand" | "Spot">(
    () => cloneFrom?.billingMode ?? "OnDemand",
  );
  const [modelSource, setModelSource] = useState<"none" | "modeldock" | "pvc" | "uri">(
    () => cloneFrom?.modelSource ?? "none",
  );
  const [modelRefName, setModelRefName] = useState(() => cloneFrom?.modelRefName ?? "");
  const [modelSubPath, setModelSubPath] = useState(() => cloneFrom?.modelSubPath ?? "");
  const [modelMountPath, setModelMountPath] = useState(() => cloneFrom?.modelMountPath ?? "/models");
  const [replicas, setReplicas] = useState(() => cloneFrom?.replicas ?? "1");
  const [prefillReplicas, setPrefillReplicas] = useState(() => cloneFrom?.prefillReplicas ?? "1");
  const [decodeReplicas, setDecodeReplicas] = useState(() => cloneFrom?.decodeReplicas ?? "1");
  const [inferArgsText, setInferArgsText] = useState(() => cloneFrom?.inferArgsText ?? "");
  const [maxModelLen, setMaxModelLen] = useState(() => cloneFrom?.maxModelLen ?? "");
  const [topologyMode, setTopologyMode] = useState<"Auto" | "SingleNode" | "MultiNode" | "Disaggregated">(
    () => cloneFrom?.topologyMode ?? "Auto",
  );
  const [tpSize, setTpSize] = useState(() => cloneFrom?.tpSize ?? "1");
  const [ppSize, setPpSize] = useState(() => cloneFrom?.ppSize ?? "1");
  const [rolloutStrategy, setRolloutStrategy] = useState<
    "RollingUpdate" | "Canary" | "ManualBatch"
  >(() => cloneFrom?.rolloutStrategy ?? "RollingUpdate");
  const [canaryWeight, setCanaryWeight] = useState(() => cloneFrom?.canaryWeight ?? "20");
  const [autoscaleEnabled, setAutoscaleEnabled] = useState(() => cloneFrom?.autoscalingEnabled ?? false);
  const [minReplicas, setMinReplicas] = useState(() => cloneFrom?.minReplicas ?? "1");
  const [maxReplicas, setMaxReplicas] = useState(() => cloneFrom?.maxReplicas ?? "4");
  const [queueDepthThreshold, setQueueDepthThreshold] = useState("10");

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
  const [presetImages, setPresetImages] = useState<PresetImageItem[]>(() => BUILTIN_PRESET_IMAGES[kindId] ?? []);
  const [customImages, setCustomImages] = useState<CustomImageItem[]>([]);
  const [clusterModels, setClusterModels] = useState<string[]>([]);
  const [devboxTemplates, setDevboxTemplates] = useState<string[]>([]);
  const [storageClasses, setStorageClasses] = useState<StorageClassView[]>([]);
  const [storageCatalog, setStorageCatalog] = useState<Record<string, string[]>>({});
  const [loadingLookups, setLoadingLookups] = useState(true);

  const isAdmin = fleet.capabilities.isPlatformAdmin;
  const clusterCaps = fleet.clusterCapabilities;
  const imagesEnabled = isClusterFeatureEnabled("images", clusterCaps);
  const imageBuildsEnabled = isClusterFeatureEnabled("imageBuilds", clusterCaps);
  const modelsEnabled = isClusterFeatureEnabled("models", clusterCaps);

  useEffect(() => {
    if (!imagesEnabled) {
      setPresetImages(BUILTIN_PRESET_IMAGES[kindId] ?? []);
      return;
    }
    let live = true;
    listPublicImages()
      .then((res) => {
        if (!live) return;
        const catalogPresets: PresetImageItem[] = (res.items ?? []).map((img) => ({
          name: `public-${img.repository}-${img.tag || img.digest.slice(0, 12)}`,
          displayName: img.displayName || `${img.repository}${img.tag ? `:${img.tag}` : ""}`,
          image: img.taggedRef || img.imageRef,
          category: img.category || img.framework || "Catalog",
          recommended: true,
        }));
        const builtin = BUILTIN_PRESET_IMAGES[kindId] ?? [];
        const seen = new Set(catalogPresets.map((p) => p.image));
        const merged = [...catalogPresets, ...builtin.filter((b) => !seen.has(b.image))];
        if (merged.length > 0) {
          setPresetImages(merged);
        }
      })
      .catch(() => {
        if (live) setPresetImages(BUILTIN_PRESET_IMAGES[kindId] ?? []);
      });
    return () => {
      live = false;
    };
  }, [imagesEnabled, kindId]);

  useEffect(() => {
    if (!isAdmin) {
      setRawFleetPools([]);
      return;
    }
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
  }, [isAdmin, kindId, scope, defaultCluster]);

  const pools: PoolItem[] = useMemo(() => {
    return rawFleetPools
      .filter((entry) => {
        const m = metaOf(entry.object);
        if (
          entry.cluster === targetCluster &&
          wsAllowedPools.length > 0 &&
          !wsAllowedPools.includes(m.name)
        ) {
          return false;
        }
        return true;
      })
      .map((entry) => {
        const p = entry.object;
        const m = metaOf(p);
        const pm = poolMetrics(p);
        const gpuModel = asString(getPath(p, "spec.gpuModel"));
        const hasRDMA = Boolean(getPath(p, "spec.rdma"));
        const poolTag = [gpuModel || (zh ? "CPU 池" : "CPU"), hasRDMA ? "RDMA" : ""]
          .filter(Boolean)
          .join(" · ");
        return {
          name: m.name,
          displayName: asString(getPath(p, "spec.displayName")) || m.name,
          poolType: poolTag,
          freeGPU: pm.freeGPU,
          totalGPU: pm.totalGPU,
          allowedFlavors: [],
          cluster: entry.cluster || undefined,
          region: entry.region || undefined,
          clusterDisplayName: entry.clusterDisplayName || undefined,
        };
      });
  }, [rawFleetPools, targetCluster, wsAllowedPools, zh]);

  useEffect(() => {
    if (!targetCluster && (defaultCluster || pools[0]?.cluster)) {
      setTargetCluster(defaultCluster || pools[0]?.cluster || "");
    }
    if (
      resourcePool &&
      pools.length > 0 &&
      !pools.some(
        (p) =>
          p.name === resourcePool &&
          (!targetCluster || !p.cluster || p.cluster === targetCluster),
      )
    ) {
      setResourcePool("");
    }
  }, [pools, resourcePool, targetCluster, defaultCluster]);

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
    const cl = targetCluster.trim() || undefined;
    const safe = <T,>(p: Promise<T>, fallback: T): Promise<T> => p.catch(() => fallback);

    const cachedWsSummary =
      fleet.workspaceSummary &&
      scope &&
      (asString(fleet.workspaceSummary.name) === scope ||
        asString(getPath(fleet.workspaceSummary, "status.namespace")) === scope)
        ? fleet.workspaceSummary
        : null;

    Promise.all([
      cachedWsSummary
        ? Promise.resolve(cachedWsSummary)
        : scope && isAdmin
          ? safe(getKind("workspaces", scope, undefined, cl), null)
          : Promise.resolve(null),
      isAdmin ? safe(listFull("instancetypes", undefined, undefined, cl), []) : Promise.resolve([]),
      scope ? safe(listFull("persistentvolumeclaims", scope, undefined, cl), []) : Promise.resolve([]),
      scope && imageBuildsEnabled ? safe(listFull("imagebuilds", scope, undefined, cl), []) : Promise.resolve([]),
      kindId !== "devboxes" && modelsEnabled && isAdmin
        ? safe(listFull("clustermodels", undefined, undefined, cl), [])
        : Promise.resolve([]),
      kindId !== "devboxes" && modelsEnabled && scope
        ? safe(listFull("models", scope, undefined, cl), [])
        : Promise.resolve([]),
      kindId === "devboxes" && isAdmin
        ? safe(listFull("devboxtemplates", undefined, undefined, cl), [])
        : Promise.resolve([]),
      kindId === "devboxes" ? safe(listStorageClasses(scope), []) : Promise.resolve([]),
    ]).then(([wsObj, rawFlavors, rawPVCs, rawBuilds, rawClusterModels, rawNsModels, rawTemplates, scs]) => {
      if (!live) return;

      setWsAllowedPools(wsObj ? asStringArray(getPath(wsObj, "spec.resourcePools")) : []);
      const statusQueueNames = Array.isArray(getPath(wsObj, "status.queues"))
        ? (getPath(wsObj, "status.queues") as Array<Record<string, unknown>>)
            .map((q) => asString(q?.name))
            .filter(Boolean)
        : [];
      const rawQueueNames = Array.from(
        new Set(statusQueueNames.length > 0 ? statusQueueNames : ["ondemand", "spot"]),
      );

      const parsedFlavors: FlavorItem[] = rawFlavors.map((f) => {
        const m = metaOf(f);
        const rdmaObj = getPath(f, "spec.rdma");
        return {
          name: m.name,
          displayName: asString(getPath(f, "spec.displayName")) || m.name,
          gpuCount: asNumber(getPath(f, "spec.gpu"), 0),
          gpuType: asString(getPath(f, "spec.gpuModel")),
          cpu: asString(getPath(f, "spec.cpu")),
          memoryGiB: asString(getPath(f, "spec.memory")),
          rdma: Boolean(rdmaObj && (rdmaObj === true || typeof rdmaObj === "object")),
          pools: [],
        };
      });

      const builtImages: CustomImageItem[] = [];
      for (const b of rawBuilds) {
        const bm = metaOf(b);
        const imgs = asStringArray(getPath(b, "status.images"));
        for (const ref of imgs) {
          builtImages.push({
            name: `${bm.name}-${ref}`,
            ref,
            label: `${bm.name} (${ref})`,
          });
        }
      }

      const pvcNames = rawPVCs.map((x) => metaOf(x).name).filter(Boolean);
      const modelNames = Array.from(
        new Set([
          ...rawClusterModels.map((x) => metaOf(x).name),
          ...rawNsModels.map((x) => metaOf(x).name),
        ].filter(Boolean)),
      );
      const templateNames = rawTemplates.map((x) => metaOf(x).name).filter(Boolean);

      const nextQueues = rawQueueNames.filter((q) => Boolean(q) && (kindId !== "devboxes" || q !== "spot"));
      setFlavors(parsedFlavors);
      setQueues(nextQueues);
      setQueue((prev) => (prev && nextQueues.includes(prev) ? prev : ""));
      setCustomImages(builtImages);
      setClusterModels(modelNames);
      setDevboxTemplates(templateNames);
      setStorageClasses(scs);
      setStorageCatalog({
        persistentvolumeclaims: pvcNames,
        clustermodels: modelNames,
      });
      setLoadingLookups(false);
    });

    return () => {
      live = false;
    };
  }, [kindId, scope, targetCluster, isAdmin, imageBuildsEnabled, modelsEnabled, fleet.workspaceSummary]);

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

  const effectiveFlavors = useMemo<FlavorItem[]>(() => {
    const poolsByFlavor = new Map<string, string[]>();
    for (const it of instanceInventory) {
      if (it.resourcePools && it.resourcePools.length > 0) {
        poolsByFlavor.set(it.flavor, it.resourcePools);
      }
    }
    if (flavors.length > 0) {
      return flavors.map((f) => ({
        ...f,
        pools: poolsByFlavor.get(f.name) ?? f.pools,
      }));
    }
    return instanceInventory.map((it) => ({
      name: it.flavor,
      displayName: it.displayName || it.flavor,
      gpuCount: it.gpus ?? 0,
      gpuType: it.gpuType ?? "",
      cpu: it.cpu ?? "",
      memoryGiB: it.memory ?? "",
      rdma: Boolean(it.rdma),
      pools: it.resourcePools ?? [],
    }));
  }, [flavors, instanceInventory]);

  const visibleFlavors = useMemo(() => {
    if (!resourcePool) return effectiveFlavors;
    const activePool = pools.find((p) => p.name === resourcePool);
    const filtered = effectiveFlavors.filter((f) => {
      if (
        activePool &&
        activePool.allowedFlavors.length > 0 &&
        !activePool.allowedFlavors.includes(f.name)
      ) {
        return false;
      }
      if (f.pools.length > 0 && !f.pools.includes(resourcePool)) {
        return false;
      }
      return true;
    });
    return filtered.length > 0 ? filtered : effectiveFlavors;
  }, [effectiveFlavors, pools, resourcePool]);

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

  const endpointPath = v1CollectionPath(def.id, targetWs.trim() || "{workspace}");
  const nameError = nameTouched ? validateName(name, locale) : undefined;

  const buildPayload = (): { payload?: Record<string, unknown>; error?: string } => {
    const trimmedName = name.trim();
    const nErr = validateName(trimmedName, locale);
    if (nErr) return { error: nErr };
    const ws = targetWs.trim();
    if (!ws) return { error: zh ? "请选择工作空间。" : "Select a workspace." };
    if (!image.trim() && !(kindId === "devboxes" && devboxTemplate.trim())) {
      return {
        error:
          kindId === "devboxes"
            ? zh
              ? "请选择或输入容器镜像（或选择 DevBox 模板）。"
              : "Select or enter a container image (or select a DevBoxTemplate)."
            : zh
              ? "请选择或输入容器镜像。"
              : "Select or enter a container image.",
      };
    }
    if (!instanceType.trim()) {
      return { error: zh ? "请选择计算规格 (InstanceType)。" : "Select an instance type." };
    }
    if (instanceAvailabilityMap.get(instanceType.trim())?.state === "exceeds_quota") {
      return {
        error: zh
          ? "所选计算规格超出当前工作空间配额上限，请更换较小规格。"
          : "Selected instance type exceeds workspace quota ceiling.",
      };
    }

    if (kindId === "devboxes") {
      const extraPorts = extraPortsText
        .split(",")
        .map((s) => Number(s.trim()))
        .filter((n) => Number.isInteger(n) && n > 0 && n <= 65535);
      const devbox = buildDevBoxPayload({
        zh,
        displayName,
        templateName: devboxTemplate,
        image,
        instanceType,
        queue,
        systemDiskGiB,
        rootDiskStorageClassName: rootDiskStorageClass,
        idleShutdownMinutes,
        dockerEnabled,
        dockerDataDiskGiB: dockerEnabled ? dockerDataDiskGiB : undefined,
        autoWake,
        sshPublicKeys: sshPublicKeysText,
        extraPorts,
        suspend,
        env: envRows.map((row) => ({ name: row.key, value: row.value })),
        command: parseArgv(devboxCommandText.trim()),
        volumes: volumes
          .filter((v) => v.name.trim())
          .map((v) => ({
            name: v.name,
            mountPath: v.mountPath,
            subPath: v.subPath,
            readOnly: v.readOnly,
          })),
      });
      if (devbox.error || !devbox.payload) {
        return { error: devbox.error };
      }
      return { payload: { name: trimmedName, workspace: ws, ...devbox.payload } };
    }

    const envList = envRows
      .filter((row) => row.key.trim())
      .map((row) => ({ name: row.key.trim(), value: row.value }));
    const labels: Record<string, string> = {};
    if (queue.trim()) {
      labels[QUEUE_LABEL] = queue.trim();
    }

    if (kindId === "traintasks") {
      const w = Number(workers);
      if (!Number.isInteger(w) || w < 1 || w > 256) {
        return {
          error: zh ? "Worker 节点数必须为 1–256 的整数。" : "Workers must be an integer between 1 and 256.",
        };
      }
      const cmdLines = commandText
        .split("\n")
        .map((line) => line.trim())
        .filter(Boolean);
      if (cmdLines.length === 0) {
        return { error: zh ? "请填写启动命令。" : "Startup command is required." };
      }

      const mountPathRe = /^\/[^ ]*$/;
      const pvcMounts = volumes.filter((v) => v.kind === "pvc" && v.name.trim());
      for (const m of pvcMounts) {
        if (!mountPathRe.test(m.mountPath.trim())) {
          return {
            error: zh
              ? `PVC ${m.name} 的挂载路径必须以 / 开头且不能包含空格。`
              : `Mount path for PVC ${m.name} must start with '/' and contain no spaces.`,
          };
        }
      }
      const rawModelMounts = volumes.filter((v) => v.kind === "modelCache" && v.name.trim());
      for (const m of rawModelMounts) {
        if (m.mountPath.trim() && !mountPathRe.test(m.mountPath.trim())) {
          return {
            error: zh
              ? `模型 ${m.name} 的挂载路径必须以 / 开头且不能包含空格。`
              : `Mount path for model ${m.name} must start with '/' and contain no spaces.`,
          };
        }
      }
      const modelMounts = rawModelMounts.map((v) => ({
        modelCache: v.name.trim(),
        ...(v.mountPath.trim() ? { mountPath: v.mountPath.trim() } : {}),
      }));
      const sharedStorage = pvcMounts.map((v) => ({
        claimName: v.name.trim(),
        mountPath: v.mountPath.trim(),
        ...(v.subPath.trim() ? { subPath: v.subPath.trim() } : {}),
        ...(v.readOnly ? { readOnly: true } : {}),
      }));

      const retriesRaw = maxRestarts.trim();
      const retries = retriesRaw ? Number(retriesRaw) : NaN;
      if (retriesRaw && (!Number.isInteger(retries) || retries < 0 || retries > 100)) {
        return {
          error: zh ? "最大重启次数必须为 0–100 的整数。" : "maxRestarts must be an integer between 0 and 100.",
        };
      }
      const maxRunRaw = maxRuntimeSeconds.trim();
      const maxRun = maxRunRaw ? Number(maxRunRaw) : NaN;
      if (maxRunRaw && (!Number.isInteger(maxRun) || maxRun < 60 || maxRun > 2592000)) {
        return {
          error: zh
            ? "最大运行时长必须为 60–2592000 秒的整数。"
            : "maxRuntimeSeconds must be an integer between 60 and 2592000.",
        };
      }
      const faultTolerance: Record<string, unknown> = {
        autoRestart,
        ...(retriesRaw ? { maxRestarts: retries } : {}),
        ...(maxRunRaw ? { maxRuntimeSeconds: maxRun } : {}),
      };

      const ckpt = checkpointDir.trim();
      if (ckpt) {
        if (!mountPathRe.test(ckpt) || ckpt === "/" || ckpt.startsWith("/dev/shm") || ckpt.includes("..")) {
          return {
            error: zh
              ? "Checkpoint 目录必须为合法绝对路径（不能为 /、/dev/shm 或包含 ..）。"
              : "Checkpoint dir must be a valid absolute path (non-root, non-/dev/shm, no '..').",
          };
        }
        const underWritable = sharedStorage.some(
          (s) => !s.readOnly && (ckpt === s.mountPath || ckpt.startsWith(`${s.mountPath.replace(/\/+$/, "")}/`)),
        );
        if (!underWritable) {
          return {
            error: zh
              ? "Checkpoint 目录必须位于某个可写共享存储 PVC (sharedStorage) 的挂载路径之下。"
              : "Checkpoint dir must reside under a writable sharedStorage PVC mountPath.",
          };
        }
      }

      const payload: Record<string, unknown> = {
        name: trimmedName,
        workspace: ws,
        ...(Object.keys(labels).length > 0 ? { labels } : {}),
        framework: trainFramework,
        capacityType,
        image: image.trim(),
        command: cmdLines,
        workers: w,
        instanceTypeRef: instanceType.trim(),
        ...(workingDir.trim() ? { workingDir: workingDir.trim() } : {}),
        ...(displayName.trim() ? { description: displayName.trim().slice(0, 200) } : {}),
        ...(rdmaMode === "true" ? { rdma: true } : rdmaMode === "false" ? { rdma: false } : {}),
        ...(suspend ? { suspend: true } : {}),
        ...(envList.length > 0 ? { env: envList } : {}),
        ...(sharedStorage.length > 0 ? { sharedStorage } : {}),
        ...(modelMounts.length > 0 ? { modelMounts } : {}),
        ...(ckpt ? { checkpoint: { dir: ckpt } } : {}),
        faultTolerance,
      };
      return { payload };
    }

    // `inferenceservices` (`infer.scclabs.dev/v1alpha1`)
    const rep = Number(replicas);
    const preRep = Number(prefillReplicas);
    const decRep = Number(decodeReplicas);
    if (topologyMode === "Disaggregated") {
      if (!Number.isInteger(preRep) || preRep < 1 || !Number.isInteger(decRep) || decRep < 1) {
        return {
          error: zh
            ? "PD 分离模式的 Prefill / Decode 副本数均需为 >= 1 的整数。"
            : "Prefill and Decode replicas must be integers >= 1.",
        };
      }
    } else if (!Number.isInteger(rep) || rep < 1) {
      return {
        error: zh ? "副本数必须为 >= 1 的整数（如需停机请勾选暂停启动）。" : "Replicas must be an integer >= 1.",
      };
    }

    const pvcVolumes = volumes.filter((v) => v.name.trim());
    for (const v of pvcVolumes) {
      if (!v.mountPath.trim()) {
        return {
          error: zh
            ? `请填写存储卷 ${v.name} 的挂载路径。`
            : `Mount path is required for volume ${v.name}.`,
        };
      }
    }

    const extraArgs = parseArgv(inferArgsText.trim());
    const maxLenNum = Number(maxModelLen);
    const engine: Record<string, unknown> = {
      type: engineType,
      image: image.trim(),
      ...(extraArgs.length > 0 ? { extraArgs } : {}),
      ...(Number.isInteger(maxLenNum) && maxLenNum > 0 ? { maxModelLen: maxLenNum } : {}),
      ...(envList.length > 0 ? { env: envList } : {}),
    };

    const tp = Math.max(1, Number(tpSize) || 1);
    const pp = Math.max(1, Number(ppSize) || 1);
    const topology: Record<string, unknown> =
      topologyMode === "Disaggregated"
        ? {
            mode: "Disaggregated",
            prefillPool: { replicas: preRep },
            decodePool: { replicas: decRep },
            ...(tp > 1 ? { tensorParallelSize: tp } : {}),
          }
        : {
            mode: topologyMode,
            replicas: rep,
            ...(tp > 1 ? { tensorParallelSize: tp } : {}),
            ...(pp > 1 ? { pipelineParallelSize: pp } : {}),
          };

    const rollout: Record<string, unknown> = {
      strategy: rolloutStrategy,
      ...(rolloutStrategy === "Canary" && Number(canaryWeight) >= 0
        ? { canaryWeight: Math.min(100, Math.max(0, Number(canaryWeight))) }
        : {}),
    };

    const payload: Record<string, unknown> = {
      name: trimmedName,
      workspace: ws,
      ...(Object.keys(labels).length > 0 ? { labels } : {}),
      ...(displayName.trim() ? { displayName: displayName.trim() } : {}),
      desiredState: suspend ? "Stopped" : "Running",
      billingMode,
      poolMode,
      instanceTypeRef: instanceType.trim(),
      ...(queue.trim() ? { queueName: queue.trim() } : {}),
      engine,
      topology,
      rollout,
    };

    if (modelSource !== "none" && modelRefName.trim()) {
      payload.modelRef = {
        ...(modelSource === "pvc"
          ? { pvcName: modelRefName.trim() }
          : modelSource === "uri"
            ? { storageUri: modelRefName.trim() }
            : { name: modelRefName.trim() }),
        ...(modelSubPath.trim() ? { subPath: modelSubPath.trim() } : {}),
        ...(modelMountPath.trim() ? { mountPath: modelMountPath.trim() } : {}),
      };
    }

    if (autoscaleEnabled) {
      const qDepth = Number(queueDepthThreshold);
      const parsedMin = minReplicas.trim() === "" ? 1 : Number(minReplicas);
      const parsedMax = maxReplicas.trim() === "" ? 4 : Number(maxReplicas);
      if (!Number.isInteger(parsedMin) || parsedMin < 0 || !Number.isInteger(parsedMax) || parsedMax < 1) {
        return {
          error: zh ? "弹性扩缩容的最小/最大副本数必须为合法整数。" : "Autoscaling min/max replicas must be valid integers.",
        };
      }
      if (parsedMax < parsedMin) {
        return {
          error: zh ? "最大副本数不能小于最小副本数。" : "maxReplicas cannot be less than minReplicas.",
        };
      }
      payload.autoscaling = {
        minReplicas: parsedMin,
        maxReplicas: parsedMax,
        ...(Number.isInteger(qDepth) && qDepth > 0
          ? { scaleUpQueueDepthThreshold: qDepth }
          : {}),
      };
    }

    if (pvcVolumes.length > 0) {
      payload.volumes = pvcVolumes.map((v, idx) => ({
        name: `vol-${idx + 1}`,
        claimName: v.name.trim(),
        mountPath: v.mountPath.trim(),
        ...(v.subPath.trim() ? { subPath: v.subPath.trim() } : {}),
        ...(v.readOnly ? { readOnly: true } : {}),
      }));
    }

    return { payload };
  };

  const titleLabel =
    kindId === "devboxes"
      ? zh
        ? "创建开发机 (DevBox)"
        : "Create DevBox"
      : kindId === "traintasks"
        ? zh
          ? "创建训练任务 (TrainTask)"
          : "Create TrainTask"
        : zh
          ? "创建推理服务 (InferenceService)"
          : "Create InferenceService";

  const submitLabel =
    kindId === "inferenceservices"
      ? zh
        ? "部署推理服务"
        : "Deploy Service"
      : zh
        ? "立即创建"
        : "Create";

  const submitMutation = useMutation(
    async (req: { body: Record<string, unknown>; ws: string; cluster?: string }) =>
      createKind(def.id, req.body, req.ws, req.cluster),
    (created, req) => {
      const createdName = metaOf(created).name || created.name || name.trim() || def.kind;
      notify(
        zh ? `已创建 ${def.kind} ${createdName}` : `Created ${def.kind} ${createdName}`,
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

  const toggleExtraPort = (p: number) => {
    const current = extraPortsText
      .split(",")
      .map((s) => Number(s.trim()))
      .filter((n) => Number.isInteger(n) && n > 0);
    const next = current.includes(p) ? current.filter((x) => x !== p) : [...current, p];
    setExtraPortsText(next.join(", "));
  };

  const applyInferPreset = (presetKey: keyof typeof INFER_PRESETS) => {
    const preset = INFER_PRESETS[presetKey];
    setEngineType(preset.engineType);
    setInferArgsText(preset.args);
    setImageMode("url");
    setImage(preset.imageHint);
  };

  const scrollToSection = (id: string) => {
    setActiveAnchor(id);
    const el = document.getElementById(id);
    el?.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  const selectedFlavorObj = effectiveFlavors.find((f) => f.name === instanceType);
  const summaryItems = useMemo(() => {
    const items: Array<{ label: string; value: string }> = [];
    if (targetWs) items.push({ label: zh ? "工作空间" : "Workspace", value: targetWs });
    if (instanceType) {
      const gpuTag =
        selectedFlavorObj && selectedFlavorObj.gpuCount > 0
          ? ` (${selectedFlavorObj.gpuCount}×${selectedFlavorObj.gpuType || "GPU"})`
          : "";
      items.push({ label: zh ? "规格" : "Flavor", value: `${instanceType}${gpuTag}` });
    }
    if (kindId === "devboxes") {
      items.push({ label: zh ? "系统盘" : "Root Disk", value: `${systemDiskGiB || "100"} GiB` });
      items.push({
        label: zh ? "闲置关机" : "Idle",
        value: Number(idleShutdownMinutes) > 0 ? `${idleShutdownMinutes}m` : zh ? "不关机" : "Never",
      });
    } else if (kindId === "traintasks") {
      items.push({ label: "Workers", value: `${workers || "1"}` });
      if (rdmaMode !== "auto") {
        items.push({
          label: "RDMA",
          value: rdmaMode === "true" ? (zh ? "开启" : "On") : zh ? "关闭" : "Off",
        });
      }
    } else {
      items.push({ label: zh ? "引擎" : "Engine", value: engineType });
      items.push({ label: zh ? "副本" : "Replicas", value: replicas || "1" });
    }
    return items;
  }, [
    targetWs,
    instanceType,
    selectedFlavorObj,
    kindId,
    systemDiskGiB,
    idleShutdownMinutes,
    workers,
    rdmaMode,
    engineType,
    replicas,
    zh,
  ]);

  const enabledClusters = (fleet.clusters ?? []).filter((c) => c.enabled !== false);
  const busy = submitMutation.pending;

  const imagePicker = (
    <WorkloadImagePicker
      kindId={kindId}
      zh={zh}
      busy={busy}
      imageMode={imageMode}
      image={image}
      presetImages={presetImages}
      customImages={customImages}
      onImageModeChange={setImageMode}
      onImageChange={setImage}
    />
  );

  const poolAndQueueSelector = (
    <WorkloadPoolAndQueueSelector
      kindId={kindId}
      zh={zh}
      busy={busy}
      pools={pools}
      distinctPoolClusters={distinctPoolClusters}
      resourcePool={resourcePool}
      targetCluster={targetCluster}
      queues={queues}
      queue={queue}
      onSelectPool={setResourcePool}
      onSelectCluster={setTargetCluster}
      onQueueChange={setQueue}
    />
  );

  const instanceTypeSelector = (
    <WorkloadInstanceTypeSelector
      kindId={kindId}
      zh={zh}
      busy={busy}
      enabledClusters={enabledClusters}
      targetCluster={targetCluster}
      visibleFlavors={visibleFlavors}
      instanceType={instanceType}
      resourcePool={resourcePool}
      instanceAvailabilityMap={instanceAvailabilityMap}
      inventoryMap={inventoryMap}
      onSelectCluster={setTargetCluster}
      onSelectInstanceType={setInstanceType}
    />
  );

  const volumesSection = (
    <WorkloadVolumesSection
      kindId={kindId}
      zh={zh}
      targetCluster={targetCluster}
      volumes={volumes}
      storageCatalog={storageCatalog}
      onChangeVolumes={setVolumes}
    />
  );

  const envEditor = <WorkloadEnvEditor zh={zh} envRows={envRows} onChangeEnvRows={setEnvRows} />;

  const basicInfoFields = (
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
            disabled={busy}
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
            <NativeSelect
              className="ve-input-md"
              value={targetWs}
              disabled={busy}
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
            </NativeSelect>
          ) : (
            <input
              type="text"
              className="ve-input-md"
              value={targetWs}
              disabled={busy}
              placeholder="workspace-name"
              onChange={(e) => setTargetWs(e.target.value)}
            />
          )}
        </div>
      </div>

      <div className="ve-form-row">
        <div className="ve-form-label">
          {kindId === "traintasks" ? (zh ? "任务描述" : "Description") : zh ? "显示名称" : "Display Name"}
        </div>
        <div className="ve-form-control">
          <input
            type="text"
            className="ve-input-wide"
            value={displayName}
            disabled={busy}
            placeholder={
              kindId === "devboxes"
                ? zh
                  ? "选填，例如：Qwen3 在线调试环境"
                  : "Optional, e.g. Qwen3 Debug DevBox"
                : kindId === "traintasks"
                  ? zh
                    ? "选填（最多 200 字），例如：Qwen3-32B SFT 分布式训练"
                    : "Optional note (<= 200 chars), e.g. Qwen3-32B SFT Run"
                  : zh
                    ? "选填，例如：Qwen3-32B vLLM 在线推理"
                    : "Optional, e.g. Qwen3-32B vLLM Serving"
            }
            onChange={(e) => setDisplayName(e.target.value)}
          />
        </div>
      </div>
    </>
  );

  return (
    <Page>
      <PageHeader
        breadcrumb={
          <button
            type="button"
            onClick={onCancel}
            className="inline-flex cursor-pointer items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          >
            <ChevronLeftIcon className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{resTitle}</span>
          </button>
        }
        title={titleLabel}
        badges={
          <>
            <Badge variant="outline" className="font-mono text-[11px]">
              POST {endpointPath}
            </Badge>
            {loadingLookups ? (
              <span className="text-xs text-muted-foreground">
                {zh ? "正在同步集群规格与库存…" : "Loading cluster inventory…"}
              </span>
            ) : null}
          </>
        }
      />

      <div className="ve-create-scroll">
        <div className="ve-create-shell">
          {cloneFrom ? (
            <div className="mb-3">
              <Notice
                kind="info"
                message={
                  zh
                    ? `正在基于「${cloneFrom.sourceName}」克隆新建 — 已自动带入镜像、规格、环境变量与挂载配置，微调后即可提交。`
                    : `Cloning from "${cloneFrom.sourceName}" — image, flavor, env vars, and mounts are pre-filled; tweak any field and launch.`
                }
              />
            </div>
          ) : null}
          {kindId === "devboxes" ? (
            <>
              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "基础信息" : "Basic Information"}</h3>
                {basicInfoFields}
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "算力与系统盘配置" : "Compute & Root Disk"}</h3>
                {instanceTypeSelector}
                <div className="ve-form-row">
                  <div className="ve-form-label">
                    {zh ? "系统盘容量" : "Root Disk Size"}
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
                        disabled={busy}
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
                  </div>
                </div>
                {storageClasses.length > 0 ? (
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "系统盘存储类（可选）" : "Root Disk StorageClass"}</div>
                    <div className="ve-form-control">
                      <NativeSelect
                        className="ve-input-md"
                        value={rootDiskStorageClass}
                        disabled={busy}
                        onChange={(e) => setRootDiskStorageClass(e.target.value)}
                      >
                        <option value="">{zh ? "跟随集群默认存储类" : "Cluster default StorageClass"}</option>
                        {storageClasses.map((sc) => (
                          <option key={sc.name} value={sc.name}>
                            {sc.name}
                            {sc.displayName ? ` · ${sc.displayName}` : ""}
                            {sc.isDefault ? (zh ? "（默认）" : " (default)") : ""}
                          </option>
                        ))}
                      </NativeSelect>
                    </div>
                  </div>
                ) : null}
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "镜像与启动环境" : "Image & Environment"}</h3>
                {devboxTemplates.length > 0 ? (
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "DevBox 模板（可选）" : "DevBoxTemplate (optional)"}</div>
                    <div className="ve-form-control">
                      <NativeSelect
                        className="ve-input-md"
                        value={devboxTemplate}
                        disabled={busy}
                        onChange={(e) => setDevboxTemplate(e.target.value)}
                      >
                        <option value="">{zh ? "不使用模板" : "No template"}</option>
                        {devboxTemplates.map((tpl) => (
                          <option key={tpl} value={tpl}>
                            {tpl}
                          </option>
                        ))}
                      </NativeSelect>
                    </div>
                  </div>
                ) : null}
                {imagePicker}
                {envEditor}
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "入口命令（可选）" : "Entry command (optional)"}</div>
                  <div className="ve-form-control">
                    <textarea
                      className="mono"
                      rows={2}
                      value={devboxCommandText}
                      placeholder="jupyter lab --ip=0.0.0.0 --port=8888 --no-browser"
                      onChange={(e) => setDevboxCommandText(e.target.value)}
                    />
                  </div>
                </div>
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">
                  {zh ? "SSH 接入、开放端口与闲置策略" : "SSH, Ports & Idle Policy"}
                </h3>
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "SSH 公钥" : "SSH Public Keys"}</div>
                  <div className="ve-form-control">
                    <textarea
                      className="mono"
                      rows={2}
                      value={sshPublicKeysText}
                      placeholder="ssh-ed25519 AAAA... user@host"
                      onChange={(e) => setSshPublicKeysText(e.target.value)}
                    />
                    <div className="row" style={{ gap: 10, flexWrap: "wrap", marginTop: 6 }}>
                      {savedVaultKeys.length > 0 && !cloneFrom ? (
                        <span className="faint" style={{ fontSize: 12 }}>
                          {zh
                            ? `已自动填充您在「全局配置」保存的 ${savedVaultKeys.length} 条个人公钥`
                            : `Auto-filled ${savedVaultKeys.length} saved key(s) from Global Config`}
                        </span>
                      ) : null}
                      {sshPublicKeysText.trim() ? (
                        <button
                          type="button"
                          className="ve-link-action"
                          onClick={() => {
                            const res = addSshKey(sshPublicKeysText, zh);
                            if (res.error) {
                              notify(res.error, "error");
                            } else {
                              notify(
                                zh
                                  ? "已保存为个人默认 SSH 公钥，后续新建开发机将自动填充"
                                  : "Saved as your default SSH public key for future DevBoxes",
                                "success",
                              );
                            }
                          }}
                        >
                          {zh ? "保存为个人默认公钥" : "Save as default SSH key"}
                        </button>
                      ) : null}
                    </div>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "开放端口" : "Exposed Ports"}</div>
                  <div className="ve-form-control">
                    <div className="row" style={{ gap: 8, flexWrap: "wrap", marginBottom: 8 }}>
                      {[
                        { p: 8888, label: "Jupyter (8888)" },
                        { p: 6006, label: "TensorBoard (6006)" },
                        { p: 10000, label: "WebIDE (10000)" },
                      ].map((item) => {
                        const active = extraPortsText
                          .split(",")
                          .map((s) => Number(s.trim()))
                          .includes(item.p);
                        return (
                          <button
                            key={item.p}
                            type="button"
                            className={`ve-chip-btn ${active ? "active" : ""}`.trim()}
                            onClick={() => toggleExtraPort(item.p)}
                          >
                            {item.label}
                          </button>
                        );
                      })}
                    </div>
                    <input
                      type="text"
                      className="ve-input-md mono"
                      value={extraPortsText}
                      placeholder="8888, 6006"
                      onChange={(e) => setExtraPortsText(e.target.value)}
                    />
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "闲置自动关机" : "Idle Auto-Shutdown"}</div>
                  <div className="ve-form-control">
                    <NativeSelect
                      className="ve-input-md"
                      value={idleShutdownMinutes}
                      onChange={(e) => setIdleShutdownMinutes(e.target.value)}
                    >
                      <option value="30">{zh ? "30 分钟无活跃自动关机" : "30 minutes idle"}</option>
                      <option value="60">{zh ? "60 分钟无活跃自动关机" : "60 minutes idle"}</option>
                      <option value="120">{zh ? "120 分钟无活跃自动关机" : "120 minutes idle"}</option>
                      <option value="240">{zh ? "240 分钟无活跃自动关机" : "240 minutes idle"}</option>
                      <option value="0">{zh ? "不自动关机" : "Never auto-shutdown"}</option>
                    </NativeSelect>
                  </div>
                </div>
              </section>

              {volumesSection}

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
                    {poolAndQueueSelector}
                    <div className="ve-form-row">
                      <div className="ve-form-label">{zh ? "容器内 Docker (docker-nri)" : "In-Container Docker"}</div>
                      <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                        <label className="ve-check-label">
                          <input
                            type="checkbox"
                            checked={dockerEnabled}
                            onChange={(e) => setDockerEnabled(e.target.checked)}
                          />
                          <span>{zh ? "启用沙箱化专属 Docker Engine" : "Enable sandboxed Docker Engine"}</span>
                        </label>
                        {dockerEnabled ? (
                          <>
                            <input
                              type="number"
                              min={20}
                              max={4096}
                              style={{ width: 100 }}
                              value={dockerDataDiskGiB}
                              onChange={(e) => setDockerDataDiskGiB(e.target.value)}
                            />
                            <span className="faint">GiB (dataDisk)</span>
                          </>
                        ) : null}
                      </div>
                    </div>
                    <div className="ve-form-row">
                      <div className="ve-form-label">{zh ? "访问自动唤醒 (autoWake)" : "Access Auto-Wake"}</div>
                      <div className="ve-form-control">
                        <label className="ve-check-label">
                          <input
                            type="checkbox"
                            checked={autoWake}
                            onChange={(e) => setAutoWake(e.target.checked)}
                          />
                          <span>{zh ? "关机状态下收到 SSH/Web 访问时自动唤醒" : "Automatically wake when accessed while stopped"}</span>
                        </label>
                      </div>
                    </div>
                    <div className="ve-form-row">
                      <div className="ve-form-label">{zh ? "创建后暂不启动" : "Start Stopped"}</div>
                      <div className="ve-form-control">
                        <label className="ve-check-label">
                          <input
                            type="checkbox"
                            checked={suspend}
                            onChange={(e) => setSuspend(e.target.checked)}
                          />
                          <span>
                            {zh ? "创建为 Stopped 状态，稍后手动开机" : "Create with desiredState=Stopped"}
                          </span>
                        </label>
                      </div>
                    </div>
                  </>
                ) : null}
              </section>
            </>
          ) : kindId === "traintasks" ? (
            <div className="ve-anchor-layout">
              <nav className="ve-create-anchor-rail" aria-label="Sections">
                {[
                  ["sec-basic", zh ? "基础信息" : "Basic Info"],
                  ["sec-env", zh ? "镜像与启动命令" : "Image & Command"],
                  ["sec-res", zh ? "分布式算力配置" : "Compute & Gang"],
                  ["sec-storage", zh ? "存储与模型挂载" : "Storage & Models"],
                  ["sec-fault", zh ? "容错与生命周期" : "Fault Tolerance"],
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
                <section className="ve-create-section" id="sec-basic">
                  <h3 className="ve-create-section-title">{zh ? "基础信息" : "Basic Information"}</h3>
                  {basicInfoFields}
                </section>

                <section className="ve-create-section" id="sec-env">
                  <h3 className="ve-create-section-title">{zh ? "镜像与启动命令" : "Image & Startup Command"}</h3>
                  {imagePicker}
                  <div className="ve-form-row">
                    <div className="ve-form-label">
                      {zh ? "启动脚本 (command)" : "Startup Command"}
                      <span className="req-star">*</span>
                    </div>
                    <div className="ve-form-control">
                      <div className="ve-code-box">
                        <div className="ve-code-box-bar">
                          <span>POSIX Shell / {trainFramework}</span>
                          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                            {TRAIN_SCRIPT_PRESETS.map((preset) => (
                              <button
                                key={preset.id}
                                type="button"
                                className="ve-link-action"
                                onClick={() => {
                                  setTrainFramework(preset.framework);
                                  setCommandText(preset.command);
                                }}
                              >
                                {zh ? preset.labelZh : preset.labelEn}
                              </button>
                            ))}
                          </div>
                        </div>
                        <textarea
                          className="mono"
                          rows={3}
                          value={commandText}
                          onChange={(e) => setCommandText(e.target.value)}
                        />
                      </div>
                      <div className="field-hint">
                        {zh
                          ? "多行命令将由容器内 Shell 按序执行；平台自动注入 NNODES、NODE_RANK、MASTER_ADDR、MASTER_PORT、RUN_ID。"
                          : "Lines are executed under /bin/sh -c; NNODES, NODE_RANK, MASTER_ADDR, MASTER_PORT, and RUN_ID are injected automatically."}
                      </div>
                    </div>
                  </div>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "工作目录（可选）" : "Working Dir"}</div>
                    <div className="ve-form-control">
                      <input
                        type="text"
                        className="ve-input-md mono"
                        value={workingDir}
                        placeholder="/workspace"
                        onChange={(e) => setWorkingDir(e.target.value)}
                      />
                    </div>
                  </div>
                  {envEditor}
                </section>

                <section className="ve-create-section" id="sec-res">
                  <h3 className="ve-create-section-title">{zh ? "分布式算力配置" : "Compute & Gang Scheduling"}</h3>
                  {poolAndQueueSelector}
                  {instanceTypeSelector}
                  <div className="ve-form-row">
                    <div className="ve-form-label">
                      {zh ? "Worker 节点数" : "Workers"}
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
                        <NativeSelect
                          style={{ width: 150 }}
                          value={trainFramework}
                          onChange={(e) =>
                            setTrainFramework(e.target.value as "PyTorch" | "Ray" | "MPI" | "Plain")
                          }
                        >
                          <option value="PyTorch">PyTorch</option>
                          <option value="Ray">Ray</option>
                          <option value="MPI">MPI</option>
                          <option value="Plain">Plain</option>
                        </NativeSelect>
                        <NativeSelect
                          style={{ width: 170 }}
                          value={capacityType}
                          onChange={(e) => setCapacityType(e.target.value as "Guaranteed" | "Spot")}
                        >
                          <option value="Guaranteed">{zh ? "算力：保障 (Guaranteed)" : "Guaranteed"}</option>
                          <option value="Spot">{zh ? "算力：竞价 (Spot)" : "Spot"}</option>
                        </NativeSelect>
                        <NativeSelect
                          style={{ width: 220 }}
                          value={rdmaMode}
                          onChange={(e) => setRdmaMode(e.target.value as "auto" | "true" | "false")}
                        >
                          <option value="auto">{zh ? "RDMA：自动（多机满卡自动开启）" : "RDMA: Auto"}</option>
                          <option value="true">{zh ? "RDMA：强制启用 (rdma=true)" : "RDMA: Force On"}</option>
                          <option value="false">{zh ? "RDMA：显式关闭 (rdma=false)" : "RDMA: Force Off"}</option>
                        </NativeSelect>
                      </div>
                    </div>
                  </div>
                </section>

                {volumesSection}

                <section className="ve-create-section" id="sec-fault">
                  <h3 className="ve-create-section-title">{zh ? "容错与生命周期" : "Fault Tolerance & Lifecycle"}</h3>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "自动故障重启" : "Auto Restart"}</div>
                    <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                      <label className="ve-check-label">
                        <input
                          type="checkbox"
                          checked={autoRestart}
                          onChange={(e) => setAutoRestart(e.target.checked)}
                        />
                        <span>{zh ? "开启异常自动续训" : "Restart automatically on failure"}</span>
                      </label>
                      <input
                        type="number"
                        min={0}
                        max={100}
                        style={{ width: 90 }}
                        value={maxRestarts}
                        disabled={!autoRestart}
                        onChange={(e) => setMaxRestarts(e.target.value)}
                      />
                      <span className="faint">{zh ? "最大重启预算 (0–100)" : "maxRestarts"}</span>
                    </div>
                  </div>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "Checkpoint 目录（可选）" : "Checkpoint Dir"}</div>
                    <div className="ve-form-control">
                      <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                        <input
                          type="text"
                          className="ve-input-md mono"
                          value={checkpointDir}
                          placeholder="/mnt/data/checkpoints"
                          onChange={(e) => setCheckpointDir(e.target.value)}
                        />
                        {volumes
                          .filter((v) => v.kind === "pvc" && !v.readOnly && v.mountPath.trim())
                          .slice(0, 2)
                          .map((v, idx) => {
                            const suggested = `${v.mountPath.trim().replace(/\/+$/, "")}/checkpoints`;
                            return (
                              <button
                                key={idx}
                                type="button"
                                className="ve-chip-btn"
                                onClick={() => setCheckpointDir(suggested)}
                              >
                                {suggested}
                              </button>
                            );
                          })}
                      </div>
                      <div className="field-hint">
                        {zh
                          ? "平台自动注入 CHECKPOINT_DIR 环境变量，需位于上方可写共享 PVC 挂载路径下。"
                          : "Injected as CHECKPOINT_DIR; must reside under a writable sharedStorage PVC mountPath above."}
                      </div>
                    </div>
                  </div>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "最大运行时长 (秒)" : "Max Runtime (s)"}</div>
                    <div className="ve-form-control">
                      <input
                        type="number"
                        min={60}
                        max={2592000}
                        style={{ width: 160 }}
                        value={maxRuntimeSeconds}
                        placeholder={zh ? "默认 604800 (7天)" : "Default 604800 (7d)"}
                        onChange={(e) => setMaxRuntimeSeconds(e.target.value)}
                      />
                    </div>
                  </div>
                  <div className="ve-form-row">
                    <div className="ve-form-label">{zh ? "创建为挂起状态" : "Suspend"}</div>
                    <div className="ve-form-control">
                      <label className="ve-check-label">
                        <input
                          type="checkbox"
                          checked={suspend}
                          onChange={(e) => setSuspend(e.target.checked)}
                        />
                        <span>{zh ? "暂不调度，稍后手动恢复运行" : "Create with spec.suspend=true"}</span>
                      </label>
                    </div>
                  </div>
                </section>
              </div>
            </div>
          ) : (
            <>
              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "服务基本信息与模型来源" : "Service & Model Source"}</h3>
                {basicInfoFields}
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "服务池模式 (poolMode)" : "Pool Mode"}</div>
                  <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                    <NativeSelect
                      className="ve-input-md"
                      value={poolMode}
                      onChange={(e) =>
                        setPoolMode(
                          e.target.value as
                            | "DedicatedTenant"
                            | "PublicMaaS"
                            | "SharedMultiLoRA"
                            | "RLRollout",
                        )
                      }
                    >
                      <option value="DedicatedTenant">DedicatedTenant</option>
                      <option value="PublicMaaS">PublicMaaS</option>
                      <option value="SharedMultiLoRA">SharedMultiLoRA</option>
                      <option value="RLRollout">RLRollout</option>
                    </NativeSelect>
                    <NativeSelect
                      style={{ width: 140 }}
                      value={billingMode}
                      onChange={(e) => setBillingMode(e.target.value as "OnDemand" | "Spot")}
                    >
                      <option value="OnDemand">OnDemand</option>
                      <option value="Spot">Spot</option>
                    </NativeSelect>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "模型权重挂载 (modelRef)" : "Model Weights (modelRef)"}</div>
                  <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                    <NativeSelect
                      style={{ width: 170 }}
                      value={modelSource}
                      onChange={(e) => {
                        const next = e.target.value as "none" | "modeldock" | "pvc" | "uri";
                        setModelSource(next);
                        if (next === "modeldock" && clusterModels[0]) setModelRefName(clusterModels[0]);
                        if (next === "pvc" && storageCatalog.persistentvolumeclaims?.[0]) {
                          setModelRefName(storageCatalog.persistentvolumeclaims[0]);
                        }
                        if (next === "uri") setModelRefName("");
                      }}
                    >
                      <option value="none">{zh ? "不单独挂载模型" : "None"}</option>
                      <option value="modeldock">{zh ? "ModelDock 模型" : "ModelDock Artifact"}</option>
                      <option value="pvc">{zh ? "直接挂载 PVC" : "Direct PVC"}</option>
                      <option value="uri">{zh ? "远程 Storage URI" : "Storage URI"}</option>
                    </NativeSelect>

                    {modelSource !== "none" ? (
                      <>
                        {modelSource === "modeldock" && clusterModels.length > 0 ? (
                          <NativeSelect
                            className="ve-input-md"
                            value={modelRefName}
                            onChange={(e) => setModelRefName(e.target.value)}
                          >
                            <option value="">{zh ? "选择模型" : "Select model"}</option>
                            {clusterModels.map((m) => (
                              <option key={m} value={m}>
                                {m}
                              </option>
                            ))}
                          </NativeSelect>
                        ) : modelSource === "pvc" &&
                          (storageCatalog.persistentvolumeclaims?.length ?? 0) > 0 ? (
                          <NativeSelect
                            className="ve-input-md"
                            value={modelRefName}
                            onChange={(e) => setModelRefName(e.target.value)}
                          >
                            <option value="">{zh ? "选择 PVC" : "Select PVC"}</option>
                            {(storageCatalog.persistentvolumeclaims ?? []).map((p) => (
                              <option key={p} value={p}>
                                {p}
                              </option>
                            ))}
                          </NativeSelect>
                        ) : (
                          <input
                            type="text"
                            className="ve-input-md mono"
                            value={modelRefName}
                            placeholder={
                              modelSource === "pvc"
                                ? "model-weights-pvc"
                                : modelSource === "uri"
                                  ? "hf://Qwen/Qwen3-32B"
                                  : "qwen3-32b"
                            }
                            onChange={(e) => setModelRefName(e.target.value)}
                          />
                        )}
                        {modelSource === "pvc" ? (
                          <input
                            type="text"
                            className="mono"
                            style={{ width: 130 }}
                            value={modelSubPath}
                            placeholder="subPath"
                            onChange={(e) => setModelSubPath(e.target.value)}
                          />
                        ) : null}
                        <input
                          type="text"
                          className="mono"
                          style={{ width: 160 }}
                          value={modelMountPath}
                          placeholder="/models"
                          onChange={(e) => setModelMountPath(e.target.value)}
                        />
                      </>
                    ) : null}
                  </div>
                </div>
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "推理引擎配置 (engine)" : "Serving Engine"}</h3>
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "引擎类型" : "Engine Type"}</div>
                  <div className="ve-form-control">
                    <div className="ve-pill-group">
                      {(["vllm", "sglang", "triton"] as const).map((et) => (
                        <button
                          key={et}
                          type="button"
                          className={`ve-pill-btn ${engineType === et ? "active" : ""}`.trim()}
                          onClick={() => setEngineType(et)}
                        >
                          <span>{et}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                </div>
                {imagePicker}
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "引擎附加参数 (extraArgs)" : "Engine extraArgs"}</div>
                  <div className="ve-form-control">
                    <input
                      type="text"
                      className="ve-input-wide mono"
                      value={inferArgsText}
                      placeholder="--enable-prefix-caching --trust-remote-code"
                      onChange={(e) => setInferArgsText(e.target.value)}
                    />
                    <div className="row" style={{ gap: 8, marginTop: 8, flexWrap: "wrap" }}>
                      <span className="field-hint" style={{ margin: 0 }}>
                        {zh ? "快捷模板：" : "Quick presets:"}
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
                  <div className="ve-form-label">{zh ? "最大上下文长度 (maxModelLen)" : "Max Model Len"}</div>
                  <div className="ve-form-control">
                    <input
                      type="number"
                      min={128}
                      style={{ width: 150 }}
                      value={maxModelLen}
                      placeholder="32768"
                      onChange={(e) => setMaxModelLen(e.target.value)}
                    />
                  </div>
                </div>
                {envEditor}
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">
                  {zh ? "算力拓扑、弹性扩缩容与灰度发布" : "Topology, Autoscaling & Rollout"}
                </h3>
                {poolAndQueueSelector}
                {instanceTypeSelector}
                <div className="ve-form-row">
                  <div className="ve-form-label">
                    {zh ? "拓扑模式与副本数" : "Topology & Replicas"}
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                    <NativeSelect
                      style={{ width: 185 }}
                      value={topologyMode}
                      onChange={(e) =>
                        setTopologyMode(
                          e.target.value as "Auto" | "SingleNode" | "MultiNode" | "Disaggregated",
                        )
                      }
                    >
                      <option value="Auto">Auto</option>
                      <option value="SingleNode">SingleNode</option>
                      <option value="MultiNode">MultiNode (LWS)</option>
                      <option value="Disaggregated">Disaggregated (PD)</option>
                    </NativeSelect>
                    {topologyMode === "Disaggregated" ? (
                      <>
                        <span className="faint">Prefill:</span>
                        <input
                          type="number"
                          min={1}
                          max={64}
                          style={{ width: 80 }}
                          value={prefillReplicas}
                          onChange={(e) => setPrefillReplicas(e.target.value)}
                        />
                        <span className="faint">Decode:</span>
                        <input
                          type="number"
                          min={1}
                          max={64}
                          style={{ width: 80 }}
                          value={decodeReplicas}
                          onChange={(e) => setDecodeReplicas(e.target.value)}
                        />
                      </>
                    ) : (
                      <>
                        <span className="faint">{zh ? "副本:" : "Replicas:"}</span>
                        <input
                          type="number"
                          min={1}
                          max={64}
                          style={{ width: 90 }}
                          value={replicas}
                          onChange={(e) => setReplicas(e.target.value)}
                        />
                      </>
                    )}
                    <span className="faint">TP:</span>
                    <input
                      type="number"
                      min={1}
                      max={64}
                      style={{ width: 80 }}
                      value={tpSize}
                      onChange={(e) => setTpSize(e.target.value)}
                    />
                    {topologyMode === "MultiNode" ? (
                      <>
                        <span className="faint">PP:</span>
                        <input
                          type="number"
                          min={1}
                          max={64}
                          style={{ width: 80 }}
                          value={ppSize}
                          onChange={(e) => setPpSize(e.target.value)}
                        />
                      </>
                    ) : null}
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "创建后暂不启动" : "Start Stopped"}</div>
                  <div className="ve-form-control">
                    <label className="ve-check-label">
                      <input
                        type="checkbox"
                        checked={suspend}
                        onChange={(e) => setSuspend(e.target.checked)}
                      />
                      <span>
                        {zh ? "创建为 Stopped 状态，稍后手动启动" : "Create with desiredState=Stopped"}
                      </span>
                    </label>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "发布策略 (rollout)" : "Rollout Strategy"}</div>
                  <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                    <NativeSelect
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
                    </NativeSelect>
                    {rolloutStrategy === "Canary" ? (
                      <>
                        <span className="faint">{zh ? "灰度权重%:" : "Canary %:"}</span>
                        <input
                          type="number"
                          min={0}
                          max={100}
                          style={{ width: 80 }}
                          value={canaryWeight}
                          onChange={(e) => setCanaryWeight(e.target.value)}
                        />
                      </>
                    ) : null}
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "弹性扩缩容 (autoscaling)" : "Autoscaling"}</div>
                  <div className="ve-form-control stack" style={{ gap: 8 }}>
                    <label className="ve-check-label">
                      <input
                        type="checkbox"
                        checked={autoscaleEnabled}
                        onChange={(e) => setAutoscaleEnabled(e.target.checked)}
                      />
                      <span>{zh ? "启用基于队列深度的自动扩缩容" : "Enable queue-depth autoscaling"}</span>
                    </label>
                    {autoscaleEnabled ? (
                      <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                        <input
                          type="number"
                          min={0}
                          style={{ width: 80 }}
                          value={minReplicas}
                          title="minReplicas"
                          onChange={(e) => setMinReplicas(e.target.value)}
                        />
                        <span className="faint">~</span>
                        <input
                          type="number"
                          min={1}
                          style={{ width: 80 }}
                          value={maxReplicas}
                          title="maxReplicas"
                          onChange={(e) => setMaxReplicas(e.target.value)}
                        />
                        <span className="faint">{zh ? "队列深度阈值:" : "Queue depth:"}</span>
                        <input
                          type="number"
                          min={1}
                          style={{ width: 90 }}
                          value={queueDepthThreshold}
                          onChange={(e) => setQueueDepthThreshold(e.target.value)}
                        />
                      </div>
                    ) : null}
                  </div>
                </div>
              </section>

              {volumesSection}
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

      <PageFooterBar>
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          {summaryItems.map((it) => (
            <Badge key={it.label} variant="secondary" className="font-normal">
              <span className="text-muted-foreground">{it.label}: </span>
              <strong className="font-medium text-foreground">{it.value}</strong>
            </Badge>
          ))}
        </div>
        <div className="flex items-center gap-2.5">
          <Button variant="outline" disabled={busy} onClick={onCancel}>
            {zh ? "取消" : "Cancel"}
          </Button>
          <Button disabled={busy} onClick={handleSubmit}>
            {busy ? (zh ? "正在提交…" : "Submitting…") : submitLabel}
          </Button>
        </div>
      </PageFooterBar>
    </Page>
  );
}
