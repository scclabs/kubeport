import { useEffect, useMemo, useState } from "react";
import { ChevronLeftIcon } from "lucide-react";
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
import { Page, PageFooterBar, PageHeader } from "@/components/console/page";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { NativeSelect } from "@/components/ui/native-select";
import { useI18n } from "../i18n";
import { notify } from "../toast";
import { Notice } from "../ui";
import { errorLine, useMutation } from "../useMutation";
import type { Fleet } from "../viewprops";
import {
  buildCheckpointSpec,
  getPath,
  metaOf,
  parseArgv,
  poolMetrics,
  validateName,
  type ResourceDef,
} from "./definitions";
import {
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

export type { WorkloadKindId };

export function isFullPageWorkload(id: string): id is WorkloadKindId {
  return id === "devboxes" || id === "trainjobs" || id === "inferservices";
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
  const { tRes, locale } = useI18n();
  const zh = locale === "zh";
  const kindId = def.id as WorkloadKindId;
  const resTitle = tRes(def.id, def.kind);
  const workspaces = fleet.workspaces;

  const [formError, setFormError] = useState("");
  const [activeAnchor, setActiveAnchor] = useState("sec-env");

  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [targetWs, setTargetWs] = useState(() => workspace || workspaces[0] || "");
  const [displayName, setDisplayName] = useState("");
  const [owner, setOwner] = useState(() => fleet.whoami?.user || fleet.whoami?.principal || "");

  const [imageMode, setImageMode] = useState<ImageSourceMode>("preset");
  const [image, setImage] = useState("");

  const [resourcePool, setResourcePool] = useState("");
  const [queue, setQueue] = useState("");
  const [instanceType, setInstanceType] = useState("");
  const [priority, setPriority] = useState("");

  const [volumes, setVolumes] = useState<VolumeRow[]>([]);
  const [envRows, setEnvRows] = useState<EnvRow[]>([]);
  const [showAdvanced, setShowAdvanced] = useState(false);

  const [systemDiskGiB, setSystemDiskGiB] = useState("100");
  const [idleShutdownMinutes, setIdleShutdownMinutes] = useState("60");
  // One OpenSSH public key per line; the DevBox CRD has no key source of its
  // own, so SSH stays off until the operator pastes a key here.
  const [sshPublicKeysText, setSshPublicKeysText] = useState("");
  const [extraPortsText, setExtraPortsText] = useState("8888");
  const [suspend, setSuspend] = useState(false);
  // Optional entrypoint override for a DevBox; empty means the image's ENTRYPOINT.
  const [devboxCommandText, setDevboxCommandText] = useState("");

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
  }, [rawFleetPools, targetCluster, wsAllowedPools, kindId, zh]);

  useEffect(() => {
    if (!targetCluster && (defaultCluster || pools[0]?.cluster)) {
      setTargetCluster(defaultCluster || pools[0]?.cluster || "");
    }
    if (pools.length === 0) return;
    if (kindId === "devboxes") {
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

  const filteredModelVersions = useMemo(() => {
    if (!model) return modelVersions;
    const byModel = modelVersions.filter((mv) => !mv.model || mv.model === model);
    return byModel.length > 0 ? byModel : modelVersions;
  }, [model, modelVersions]);

  const endpointPath = v1CollectionPath(def.id, targetWs.trim() || "{workspace}");
  const nameError = nameTouched ? validateName(name, locale) : undefined;

  const buildPayload = (): { payload?: Record<string, unknown>; error?: string } => {
    const trimmedName = name.trim();
    const nErr = validateName(trimmedName, locale);
    if (nErr) return { error: nErr };
    const ws = targetWs.trim();
    if (!ws) return { error: zh ? "请选择工作空间。" : "Select a workspace." };
    // Every kind's CRD requires an image; fail here instead of at the API server.
    if (!image.trim()) {
      return { error: zh ? "请选择或输入容器镜像。" : "Select or enter a container image." };
    }
    if (kindId !== "devboxes") {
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

    // A DevBox has its own CRD contract (labels, nested rootDisk/lifecycle/
    // access, PVC-only volumes); build it separately instead of melding it
    // into the flat container payload the other kinds use.
    if (kindId === "devboxes") {
      const extraPorts = extraPortsText
        .split(",")
        .map((s) => Number(s.trim()))
        .filter((n) => Number.isInteger(n) && n > 0 && n <= 65535);
      const devbox = buildDevBoxPayload({
        zh,
        displayName,
        image,
        instanceType,
        queue,
        systemDiskGiB,
        idleShutdownMinutes,
        sshPublicKeys: sshPublicKeysText,
        extraPorts,
        suspend,
        env: envRows.map((row) => ({ name: row.key, value: row.value })),
        command: parseArgv(devboxCommandText.trim()),
        volumes: volumes
          .filter((v) => v.name.trim())
          .map((v) => ({ name: v.name, mountPath: v.mountPath, readOnly: v.readOnly })),
      });
      if (devbox.error || !devbox.payload) {
        return { error: devbox.error };
      }
      return { payload: { name: trimmedName, workspace: ws, ...devbox.payload } };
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

    // The CRDs model env as corev1.EnvVar, so this must be a list — a map is
    // rejected as an unknown field by the API server.
    const envList = envRows
      .filter((row) => row.key.trim())
      .map((row) => ({ name: row.key.trim(), value: row.value }));
    if (envList.length > 0) {
      payload.env = envList;
    }

    const cleanVolumes = volumes
      .filter((v) => v.name.trim())
      .map((v) => ({
        kind: v.kind,
        name: v.name.trim(),
        ...(v.mountPath.trim() ? { mountPath: v.mountPath.trim() } : {}),
        ...(v.subPath.trim() ? { subPath: v.subPath.trim() } : {}),
        ...(v.readOnly ? { readOnly: true } : {}),
      }));
    if (cleanVolumes.length > 0) {
      payload.volumes = cleanVolumes;
    }

    if (kindId === "trainjobs") {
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
      items.push({ label: zh ? "系统盘" : "System Disk", value: `${systemDiskGiB || "50"} GiB` });
      items.push({
        label: zh ? "闲置关机" : "Idle",
        value: Number(idleShutdownMinutes) > 0 ? `${idleShutdownMinutes}m` : zh ? "不关机" : "Never",
      });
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
    idleShutdownMinutes,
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

  const envEditor = (
    <WorkloadEnvEditor zh={zh} envRows={envRows} onChangeEnvRows={setEnvRows} />
  );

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
        <div className="ve-form-label">{zh ? "展示名称 / 描述" : "Display Name"}</div>
        <div className="ve-form-control">
          <input
            type="text"
            className="ve-input-wide"
            value={displayName}
            disabled={busy}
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
              disabled={busy}
              placeholder="user@org"
              onChange={(e) => setOwner(e.target.value)}
            />
          </div>
        </div>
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
            <Badge variant="outline" className="font-mono text-[11px]">
              POST {endpointPath}
              {targetCluster ? ` · cluster=${targetCluster}` : ""}
            </Badge>
            {loadingLookups ? (
              <span className="text-xs text-muted-foreground">
                {zh ? "正在同步集群资源与库存…" : "Loading cluster inventory…"}
              </span>
            ) : null}
          </>
        }
      />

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
                {basicInfoFields}
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "环境与算力配置" : "Environment & Compute"}</h3>
                {instanceTypeSelector}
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
                    <div className="field-hint">
                      {zh
                        ? "持久化 overlay 系统盘，支持单向扩容，关机或跨池改配后已安装依赖与代码完整保留。"
                        : "Persistent overlay system disk; grows online and survives stop/start or resize."}
                    </div>
                  </div>
                </div>
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "新建环境" : "New Environment"}</h3>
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
                    <div className="field-hint">
                      {zh
                        ? "留空则使用镜像自带的 ENTRYPOINT；填写后覆盖启动命令。"
                        : "Leave empty to keep the image ENTRYPOINT; otherwise it overrides the start command."}
                    </div>
                  </div>
                </div>
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">
                  {zh ? "访问配置与闲置策略" : "Access & Idle Policy"}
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
                    <div className="field-hint">
                      {zh
                        ? "每行一个 OpenSSH 公钥，填入后启用容器内 SSH 并经网关接入；留空则不启用。"
                        : "One OpenSSH public key per line enables in-container SSH via the gateway; leave empty to disable."}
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
                    <div className="field-hint">
                      {zh
                        ? "超时自动关机释放 GPU/CPU 算力与队列配额，系统盘与挂载卷数据完整保留。"
                        : "Releases compute quota on idle timeout while preserving disk and volume data."}
                    </div>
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
                  {imagePicker}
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
                  {envEditor}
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
                  {poolAndQueueSelector}
                  {instanceTypeSelector}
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

                {volumesSection}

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
                    <div className="ve-form-row">
                      <div className="ve-form-label">{zh ? "持久化卷与路径" : "Volume & Path"}</div>
                      <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                        {storageCatalog.sharedvolumes?.length ? (
                          <NativeSelect
                            style={{ width: 200 }}
                            value={ckptVolume}
                            onChange={(e) => setCkptVolume(e.target.value)}
                          >
                            <option value="">{zh ? "选择共享存储卷" : "Select volume"}</option>
                            {storageCatalog.sharedvolumes.map((v) => (
                              <option key={v} value={v}>
                                {v}
                              </option>
                            ))}
                          </NativeSelect>
                        ) : (
                          <input
                            type="text"
                            style={{ width: 180 }}
                            value={ckptVolume}
                            placeholder={zh ? "共享卷名称" : "SharedVolume name"}
                            onChange={(e) => setCkptVolume(e.target.value)}
                          />
                        )}
                        <input
                          type="text"
                          className="mono"
                          style={{ width: 200 }}
                          value={ckptPath}
                          placeholder="/mnt/ckpt"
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
                  {basicInfoFields}
                </section>
              </div>
            </div>
          ) : (
            <>
              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "服务基本信息与模型" : "Service & Model"}</h3>
                {basicInfoFields}
                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "挂载模型" : "Model"}</div>
                  <div className="ve-form-control row" style={{ gap: 10, flexWrap: "wrap" }}>
                    {models.length > 0 ? (
                      <NativeSelect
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
                      </NativeSelect>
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
                      <NativeSelect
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
                      </NativeSelect>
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
                {imagePicker}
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
                {envEditor}
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "部署与发布配置" : "Deployment & Rollout"}</h3>
                {poolAndQueueSelector}
                {instanceTypeSelector}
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
                        <NativeSelect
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
                        </NativeSelect>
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
                        <NativeSelect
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
                        </NativeSelect>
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
