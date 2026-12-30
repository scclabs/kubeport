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
  type FlavorAvailability,
  type InstanceTypeAvailability,
  type ProjectedObject,
  type StorageClassView,
} from "../api";
import { isClusterFeatureEnabled } from "../rbac";
import { Page, PageBody, PageFooterBar, PageHeader } from "@/components/console/page";
import { FormRow, FormSection } from "@/components/console/form";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";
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
  resolveCreateWorkspace,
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
import { buildDevBoxPayload } from "./devboxPayload";
import {
  buildInferenceDeploymentPayload,
  buildTrainTaskPayload,
  type InferenceModelSourceKind,
  type InferenceTopologyMode,
  type TrainPresetMode,
} from "./workloadPayloads";

export type { WorkloadKindId };

export function isFullPageWorkload(id: string): id is WorkloadKindId {
  return id === "devboxes" || id === "traintasks" || id === "inferencedeployments";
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

  const [name, setName] = useState(() => cloneFrom?.name ?? "");
  const [nameTouched, setNameTouched] = useState(() => Boolean(cloneFrom?.name));
  const [manualWs, setManualWs] = useState(() => cloneFrom?.workspace || workspace || workspaces[0] || "");
  const { workspace: targetWs, showPicker: showWorkspacePicker } = resolveCreateWorkspace(
    true,
    workspace,
    manualWs,
  );
  const [displayName, setDisplayName] = useState(() => cloneFrom?.displayName ?? "");

  useEffect(() => {
    const trimmed = workspace.trim();
    if (trimmed) {
      setManualWs(trimmed);
    } else if (!manualWs && workspaces.length > 0) {
      setManualWs(workspaces[0] ?? "");
    }
  }, [workspace, workspaces, manualWs]);

  const [imageMode, setImageMode] = useState<ImageSourceMode>(() => (cloneFrom?.image ? "url" : "preset"));
  const [image, setImage] = useState(() => cloneFrom?.image ?? BUILTIN_PRESET_IMAGES[kindId]?.[0]?.image ?? "");

  const [resourcePool, setResourcePool] = useState("");
  const [queue, setQueue] = useState(() => cloneFrom?.queue ?? "");
  const [instanceType, setInstanceType] = useState(() => cloneFrom?.instanceType ?? "");

  const [volumes, setVolumes] = useState<VolumeRow[]>(() => cloneFrom?.volumes ?? []);
  const [envRows, setEnvRows] = useState<EnvRow[]>(() => cloneFrom?.envRows ?? []);
  const [showAdvanced, setShowAdvanced] = useState(() =>
    Boolean(
      cloneFrom?.dockerEnabled ||
        cloneFrom?.autoWake ||
        cloneFrom?.suspend ||
        cloneFrom?.queue ||
        cloneFrom?.kubernetesAccessSA ||
        cloneFrom?.sshAllowAgentForwarding ||
        cloneFrom?.sshAllowReversePortForwarding ||
        cloneFrom?.sshAllowLocalPortForwarding === false ||
        cloneFrom?.retainOnFailureSeconds ||
        cloneFrom?.autoscalingEnabled ||
        cloneFrom?.headlessService ||
        (cloneFrom?.rdmaMode && cloneFrom.rdmaMode !== "auto"),
    ),
  );

  // DevBox specific (`devbox.scclabs.dev/v1alpha1` v0.17+)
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
  const [sshAllowLocalPortForwarding, setSshAllowLocalPortForwarding] = useState(
    () => cloneFrom?.sshAllowLocalPortForwarding ?? true,
  );
  const [sshAllowAgentForwarding, setSshAllowAgentForwarding] = useState(
    () => cloneFrom?.sshAllowAgentForwarding ?? false,
  );
  const [sshAllowReversePortForwarding, setSshAllowReversePortForwarding] = useState(
    () => cloneFrom?.sshAllowReversePortForwarding ?? false,
  );
  const [kubernetesAccessSA, setKubernetesAccessSA] = useState(
    () => cloneFrom?.kubernetesAccessSA ?? "",
  );
  const [extraPortsText, setExtraPortsText] = useState(() => cloneFrom?.extraPortsText ?? "8888");
  const [suspend, setSuspend] = useState(() => cloneFrom?.suspend ?? false);
  const [devboxCommandText, setDevboxCommandText] = useState(() => cloneFrom?.devboxCommandText ?? "");

  // TrainTask specific (`training.scclabs.dev/v1alpha1` v0.13+)
  const [workers, setWorkers] = useState(() => cloneFrom?.workers ?? "1");
  const [trainFramework, setTrainFramework] = useState<TrainPresetMode>(
    () => cloneFrom?.trainFramework ?? "PyTorch",
  );
  const [commandText, setCommandText] = useState(
    () =>
      cloneFrom?.commandText ??
      'torchrun --nnodes="${PET_NNODES}" --nproc_per_node="${PET_NPROC_PER_NODE}" --node_rank="${PET_NODE_RANK}" --master_addr="${PET_MASTER_ADDR}" --master_port="${PET_MASTER_PORT}" train.py',
  );
  const [workingDir, setWorkingDir] = useState(() => cloneFrom?.workingDir ?? "");
  const [rdmaMode, setRdmaMode] = useState<"auto" | "true" | "false">(() => cloneFrom?.rdmaMode ?? "auto");
  const [autoRestart, setAutoRestart] = useState(() => cloneFrom?.autoRestart ?? true);
  const [maxRestarts, setMaxRestarts] = useState(() => cloneFrom?.maxRestarts ?? "10");
  const [maxRuntimeSeconds, setMaxRuntimeSeconds] = useState(() => cloneFrom?.maxRuntimeSeconds ?? "");
  const [retainOnFailureSeconds, setRetainOnFailureSeconds] = useState(
    () => cloneFrom?.retainOnFailureSeconds ?? "",
  );
  const [checkpointDir, setCheckpointDir] = useState(() => cloneFrom?.checkpointDir ?? "");
  const [checkpointPreStopCommand, setCheckpointPreStopCommand] = useState(
    () => cloneFrom?.checkpointPreStopCommand ?? "",
  );

  // InferenceDeployment specific (`inference.scclabs.dev/v1alpha1` v0.10+)
  const [modelSource, setModelSource] = useState<InferenceModelSourceKind>(
    () => cloneFrom?.modelSource ?? "none",
  );
  const [modelRefName, setModelRefName] = useState(() => cloneFrom?.modelRefName ?? "");
  const [modelSubPath, setModelSubPath] = useState(() => cloneFrom?.modelSubPath ?? "");
  const [modelMountPath, setModelMountPath] = useState(() => cloneFrom?.modelMountPath ?? "/models");
  const [replicas, setReplicas] = useState(() => cloneFrom?.replicas ?? "1");
  const [groupSize, setGroupSize] = useState(() => cloneFrom?.groupSize ?? "2");
  const [prefillReplicas, setPrefillReplicas] = useState(() => cloneFrom?.prefillReplicas ?? "1");
  const [decodeReplicas, setDecodeReplicas] = useState(() => cloneFrom?.decodeReplicas ?? "1");
  const [servingPortsText, setServingPortsText] = useState(() => cloneFrom?.servingPortsText ?? "8000");
  const [inferArgsText, setInferArgsText] = useState(
    () => cloneFrom?.inferArgsText ?? "--model=/models",
  );
  const [workerScript, setWorkerScript] = useState(() => cloneFrom?.workerScript ?? "");
  const [topologyMode, setTopologyMode] = useState<InferenceTopologyMode>(
    () => cloneFrom?.topologyMode ?? "SingleNode",
  );
  const [exposeEnabled, setExposeEnabled] = useState(() => cloneFrom?.exposeEnabled ?? false);
  const [exposeModelNamesText, setExposeModelNamesText] = useState(
    () => cloneFrom?.exposeModelNamesText ?? "",
  );
  const [exposeHostnamesText, setExposeHostnamesText] = useState(
    () => cloneFrom?.exposeHostnamesText ?? "",
  );
  const [eppEnabled, setEppEnabled] = useState(() => cloneFrom?.eppEnabled ?? false);
  const [eppReplicas, setEppReplicas] = useState(() => cloneFrom?.eppReplicas ?? "1");
  const [headlessService, setHeadlessService] = useState(() => cloneFrom?.headlessService ?? false);
  const [autoscaleEnabled, setAutoscaleEnabled] = useState(() => cloneFrom?.autoscalingEnabled ?? false);
  const [minReplicas, setMinReplicas] = useState(() => cloneFrom?.minReplicas ?? "1");
  const [maxReplicas, setMaxReplicas] = useState(() => cloneFrom?.maxReplicas ?? "4");
  const [queueDepthThreshold, setQueueDepthThreshold] = useState(
    () => cloneFrom?.queueDepthThreshold ?? "10",
  );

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
  const datasetsEnabled = isClusterFeatureEnabled("datasets", clusterCaps);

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
      kindId !== "devboxes" && datasetsEnabled && isAdmin
        ? safe(listFull("clusterdatasets", undefined, undefined, cl), [])
        : Promise.resolve([]),
      kindId !== "devboxes" && datasetsEnabled && scope
        ? safe(listFull("datasets", scope, undefined, cl), [])
        : Promise.resolve([]),
    ]).then(([wsObj, rawFlavors, rawPVCs, rawBuilds, rawClusterModels, rawNsModels, rawTemplates, scs, rawClusterDatasets, rawNsDatasets]) => {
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
        new Set(
          [
            ...rawClusterModels.map((x) => metaOf(x).name),
            ...rawNsModels.map((x) => metaOf(x).name),
          ].filter(Boolean),
        ),
      );
      const datasetNames = Array.from(
        new Set(
          [
            ...rawClusterDatasets.map((x) => metaOf(x).name),
            ...rawNsDatasets.map((x) => metaOf(x).name),
          ].filter(Boolean),
        ),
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
        clusterdatasets: datasetNames,
      });
      setLoadingLookups(false);
    });

    return () => {
      live = false;
    };
  }, [kindId, scope, targetCluster, isAdmin, imageBuildsEnabled, modelsEnabled, datasetsEnabled, fleet.workspaceSummary]);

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
        sshAllowLocalPortForwarding,
        sshAllowAgentForwarding,
        sshAllowReversePortForwarding,
        kubernetesAccessSA,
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

    if (kindId === "traintasks") {
      return buildTrainTaskPayload({
        zh,
        name: trimmedName,
        workspace: ws,
        description: displayName,
        image,
        instanceType,
        queue,
        workers,
        presetMode: trainFramework,
        script: commandText,
        workingDir,
        rdmaMode,
        suspend,
        autoRestart,
        maxRestarts,
        maxRuntimeSeconds,
        retainOnFailureSeconds,
        checkpointDir,
        preStopCommand: checkpointPreStopCommand,
        envRows,
        volumes,
      });
    }

    return buildInferenceDeploymentPayload({
      zh,
      name: trimmedName,
      workspace: ws,
      image,
      instanceType,
      queue,
      topologyMode,
      replicas,
      groupSize,
      prefillReplicas,
      decodeReplicas,
      servingPortsText,
      args: parseArgv(inferArgsText.trim()),
      workerScript,
      modelSource,
      modelRefName,
      modelSubPath,
      modelMountPath,
      exposeEnabled,
      exposeModelNames: exposeModelNamesText
        .split(/[,\n]+/)
        .map((s) => s.trim())
        .filter(Boolean),
      exposeHostnames: exposeHostnamesText
        .split(/[,\n]+/)
        .map((s) => s.trim())
        .filter(Boolean),
      eppEnabled,
      eppReplicas,
      headlessService,
      autoscaleEnabled,
      minReplicas,
      maxReplicas,
      queueDepthThreshold,
      suspend,
      envRows,
      volumes,
    });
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
          ? "创建推理部署 (InferenceDeployment)"
          : "Create InferenceDeployment";

  const submitLabel =
    kindId === "inferencedeployments"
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
    setInferArgsText(preset.args);
    setImageMode("url");
    setImage(preset.imageHint);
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
      items.push({ label: zh ? "拓扑" : "Topology", value: topologyMode });
      items.push({
        label: zh ? "副本" : "Replicas",
        value:
          topologyMode === "Disaggregated"
            ? `P:${prefillReplicas || "1"} / D:${decodeReplicas || "1"}`
            : topologyMode === "MultiNode"
              ? `${replicas || "1"}×${groupSize || "2"}n`
              : replicas || "1",
      });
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
    topologyMode,
    replicas,
    groupSize,
    prefillReplicas,
    decodeReplicas,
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
      <FormRow
        label={zh ? "名称" : "Name"}
        required
        error={nameError}
        hint={
          zh
            ? "1–63 位小写字母、数字或短横线，需以字母或数字开头和结尾"
            : "1–63 lowercase alphanumeric characters or '-', starting/ending with alphanumeric"
        }
      >
        <Input
          type="text"
          className="max-w-[560px] font-mono"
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
      </FormRow>

      {showWorkspacePicker ? (
        <FormRow
          label={zh ? "目标工作空间" : "Target Workspace"}
          required
          hint={
            zh
              ? "当前左上角为「全部工作空间」，请指定本次创建的目标空间"
              : 'Top-left scope is "All workspaces"; select the target workspace for this resource'
          }
        >
          {workspaces.length > 0 ? (
            <NativeSelect
              className="w-full max-w-[340px]"
              value={targetWs}
              disabled={busy}
              onChange={(e) => setManualWs(e.target.value)}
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
            <Input
              type="text"
              className="max-w-[340px]"
              value={targetWs}
              disabled={busy}
              placeholder="workspace-name"
              onChange={(e) => setManualWs(e.target.value)}
            />
          )}
        </FormRow>
      ) : null}

      {kindId !== "inferencedeployments" ? (
        <FormRow
          label={
            kindId === "traintasks" ? (zh ? "任务描述" : "Description") : zh ? "显示名称" : "Display Name"
          }
        >
          <Input
            type="text"
            className="max-w-[560px]"
            value={displayName}
            disabled={busy}
            placeholder={
              kindId === "devboxes"
                ? zh
                  ? "选填，例如：Qwen3 在线调试环境"
                  : "Optional, e.g. Qwen3 Debug DevBox"
                : zh
                  ? "选填（最多 200 字），例如：Qwen3-32B SFT 分布式训练"
                  : "Optional note (<= 200 chars), e.g. Qwen3-32B SFT Run"
            }
            onChange={(e) => setDisplayName(e.target.value)}
          />
        </FormRow>
      ) : null}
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
            {targetWs ? (
              <Badge variant="secondary" className="font-mono text-[11px]">
                {zh ? "工作空间：" : "Workspace: "}
                {targetWs}
              </Badge>
            ) : null}
            {loadingLookups ? (
              <span className="text-xs text-muted-foreground">
                {zh ? "正在同步集群规格与库存…" : "Loading cluster inventory…"}
              </span>
            ) : null}
          </>
        }
      />

      <PageBody className="mx-auto w-full max-w-6xl">
        {cloneFrom ? (
          <Notice
            kind="info"
            message={
              cloneFrom.sourceName
                ? zh
                  ? `正在基于「${cloneFrom.sourceName}」克隆新建 — 已自动带入镜像、规格、环境变量与挂载配置，微调后即可提交。`
                  : `Cloning from "${cloneFrom.sourceName}" — image, flavor, env vars, and mounts are pre-filled; tweak any field and launch.`
                : cloneFrom.volumes && cloneFrom.volumes.length > 0
                  ? zh
                    ? `已自动预填持久卷「${cloneFrom.volumes[0].name}」挂载配置（${cloneFrom.volumes[0].mountPath}），填写名称和规格后即可启动。`
                    : `Pre-filled PVC "${cloneFrom.volumes[0].name}" mount (${cloneFrom.volumes[0].mountPath}); enter a name and launch.`
                  : zh
                    ? "已预填配置草稿，确认后即可提交。"
                    : "Pre-filled draft configuration; review and launch."
            }
          />
        ) : null}
        {kindId === "devboxes" ? (
          <>
            <FormSection title={zh ? "基础信息" : "Basic Information"}>
              {basicInfoFields}
            </FormSection>

            <FormSection title={zh ? "算力与系统盘配置" : "Compute & Root Disk"}>
              {instanceTypeSelector}
              <FormRow label={zh ? "系统盘容量" : "Root Disk Size"} required>
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    type="number"
                    min={20}
                    max={4096}
                    className="w-[120px] font-mono"
                    value={systemDiskGiB}
                    disabled={busy}
                    onChange={(e) => setSystemDiskGiB(e.target.value)}
                  />
                  <span className="text-xs text-muted-foreground">GiB</span>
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
              </FormRow>
              {storageClasses.length > 0 ? (
                <FormRow label={zh ? "系统盘存储类（可选）" : "Root Disk StorageClass"}>
                  <NativeSelect
                    className="w-full max-w-[340px]"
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
                </FormRow>
              ) : null}
            </FormSection>

            <FormSection title={zh ? "镜像与启动环境" : "Image & Environment"}>
              {devboxTemplates.length > 0 ? (
                <FormRow label={zh ? "DevBox 模板（可选）" : "DevBoxTemplate (optional)"}>
                  <NativeSelect
                    className="w-full max-w-[340px]"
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
                </FormRow>
              ) : null}
              {imagePicker}
              {envEditor}
              <FormRow label={zh ? "入口命令（可选）" : "Entry command (optional)"}>
                <Textarea
                  className="max-w-[560px] font-mono text-xs"
                  rows={2}
                  value={devboxCommandText}
                  placeholder="jupyter lab --ip=0.0.0.0 --port=8888 --no-browser"
                  onChange={(e) => setDevboxCommandText(e.target.value)}
                />
              </FormRow>
            </FormSection>

            <FormSection title={zh ? "SSH 接入、开放端口与闲置策略" : "SSH, Ports & Idle Policy"}>
              <FormRow label={zh ? "SSH 公钥" : "SSH Public Keys"}>
                <Textarea
                  className="max-w-[560px] font-mono text-xs"
                  rows={2}
                  value={sshPublicKeysText}
                  placeholder="ssh-ed25519 AAAA... user@host"
                  onChange={(e) => setSshPublicKeysText(e.target.value)}
                />
                {savedVaultKeys.length > 0 || sshPublicKeysText.trim() ? (
                  <div className="flex flex-wrap items-center gap-2.5 pt-0.5">
                    {savedVaultKeys.length > 0 && !cloneFrom?.sourceName ? (
                      <span className="text-xs text-muted-foreground">
                        {zh
                          ? `已自动填充您在「全局配置」保存的 ${savedVaultKeys.length} 条个人公钥`
                          : `Auto-filled ${savedVaultKeys.length} saved key(s) from Global Config`}
                      </span>
                    ) : null}
                    {sshPublicKeysText.trim() ? (
                      <Button
                        variant="link"
                        size="sm"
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
                      </Button>
                    ) : null}
                  </div>
                ) : null}
              </FormRow>

              <FormRow label={zh ? "开放端口" : "Exposed Ports"}>
                <div className="flex flex-wrap items-center gap-1.5">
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
                <Input
                  type="text"
                  className="max-w-[340px] font-mono"
                  value={extraPortsText}
                  placeholder="8888, 6006"
                  onChange={(e) => setExtraPortsText(e.target.value)}
                />
              </FormRow>

              <FormRow label={zh ? "闲置自动关机" : "Idle Auto-Shutdown"}>
                <NativeSelect
                  className="w-full max-w-[340px]"
                  value={idleShutdownMinutes}
                  onChange={(e) => setIdleShutdownMinutes(e.target.value)}
                >
                  <option value="30">{zh ? "30 分钟无活跃自动关机" : "30 minutes idle"}</option>
                  <option value="60">{zh ? "60 分钟无活跃自动关机" : "60 minutes idle"}</option>
                  <option value="120">{zh ? "120 分钟无活跃自动关机" : "120 minutes idle"}</option>
                  <option value="240">{zh ? "240 分钟无活跃自动关机" : "240 minutes idle"}</option>
                  <option value="0">{zh ? "不自动关机" : "Never auto-shutdown"}</option>
                </NativeSelect>
              </FormRow>
            </FormSection>

            {volumesSection}

            <FormSection
              title={zh ? "高级选项" : "Advanced Options"}
              actions={
                <Button variant="ghost" size="sm" onClick={() => setShowAdvanced((v) => !v)}>
                  {showAdvanced ? (zh ? "收起" : "Hide") : zh ? "展开" : "Expand"}
                </Button>
              }
            >
              {showAdvanced ? (
                <>
                  {poolAndQueueSelector}
                  <FormRow label={zh ? "容器内 Docker (docker-nri)" : "In-Container Docker"}>
                    <div className="flex flex-wrap items-center gap-2.5 pt-1">
                      <label className="inline-flex cursor-pointer items-center gap-2 text-[13px] text-foreground">
                        <Checkbox
                          checked={dockerEnabled}
                          onCheckedChange={(checked) => setDockerEnabled(Boolean(checked))}
                        />
                        <span>{zh ? "启用沙箱化专属 Docker Engine" : "Enable sandboxed Docker Engine"}</span>
                      </label>
                      {dockerEnabled ? (
                        <div className="inline-flex items-center gap-2">
                          <Input
                            type="number"
                            min={20}
                            max={4096}
                            className="w-[100px] font-mono"
                            value={dockerDataDiskGiB}
                            onChange={(e) => setDockerDataDiskGiB(e.target.value)}
                          />
                          <span className="text-xs text-muted-foreground">GiB (dataDisk)</span>
                        </div>
                      ) : null}
                    </div>
                  </FormRow>
                  <FormRow label={zh ? "访问自动唤醒 (autoWake)" : "Access Auto-Wake"}>
                    <label className="inline-flex cursor-pointer items-center gap-2 pt-1 text-[13px] text-foreground">
                      <Checkbox
                        checked={autoWake}
                        onCheckedChange={(checked) => setAutoWake(Boolean(checked))}
                      />
                      <span>{zh ? "关机状态下收到 SSH/Web 访问时自动唤醒" : "Automatically wake when accessed while stopped"}</span>
                    </label>
                  </FormRow>
                  <FormRow label={zh ? "SSH 转发策略 (v0.17)" : "SSH Forwarding"}>
                    <div className="flex flex-wrap items-center gap-4 pt-1">
                      <label className="inline-flex cursor-pointer items-center gap-2 text-[13px] text-foreground">
                        <Checkbox
                          checked={sshAllowLocalPortForwarding}
                          onCheckedChange={(checked) => setSshAllowLocalPortForwarding(Boolean(checked))}
                        />
                        <span>{zh ? "本地端口转发 (-L)" : "Local port forwarding (-L)"}</span>
                      </label>
                      <label className="inline-flex cursor-pointer items-center gap-2 text-[13px] text-foreground">
                        <Checkbox
                          checked={sshAllowAgentForwarding}
                          onCheckedChange={(checked) => setSshAllowAgentForwarding(Boolean(checked))}
                        />
                        <span>{zh ? "Agent 转发 (-A)" : "Agent forwarding (-A)"}</span>
                      </label>
                      <label className="inline-flex cursor-pointer items-center gap-2 text-[13px] text-foreground">
                        <Checkbox
                          checked={sshAllowReversePortForwarding}
                          onCheckedChange={(checked) => setSshAllowReversePortForwarding(Boolean(checked))}
                        />
                        <span>{zh ? "反向转发 (-R)" : "Reverse forwarding (-R)"}</span>
                      </label>
                    </div>
                  </FormRow>
                  <FormRow
                    label={zh ? "命名空间 K8s API 访问 (kubernetesAccess)" : "Kubernetes API Access"}
                    hint={
                      zh
                        ? "可选：填写命名空间内非 default 的 ServiceAccount（如 ws-agent-view / ws-agent-runner），以短效 Projected Token 挂载只读 kubeconfig。"
                        : "Optional non-default ServiceAccount (e.g. ws-agent-view / ws-agent-runner) mounted via short-lived projected token."
                    }
                  >
                    <Input
                      type="text"
                      className="max-w-[340px] font-mono"
                      value={kubernetesAccessSA}
                      placeholder="ws-agent-view"
                      onChange={(e) => setKubernetesAccessSA(e.target.value)}
                    />
                  </FormRow>
                  <FormRow label={zh ? "创建后暂不启动" : "Start Stopped"}>
                    <label className="inline-flex cursor-pointer items-center gap-2 pt-1 text-[13px] text-foreground">
                      <Checkbox
                        checked={suspend}
                        onCheckedChange={(checked) => setSuspend(Boolean(checked))}
                      />
                      <span>
                        {zh ? "创建为 Stopped 状态，稍后手动开机" : "Create with desiredState=Stopped"}
                      </span>
                    </label>
                  </FormRow>
                </>
              ) : null}
            </FormSection>
          </>
        ) : kindId === "traintasks" ? (
          <>
            <FormSection title={zh ? "基础信息" : "Basic Information"}>
              {basicInfoFields}
            </FormSection>

            <FormSection title={zh ? "分布式算力配置" : "Compute & Distribution"}>
              {instanceTypeSelector}
              <FormRow label={zh ? "Worker 节点数" : "Workers"} required>
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    type="number"
                    min={1}
                    max={256}
                    className="w-[120px] font-mono"
                    value={workers}
                    disabled={busy}
                    onChange={(e) => setWorkers(e.target.value)}
                  />
                  <span className="text-xs text-muted-foreground">{zh ? "节点" : "nodes"}</span>
                  {["1", "2", "4", "8"].map((cnt) => (
                    <button
                      key={cnt}
                      type="button"
                      className={`ve-chip-btn ${workers === cnt ? "active" : ""}`.trim()}
                      onClick={() => setWorkers(cnt)}
                    >
                      {cnt} {zh ? "节点" : cnt === "1" ? "node" : "nodes"}
                    </button>
                  ))}
                </div>
              </FormRow>
              <FormRow label={zh ? "拓扑与通信预设" : "Topology Preset"}>
                <div className="ve-pill-group">
                  {(["PyTorch", "Ray", "MPI", "Plain"] as const).map((fw) => (
                    <button
                      key={fw}
                      type="button"
                      className={`ve-pill-btn ${trainFramework === fw ? "active" : ""}`.trim()}
                      onClick={() => setTrainFramework(fw)}
                    >
                      <span>{fw}</span>
                    </button>
                  ))}
                </div>
              </FormRow>
            </FormSection>

            <FormSection title={zh ? "镜像与启动环境" : "Image & Environment"}>
              {imagePicker}
              {envEditor}
              <FormRow
                label={zh ? "启动脚本 (roles[].script)" : "Startup Script (roles[].script)"}
                required
                hint={
                  zh
                    ? "以 POSIX Shell 执行；默认 rendezvousScope=Task 自动注入 PET_*、NNODES、NODE_RANK、MASTER_ADDR、MASTER_PORT、RUN_ID。MPI 模式自动生成 hostfile 与内置纯 Go sshd。"
                    : "Runs in POSIX sh; auto-injects PET_*, NNODES, NODE_RANK, MASTER_ADDR, MASTER_PORT, RUN_ID. MPI mode auto-generates hostfile and built-in Go sshd."
                }
              >
                <div className="flex flex-wrap items-center gap-1.5">
                  {TRAIN_SCRIPT_PRESETS.map((preset) => {
                    const active =
                      trainFramework === preset.framework &&
                      commandText.trim() === preset.command.trim();
                    return (
                      <button
                        key={preset.id}
                        type="button"
                        className={`ve-chip-btn ${active ? "active" : ""}`.trim()}
                        onClick={() => {
                          setTrainFramework(preset.framework);
                          setCommandText(preset.command);
                        }}
                      >
                        {zh ? preset.labelZh : preset.labelEn}
                      </button>
                    );
                  })}
                </div>
                <Textarea
                  className="max-w-[560px] font-mono text-xs"
                  rows={3}
                  value={commandText}
                  disabled={busy}
                  onChange={(e) => setCommandText(e.target.value)}
                />
              </FormRow>
              <FormRow label={zh ? "工作目录（可选）" : "Working Dir"}>
                <Input
                  type="text"
                  className="max-w-[340px] font-mono"
                  value={workingDir}
                  disabled={busy}
                  placeholder="/workspace"
                  onChange={(e) => setWorkingDir(e.target.value)}
                />
              </FormRow>
            </FormSection>

            <FormSection title={zh ? "容错与 Checkpoint" : "Fault Tolerance & Checkpoints"}>
              <FormRow label={zh ? "自动故障重启" : "Auto Restart"}>
                <div className="flex flex-wrap items-center gap-2.5 pt-1">
                  <label className="inline-flex cursor-pointer items-center gap-2 text-[13px] text-foreground">
                    <Checkbox
                      checked={autoRestart}
                      onCheckedChange={(checked) => setAutoRestart(Boolean(checked))}
                    />
                    <span>{zh ? "开启异常自动续训" : "Restart automatically on failure"}</span>
                  </label>
                  {autoRestart ? (
                    <div className="inline-flex items-center gap-2">
                      <Input
                        type="number"
                        min={0}
                        max={100}
                        className="w-[90px] font-mono"
                        value={maxRestarts}
                        onChange={(e) => setMaxRestarts(e.target.value)}
                      />
                      <span className="text-xs text-muted-foreground">
                        {zh ? "最大重启预算 (0–100)" : "maxRestarts"}
                      </span>
                    </div>
                  ) : null}
                </div>
              </FormRow>
              <FormRow
                label={zh ? "Checkpoint 目录（可选）" : "Checkpoint Dir"}
                hint={
                  zh
                    ? "平台自动注入 CHECKPOINT_DIR 环境变量；本地路径需位于下方可写 PVC (spec.volumes) 下，亦支持 s3:///oss:///gs:// URI。"
                    : "Injected as CHECKPOINT_DIR; local paths must reside under a writable PVC in spec.volumes (or use s3:///oss:///gs:// URI)."
                }
              >
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    type="text"
                    className="max-w-[340px] font-mono"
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
                          className={`ve-chip-btn ${checkpointDir.trim() === suggested ? "active" : ""}`.trim()}
                          onClick={() => setCheckpointDir(suggested)}
                        >
                          {suggested}
                        </button>
                      );
                    })}
                </div>
              </FormRow>
              <FormRow
                label={zh ? "停机前刷盘脚本 (preStopCommand)" : "Pre-Stop Command"}
                hint={
                  zh
                    ? "可选：kubelet preStop 钩子命令（spec.preStopCommand），抢占/停机前自动提升宽限期至 120s。"
                    : "Optional top-level spec.preStopCommand executed by kubelet preStop hook (extends grace period to 120s)."
                }
              >
                <Input
                  type="text"
                  className="max-w-[560px] font-mono"
                  value={checkpointPreStopCommand}
                  placeholder="kill -USR1 1 && sleep 10"
                  onChange={(e) => setCheckpointPreStopCommand(e.target.value)}
                />
              </FormRow>
            </FormSection>

            {volumesSection}

            <FormSection
              title={zh ? "高级选项" : "Advanced Options"}
              actions={
                <Button variant="ghost" size="sm" onClick={() => setShowAdvanced((v) => !v)}>
                  {showAdvanced ? (zh ? "收起" : "Hide") : zh ? "展开" : "Expand"}
                </Button>
              }
            >
              {showAdvanced ? (
                <>
                  {poolAndQueueSelector}
                  <FormRow label={zh ? "RDMA 网络" : "RDMA Network"}>
                    <NativeSelect
                      className="w-full max-w-[340px]"
                      value={rdmaMode}
                      onChange={(e) => setRdmaMode(e.target.value as "auto" | "true" | "false")}
                    >
                      <option value="auto">{zh ? "自动（按集群配置）" : "Auto (cluster default)"}</option>
                      <option value="true">{zh ? "强制启用 (rdma=true)" : "Force On (rdma=true)"}</option>
                      <option value="false">{zh ? "显式关闭 (rdma=false)" : "Force Off (rdma=false)"}</option>
                    </NativeSelect>
                  </FormRow>
                  <FormRow label={zh ? "最大运行时长 (秒)" : "Max Runtime (s)"}>
                    <Input
                      type="number"
                      min={60}
                      max={2592000}
                      className="w-[180px] font-mono"
                      value={maxRuntimeSeconds}
                      placeholder={zh ? "默认 604800 (7天)" : "Default 604800 (7d)"}
                      onChange={(e) => setMaxRuntimeSeconds(e.target.value)}
                    />
                  </FormRow>
                  <FormRow
                    label={zh ? "失败保留现场 (秒)" : "Debug Hold on Failure (s)"}
                    hint={
                      zh
                        ? "可选：spec.debug.retainOnFailureSeconds，失败后保留 Pod 以便 :exec 排查。"
                        : "Optional spec.debug.retainOnFailureSeconds to hold failed Pods for :exec inspection."
                    }
                  >
                    <Input
                      type="number"
                      min={0}
                      max={86400}
                      className="w-[180px] font-mono"
                      value={retainOnFailureSeconds}
                      placeholder="1800"
                      onChange={(e) => setRetainOnFailureSeconds(e.target.value)}
                    />
                  </FormRow>
                  <FormRow label={zh ? "创建为挂起状态" : "Suspend"}>
                    <label className="inline-flex cursor-pointer items-center gap-2 pt-1 text-[13px] text-foreground">
                      <Checkbox
                        checked={suspend}
                        onCheckedChange={(checked) => setSuspend(Boolean(checked))}
                      />
                      <span>{zh ? "暂不调度，稍后手动恢复运行" : "Create with spec.suspend=true"}</span>
                    </label>
                  </FormRow>
                </>
              ) : null}
            </FormSection>
          </>
        ) : (
          <>
            <FormSection title={zh ? "基础信息" : "Basic Information"}>
              {basicInfoFields}
              <FormRow
                label={zh ? "主服务端口 (servingPorts)" : "Serving Ports"}
                required
                hint={
                  zh
                    ? "逗号分隔端口列表，自动同步至主 Service 与 InferencePool targetPorts（默认 8000）。"
                    : "Comma-separated ports wired to primary Service and InferencePool targetPorts (default 8000)."
                }
              >
                <Input
                  type="text"
                  className="max-w-[240px] font-mono"
                  value={servingPortsText}
                  disabled={busy}
                  placeholder="8000"
                  onChange={(e) => setServingPortsText(e.target.value)}
                />
              </FormRow>
            </FormSection>

            <FormSection title={zh ? "角色拓扑与算力规格 (spec.roles[])" : "Roles Topology & Compute"}>
              {instanceTypeSelector}
              <FormRow label={zh ? "拓扑模式与副本数" : "Topology & Replicas"} required>
                <div className="flex flex-wrap items-center gap-2">
                  <NativeSelect
                    className="w-[195px]"
                    value={topologyMode}
                    onChange={(e) => setTopologyMode(e.target.value as InferenceTopologyMode)}
                  >
                    <option value="SingleNode">SingleNode (Deployment)</option>
                    <option value="MultiNode">MultiNode (LWS)</option>
                    <option value="Disaggregated">Disaggregated (PD)</option>
                  </NativeSelect>
                  {topologyMode === "Disaggregated" ? (
                    <>
                      <span className="text-xs text-muted-foreground">Prefill:</span>
                      <Input
                        type="number"
                        min={1}
                        max={64}
                        className="w-[80px] font-mono"
                        value={prefillReplicas}
                        onChange={(e) => setPrefillReplicas(e.target.value)}
                      />
                      <span className="text-xs text-muted-foreground">Decode:</span>
                      <Input
                        type="number"
                        min={1}
                        max={64}
                        className="w-[80px] font-mono"
                        value={decodeReplicas}
                        onChange={(e) => setDecodeReplicas(e.target.value)}
                      />
                    </>
                  ) : (
                    <>
                      <span className="text-xs text-muted-foreground">{zh ? "副本:" : "Replicas:"}</span>
                      <Input
                        type="number"
                        min={1}
                        max={64}
                        className="w-[90px] font-mono"
                        value={replicas}
                        onChange={(e) => setReplicas(e.target.value)}
                      />
                    </>
                  )}
                  {topologyMode === "MultiNode" ? (
                    <>
                      <span className="text-xs text-muted-foreground">
                        {zh ? "每组节点 (groupSize):" : "groupSize:"}
                      </span>
                      <Input
                        type="number"
                        min={2}
                        max={64}
                        className="w-[80px] font-mono"
                        value={groupSize}
                        onChange={(e) => setGroupSize(e.target.value)}
                      />
                    </>
                  ) : null}
                </div>
              </FormRow>
              {topologyMode === "MultiNode" ? (
                <FormRow
                  label={zh ? "Worker 节点启动脚本（可选）" : "Worker Script (optional)"}
                  hint={
                    zh
                      ? "LeaderWorkerSet 从节点（roles[].worker.script），可使用 ${LWS_LEADER_ADDRESS} 连接 Leader。"
                      : "Optional LWS worker pod script (roles[].worker.script); use ${LWS_LEADER_ADDRESS} to join leader."
                  }
                >
                  <Textarea
                    className="max-w-[560px] font-mono text-xs"
                    rows={2}
                    value={workerScript}
                    placeholder="ray start --address=${LWS_LEADER_ADDRESS}:6379 --block"
                    onChange={(e) => setWorkerScript(e.target.value)}
                  />
                </FormRow>
              ) : null}
            </FormSection>

            <FormSection title={zh ? "引擎镜像、模型权重与启动参数" : "Image, Model Weights & Args"}>
              {imagePicker}
              <FormRow label={zh ? "模型权重来源" : "Model Weights"}>
                <div className="flex flex-wrap items-center gap-2">
                  <NativeSelect
                    className="w-[185px]"
                    value={modelSource}
                    onChange={(e) => {
                      const next = e.target.value as InferenceModelSourceKind;
                      setModelSource(next);
                      if (next === "modeldock" && clusterModels[0]) setModelRefName(clusterModels[0]);
                      if (next === "pvc" && storageCatalog.persistentvolumeclaims?.[0]) {
                        setModelRefName(storageCatalog.persistentvolumeclaims[0]);
                      }
                      if (next === "oci") setModelRefName("");
                    }}
                  >
                    <option value="none">{zh ? "不单独挂载模型" : "None"}</option>
                    <option value="modeldock">{zh ? "ModelDock 模型 (注解注入)" : "ModelDock (podAnnotation)"}</option>
                    <option value="pvc">{zh ? "持久卷 PVC (spec.volumes)" : "Direct PVC (spec.volumes)"}</option>
                    <option value="oci">{zh ? "OCI ImageVolume 镜像卷" : "OCI ImageVolume"}</option>
                  </NativeSelect>

                  {modelSource !== "none" ? (
                    <>
                      {modelSource === "modeldock" && clusterModels.length > 0 ? (
                        <NativeSelect
                          className="w-full max-w-[280px]"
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
                          className="w-full max-w-[280px]"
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
                        <Input
                          type="text"
                          className="w-[260px] font-mono"
                          value={modelRefName}
                          placeholder={
                            modelSource === "pvc"
                              ? "model-weights-pvc"
                              : modelSource === "oci"
                                ? "ghcr.io/models/qwen3-32b:fp8"
                                : "qwen3-32b"
                          }
                          onChange={(e) => setModelRefName(e.target.value)}
                        />
                      )}
                      {modelSource === "pvc" ? (
                        <Input
                          type="text"
                          className="w-[130px] font-mono"
                          value={modelSubPath}
                          placeholder="subPath"
                          onChange={(e) => setModelSubPath(e.target.value)}
                        />
                      ) : null}
                      <Input
                        type="text"
                        className="w-[150px] font-mono"
                        value={modelMountPath}
                        placeholder="/models"
                        onChange={(e) => setModelMountPath(e.target.value)}
                      />
                    </>
                  ) : null}
                </div>
              </FormRow>
              <FormRow label={zh ? "启动参数 (roles[].args)" : "Serving Args (roles[].args)"}>
                <div className="flex flex-wrap items-center gap-1.5 pb-0.5">
                  <span className="text-xs text-muted-foreground">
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
                <Input
                  type="text"
                  className="max-w-[560px] font-mono"
                  value={inferArgsText}
                  placeholder="--model=/models --served-model-name=qwen3-8b --max-model-len=8192"
                  onChange={(e) => setInferArgsText(e.target.value)}
                />
              </FormRow>
              {envEditor}
            </FormSection>

            <FormSection title={zh ? "网关路由暴露 (spec.expose) 与智能路由 (spec.epp)" : "Gateway Exposure & EPP"}>
              <FormRow label={zh ? "声明式 HTTPRoute 暴露" : "Declarative HTTPRoute"}>
                <label className="inline-flex cursor-pointer items-center gap-2 pt-1 text-[13px] text-foreground">
                  <Checkbox
                    checked={exposeEnabled}
                    onCheckedChange={(checked) => setExposeEnabled(Boolean(checked))}
                  />
                  <span>
                    {zh
                      ? "自动生成同命名空间 1:1 HTTPRoute 对外暴露推理服务"
                      : "Generate 1:1 namespace HTTPRoute (spec.expose)"}
                  </span>
                </label>
                {exposeEnabled ? (
                  <div className="mt-2 grid max-w-[560px] grid-cols-1 gap-2 sm:grid-cols-2">
                    <Input
                      type="text"
                      className="font-mono"
                      value={exposeModelNamesText}
                      placeholder={zh ? "模型名（逗号分隔，默认同部署名）" : "Model names (CSV)"}
                      onChange={(e) => setExposeModelNamesText(e.target.value)}
                    />
                    <Input
                      type="text"
                      className="font-mono"
                      value={exposeHostnamesText}
                      placeholder={zh ? "自定义域名（可选，逗号分隔）" : "Hostnames (optional CSV)"}
                      onChange={(e) => setExposeHostnamesText(e.target.value)}
                    />
                  </div>
                ) : null}
              </FormRow>

              <FormRow label={zh ? "GAIE / llm-d 智能路由 (EPP)" : "GAIE / llm-d EPP"}>
                <div className="flex flex-wrap items-center gap-3 pt-1">
                  <label className="inline-flex cursor-pointer items-center gap-2 text-[13px] text-foreground">
                    <Checkbox
                      checked={eppEnabled}
                      onCheckedChange={(checked) => setEppEnabled(Boolean(checked))}
                    />
                    <span>{zh ? "启用专属 InferencePool + EPP 智能调度" : "Enable InferencePool + Dedicated EPP"}</span>
                  </label>
                  {eppEnabled ? (
                    <div className="inline-flex items-center gap-2">
                      <span className="text-xs text-muted-foreground">{zh ? "EPP 副本:" : "EPP Replicas:"}</span>
                      <Input
                        type="number"
                        min={1}
                        max={8}
                        className="w-[75px] font-mono"
                        value={eppReplicas}
                        onChange={(e) => setEppReplicas(e.target.value)}
                      />
                    </div>
                  ) : null}
                </div>
              </FormRow>
            </FormSection>

            {volumesSection}

            <FormSection
              title={zh ? "高级选项" : "Advanced Options"}
              actions={
                <Button variant="ghost" size="sm" onClick={() => setShowAdvanced((v) => !v)}>
                  {showAdvanced ? (zh ? "收起" : "Hide") : zh ? "展开" : "Expand"}
                </Button>
              }
            >
              {showAdvanced ? (
                <>
                  {poolAndQueueSelector}
                  <FormRow label={zh ? "KEDA 弹性扩缩容 (roles[].autoscaling)" : "KEDA Autoscaling"}>
                    <label className="inline-flex cursor-pointer items-center gap-2 pt-1 text-[13px] text-foreground">
                      <Checkbox
                        checked={autoscaleEnabled}
                        onCheckedChange={(checked) => setAutoscaleEnabled(Boolean(checked))}
                      />
                      <span>{zh ? "基于 Prometheus 队列深度自动扩缩容" : "Enable Prometheus queue-depth scaling"}</span>
                    </label>
                    {autoscaleEnabled ? (
                      <div className="flex flex-wrap items-center gap-2 pt-1">
                        <Input
                          type="number"
                          min={0}
                          className="w-[80px] font-mono"
                          value={minReplicas}
                          title="minReplicas"
                          onChange={(e) => setMinReplicas(e.target.value)}
                        />
                        <span className="text-xs text-muted-foreground">~</span>
                        <Input
                          type="number"
                          min={1}
                          className="w-[80px] font-mono"
                          value={maxReplicas}
                          title="maxReplicas"
                          onChange={(e) => setMaxReplicas(e.target.value)}
                        />
                        <span className="text-xs text-muted-foreground">
                          {zh ? "队列深度阈值:" : "Queue depth:"}
                        </span>
                        <Input
                          type="number"
                          min={1}
                          className="w-[90px] font-mono"
                          value={queueDepthThreshold}
                          onChange={(e) => setQueueDepthThreshold(e.target.value)}
                        />
                      </div>
                    ) : null}
                  </FormRow>
                  <FormRow label="Headless Service">
                    <label className="inline-flex cursor-pointer items-center gap-2 pt-1 text-[13px] text-foreground">
                      <Checkbox
                        checked={headlessService}
                        onCheckedChange={(checked) => setHeadlessService(Boolean(checked))}
                      />
                      <span>
                        {zh
                          ? "生成 <name>-workers Headless Service（RL / 多角色直连）"
                          : "Create <name>-workers headless Service for direct pod discovery"}
                      </span>
                    </label>
                  </FormRow>
                  <FormRow label={zh ? "创建为暂停状态 (spec.suspend)" : "Start Suspended"}>
                    <label className="inline-flex cursor-pointer items-center gap-2 pt-1 text-[13px] text-foreground">
                      <Checkbox
                        checked={suspend}
                        onCheckedChange={(checked) => setSuspend(Boolean(checked))}
                      />
                      <span>
                        {zh ? "创建为 Stopped 状态（spec.suspend=true），稍后手动启动" : "Create with spec.suspend=true"}
                      </span>
                    </label>
                  </FormRow>
                </>
              ) : null}
            </FormSection>
          </>
        )}

        {formError ? <Notice kind="error" message={formError} /> : null}
        {submitMutation.error ? (
          <Notice
            kind="error"
            message={zh ? `创建 ${def.kind} 失败` : `Could not create ${def.kind}.`}
            hint={errorLine(submitMutation.error)}
          />
        ) : null}
      </PageBody>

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
