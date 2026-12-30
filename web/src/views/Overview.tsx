import { useEffect, useMemo, useState } from "react";
import {
  ActivityIcon,
  ArrowRightIcon,
  BoxesIcon,
  CopyIcon,
  CpuIcon,
  FolderKanbanIcon,
  PlusIcon,
} from "lucide-react";
import {
  getInventory,
  listFleetKind,
  listFleetResourcePools,
  type FlavorAvailability,
} from "../api";
import { href } from "../router";
import type { ViewProps } from "../viewprops";
import { useAsync } from "../useAsync";
import {
  ClusterPill,
  Empty,
  Meter,
  Metric,
  Notice,
  PageHeader,
  Pill,
  StatusBadge,
  timeAgo,
} from "../ui";
import { PauseIcon, PlayIcon, RefreshIcon, NavBadge, resourceVisual } from "../icons";
import { useI18n } from "../i18n";
import { isClusterFeatureEnabled, isResourceEnabledByCluster } from "../rbac";
import { parseSshEndpoint } from "../mlPrefs";
import { copyText } from "../toast";
import { getPath, metaOf, phaseOf, poolMetrics } from "../resources/definitions";
import { Page, PageBody, PageSection } from "@/components/console/page";
import {
  DataTable,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";

interface WorkloadRow {
  tab: "devboxes" | "traintasks" | "inferencedeployments";
  kindLabel: string;
  cluster: string;
  name: string;
  namespace?: string;
  phase: string;
  createdAt?: string;
  detail: string;
  sshRaw?: string;
}

const INACTIVE_PHASES = new Set([
  "stopped",
  "paused",
  "suspended",
  "succeeded",
  "completed",
  "failed",
  "terminated",
  "canceled",
]);

function isWorkloadActive(phase: string): boolean {
  const p = phase.trim().toLowerCase();
  return !p || !INACTIVE_PHASES.has(p);
}

export function OverviewView({ fleet, workspace }: ViewProps) {
  const { t, tRes, locale } = useI18n();
  const cluster = fleet.cluster;
  const clusterName = cluster?.name ?? fleet.version?.cluster ?? "";
  const clusterCaps = fleet.clusterCapabilities;
  const scopedWs = workspace || undefined;
  const needsWorkspace = !workspace && !fleet.capabilities.canViewAllScopes;
  const canReadPools =
    fleet.capabilities.isPlatformAdmin && isResourceEnabledByCluster("resourcepools", clusterCaps);
  const devboxesEnabled = isResourceEnabledByCluster("devboxes", clusterCaps);
  const traintasksEnabled = isResourceEnabledByCluster("traintasks", clusterCaps);
  const inferencesEnabled = isResourceEnabledByCluster("inferencedeployments", clusterCaps);
  const inventoryEnabled = isClusterFeatureEnabled("instanceTypes", clusterCaps);

  const pools = useAsync(
    () => (clusterName && canReadPools ? listFleetResourcePools({ workspace: scopedWs }) : Promise.resolve(null)),
    [clusterName, scopedWs, canReadPools],
  );
  const inventory = useAsync(
    () =>
      clusterName && !needsWorkspace && inventoryEnabled
        ? getInventory({ workspace: scopedWs })
        : Promise.resolve(undefined),
    [clusterName, scopedWs, needsWorkspace, inventoryEnabled],
  );
  const workloads = useAsync(async () => {
    if (!clusterName || needsWorkspace) {
      return { devboxes: [], traintasks: [], inferencedeployments: [] };
    }
    const [devRes, trainRes, inferRes] = await Promise.allSettled([
      devboxesEnabled ? listFleetKind("devboxes", { workspace: scopedWs }) : Promise.resolve({ items: [], total: 0 }),
      traintasksEnabled ? listFleetKind("traintasks", { workspace: scopedWs }) : Promise.resolve({ items: [], total: 0 }),
      inferencesEnabled ? listFleetKind("inferencedeployments", { workspace: scopedWs }) : Promise.resolve({ items: [], total: 0 }),
    ]);
    return {
      devboxes: devRes.status === "fulfilled" ? devRes.value.items ?? [] : [],
      traintasks: trainRes.status === "fulfilled" ? trainRes.value.items ?? [] : [],
      inferencedeployments: inferRes.status === "fulfilled" ? inferRes.value.items ?? [] : [],
    };
  }, [clusterName, scopedWs, needsWorkspace, devboxesEnabled, traintasksEnabled, inferencesEnabled]);

  const poolEntries = useMemo(() => pools.data?.items ?? [], [pools.data]);
  const poolList = useMemo(() => poolEntries.map((it) => it.object), [poolEntries]);
  const availability = inventory.data?.availability ?? [];

  const poolStats = useMemo(() => {
    let gpusTotal = 0;
    let gpusUsed = 0;
    let gpusFree = 0;
    let nodes = 0;
    for (const p of poolList) {
      const pm = poolMetrics(p);
      gpusTotal += pm.totalGPU;
      gpusUsed += pm.allocatedGPU;
      gpusFree += pm.freeGPU;
      nodes += pm.totalNodes;
    }
    return { gpusTotal, gpusUsed, gpusFree, nodes };
  }, [poolList]);

  const flavorByPool = useMemo(() => {
    const map = new Map<string, FlavorAvailability[]>();
    for (const item of availability) {
      const key = item.cluster ? `${item.cluster}/${item.pool}` : item.pool;
      const list = map.get(key) ?? [];
      list.push(item);
      map.set(key, list);
      if (item.cluster) {
        const plain = map.get(item.pool) ?? [];
        plain.push(item);
        map.set(item.pool, plain);
      }
    }
    return map;
  }, [availability]);

  const workloadRows = useMemo<WorkloadRow[]>(() => {
    const data = workloads.data;
    if (!data) return [];
    const rows: WorkloadRow[] = [];
    for (const entry of data.devboxes) {
      const o = entry.object;
      const m = metaOf(o);
      rows.push({
        tab: "devboxes",
        kindLabel: tRes("devboxes", "DevBox"),
        cluster: entry.cluster,
        name: m.name,
        namespace: m.namespace,
        phase: phaseOf(o) || "Pending",
        createdAt: m.creationTimestamp,
        detail: [
          m.labels?.["workspace.scclabs.dev/instance-type"],
          getPath(o, "status.activeImage") ?? getPath(o, "spec.image"),
        ]
          .filter(Boolean)
          .join(" · "),
        sshRaw:
          typeof getPath(o, "status.endpoints.ssh") === "string"
            ? String(getPath(o, "status.endpoints.ssh"))
            : undefined,
      });
    }
    for (const entry of data.traintasks) {
      const o = entry.object;
      const m = metaOf(o);
      const specRoles = Array.isArray(getPath(o, "spec.roles"))
        ? (getPath(o, "spec.roles") as Array<Record<string, unknown>>)
        : [];
      const workersCount =
        specRoles.reduce((acc, r) => acc + (Number(r?.replicas ?? 0) || 0), 0) ||
        Number(getPath(o, "status.currentWorkers") ?? 0);
      const roleFlavor =
        specRoles
          .map((r) => {
            const pl = r?.podLabels;
            return pl && typeof pl === "object"
              ? (pl as Record<string, unknown>)["workspace.scclabs.dev/instance-type"]
              : undefined;
          })
          .find((v): v is string => typeof v === "string" && v.trim() !== "") ??
        m.labels?.["workspace.scclabs.dev/instance-type"];
      rows.push({
        tab: "traintasks",
        kindLabel: tRes("traintasks", "TrainTask"),
        cluster: entry.cluster,
        name: m.name,
        namespace: m.namespace,
        phase: phaseOf(o) || "Pending",
        createdAt: m.creationTimestamp,
        detail: [
          roleFlavor,
          workersCount > 0 ? `${workersCount}× worker` : undefined,
        ]
          .filter(Boolean)
          .join(" · "),
      });
    }
    for (const entry of data.inferencedeployments) {
      const o = entry.object;
      const m = metaOf(o);
      const specRoles = Array.isArray(getPath(o, "spec.roles"))
        ? (getPath(o, "spec.roles") as Array<Record<string, unknown>>)
        : [];
      const roleDesired = specRoles.reduce((acc, r) => acc + (Number(r?.replicas ?? 1) || 0), 0);
      const ready = Number(getPath(o, "status.readyReplicas") ?? 0);
      const desired = Number(getPath(o, "status.desiredReplicas") ?? (roleDesired || 1));
      rows.push({
        tab: "inferencedeployments",
        kindLabel: tRes("inferencedeployments", "InferenceDeployment"),
        cluster: entry.cluster,
        name: m.name,
        namespace: m.namespace,
        phase: phaseOf(o) || "Pending",
        createdAt: m.creationTimestamp,
        detail: `${ready}/${desired} ${locale === "zh" ? "副本" : "replicas"}`,
      });
    }
    return rows.sort((a, b) => {
      const ta = a.createdAt ? new Date(a.createdAt).getTime() : 0;
      const tb = b.createdAt ? new Date(b.createdAt).getTime() : 0;
      return tb - ta;
    });
  }, [workloads.data, tRes, locale]);

  const devCount = workloads.data?.devboxes.length ?? 0;
  const trainCount = workloads.data?.traintasks.length ?? 0;
  const inferCount = workloads.data?.inferencedeployments.length ?? 0;
  const totalWorkloads = devCount + trainCount + inferCount;
  const [activeOnly, setActiveOnly] = useState(false);
  const activeWorkloads = useMemo(
    () => workloadRows.filter((w) => isWorkloadActive(w.phase)).length,
    [workloadRows],
  );
  const displayedWorkloads = useMemo(
    () => (activeOnly ? workloadRows.filter((w) => isWorkloadActive(w.phase)) : workloadRows),
    [workloadRows, activeOnly],
  );

  useEffect(() => {
    fleet.shell.setStatusText(
      `${t("nav.overviewL1")} · ${clusterName || "local"} · ${poolList.length} ${t("nav.resourcepools")} · ${totalWorkloads} ${t("nav.workloads")}`,
    );
  }, [clusterName, poolList.length, totalWorkloads, fleet.shell, t]);

  const refreshAll = () => {
    fleet.reload();
    pools.reload();
    inventory.reload();
    workloads.reload();
  };

  const tabLink = (tab: string) =>
    href({ view: "resource", tab, workspace: scopedWs });

  const createLink = (tab: string) =>
    href({ view: "resource", tab, workspace: scopedWs, action: "create" });

  const quickEntries = [
    ...(devboxesEnabled
      ? [
          {
            key: "devboxes",
            title: tRes("devboxes", "DevBoxes"),
            desc: t("overview.qaDevBoxSub"),
            href: tabLink("devboxes"),
            createHref: createLink("devboxes"),
            count: needsWorkspace ? undefined : devCount,
          },
        ]
      : []),
    ...(traintasksEnabled
      ? [
          {
            key: "traintasks",
            title: tRes("traintasks", "Training Jobs"),
            desc: t("overview.qaTrainSub"),
            href: tabLink("traintasks"),
            createHref: createLink("traintasks"),
            count: needsWorkspace ? undefined : trainCount,
          },
        ]
      : []),
    ...(inferencesEnabled
      ? [
          {
            key: "inferencedeployments",
            title: tRes("inferencedeployments", "Inference Deployments"),
            desc: t("overview.qaInferSub"),
            href: tabLink("inferencedeployments"),
            createHref: createLink("inferencedeployments"),
            count: needsWorkspace ? undefined : inferCount,
          },
        ]
      : []),
  ];

  const workloadFootParts = [
    devboxesEnabled ? `${tRes("devboxes")} ${devCount}` : "",
    traintasksEnabled ? `${tRes("traintasks")} ${trainCount}` : "",
    inferencesEnabled ? `${tRes("inferencedeployments")} ${inferCount}` : "",
  ].filter(Boolean);

  const { telemetry } = fleet;

  const clusterCount = fleet.clusters?.length ?? 0;
  const onlineClusters = (fleet.overviewClusters ?? []).filter((c) => c.reachable).length;
  const showClusterCol = clusterCount > 1 || workloadRows.some((w) => Boolean(w.cluster));
  const startableFlavors = useMemo(
    () => (inventory.data?.instanceTypes ?? []).filter((it) => it.startable > 0),
    [inventory.data],
  );

  return (
    <Page>
      <PageHeader
        title={t("nav.overviewL1")}
        badges={
          <>
            {clusterCount > 1 ? (
              <Pill
                label={
                  locale === "zh"
                    ? `${onlineClusters || clusterCount}/${clusterCount} 集群在线`
                    : `${onlineClusters || clusterCount}/${clusterCount} clusters online`
                }
                tone={(onlineClusters || clusterCount) > 0 ? "live" : "degraded"}
              />
            ) : cluster ? (
              <ClusterPill cluster={cluster} />
            ) : null}
            <Pill label={workspace || t("shell.allWorkspacesPlaceholder")} />
          </>
        }
        extra={
          <div className="flex items-center gap-1.5">
            <Button
              variant="outline"
              size="icon"
              className="bg-card"
              disabled={pools.pending || workloads.pending}
              onClick={refreshAll}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshIcon spin={pools.pending || workloads.pending} />
            </Button>
            <Button
              variant={fleet.telemetry.paused ? "secondary" : "outline"}
              size="icon"
              className={fleet.telemetry.paused ? "text-amber-700 dark:text-amber-400" : "bg-card"}
              onClick={fleet.telemetry.togglePause}
              title={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
              aria-label={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
            >
              {fleet.telemetry.paused ? <PlayIcon /> : <PauseIcon />}
            </Button>
          </div>
        }
      />

      <PageBody className="gap-5">
        {fleet.error ? <Notice kind="error" message={fleet.error} /> : null}

        <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 xl:grid-cols-4">
          {!canReadPools ? (
            <Metric
              label={t("overview.kpiStartable")}
              value={String(startableFlavors.reduce((acc, it) => acc + it.startable, 0))}
              icon={<CpuIcon className="h-3.5 w-3.5" aria-hidden="true" />}
              foot={
                locale === "zh"
                  ? `${startableFlavors.length}/${inventory.data?.instanceTypes?.length ?? 0} 种规格可启动`
                  : `${startableFlavors.length}/${inventory.data?.instanceTypes?.length ?? 0} flavors schedulable`
              }
            />
          ) : poolStats.gpusTotal > 0 ? (
            <Metric
              label={t("overview.kpiGpu")}
              value={`${poolStats.gpusUsed}/${poolStats.gpusTotal}`}
              icon={<CpuIcon className="h-3.5 w-3.5" aria-hidden="true" />}
              foot={
                locale === "zh"
                  ? `空闲 ${poolStats.gpusFree} 卡 · ${poolList.length} 资源组 · ${poolStats.nodes} 节点`
                  : `${poolStats.gpusFree} free · ${poolList.length} pools · ${poolStats.nodes} nodes`
              }
            />
          ) : (
            <Metric
              label={t("overview.kpiNodes")}
              value={String(poolStats.nodes)}
              icon={<CpuIcon className="h-3.5 w-3.5" aria-hidden="true" />}
              foot={`${poolList.length} ${t("nav.resourcepools")}`}
            />
          )}
          <Metric
            label={t("overview.kpiWorkloads")}
            value={needsWorkspace ? "—" : String(activeWorkloads)}
            icon={<ActivityIcon className="h-3.5 w-3.5" aria-hidden="true" />}
            foot={
              needsWorkspace
                ? t("cluster.wsRequiredTitle")
                : `${workloadFootParts.join(" · ")}${workloadFootParts.length > 0 ? " " : ""}(${locale === "zh" ? `共 ${totalWorkloads}` : `${totalWorkloads} total`})`
            }
          />
          <Metric
            label={t("overview.kpiPods")}
            value={
              telemetry.podsTotal !== undefined
                ? `${telemetry.podsRunning ?? 0}/${telemetry.podsTotal}`
                : "—"
            }
            icon={<BoxesIcon className="h-3.5 w-3.5" aria-hidden="true" />}
            foot={cluster?.kubernetesVersion || cluster?.phase || "—"}
          />
          <Metric
            label={t("nav.workspaces")}
            value={String(fleet.workspaces.length)}
            icon={<FolderKanbanIcon className="h-3.5 w-3.5" aria-hidden="true" />}
            foot={workspace || t("shell.allWorkspacesPlaceholder")}
          />
        </div>

        {quickEntries.length > 0 ? (
        <div className="grid grid-cols-1 gap-3.5 md:grid-cols-3">
          {quickEntries.map((item) => {
            const { color, glyph } = resourceVisual(item.key);
            return (
              <Card
                key={item.key}
                className="group flex flex-col justify-between gap-3 rounded-xl border-border/80 bg-card p-4 shadow-xs transition-colors hover:border-primary/40"
              >
                <div className="flex items-start justify-between gap-3">
                  <div className="flex items-center gap-3 min-w-0">
                    <NavBadge color={color} variant="tile">
                      {glyph}
                    </NavBadge>
                    <div className="min-w-0">
                      <a
                        href={item.href}
                        className="flex items-center gap-1.5 text-[14px] font-semibold text-foreground transition-colors group-hover:text-primary"
                      >
                        <span className="truncate">{item.title}</span>
                        <ArrowRightIcon
                          className="h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5 group-hover:text-primary"
                          aria-hidden="true"
                        />
                      </a>
                      {item.count !== undefined ? (
                        <span className="font-mono text-xs text-muted-foreground tabular-nums">
                          {locale === "zh" ? `当前 ${item.count} 个实例` : `${item.count} instances`}
                        </span>
                      ) : null}
                    </div>
                  </div>
                  {workspace && !fleet.capabilities.isWorkspaceViewer ? (
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-7 px-2.5 text-xs shrink-0"
                      render={<a href={item.createHref} />}
                    >
                      <PlusIcon className="h-3 w-3" aria-hidden="true" />
                      <span>{t("common.create")}</span>
                    </Button>
                  ) : null}
                </div>
                <p className="m-0 text-xs leading-relaxed text-muted-foreground">{item.desc}</p>
              </Card>
            );
          })}
        </div>
        ) : null}

        <div className="grid grid-cols-1 items-start gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.35fr)]">
          <PageSection
            title={
              canReadPools
                ? t("overview.sectionPools")
                : locale === "zh"
                  ? "可启动实例规格与空间算力"
                  : "Available Instance Types & Workspace Capacity"
            }
            actions={
              clusterName && canReadPools ? (
                <Button
                  variant="ghost"
                  size="sm"
                  className="h-7 px-2 text-xs text-primary hover:text-primary"
                  render={<a href={tabLink("resourcepools")} />}
                >
                  <span>{t("overview.viewAll")}</span>
                  <ArrowRightIcon className="h-3 w-3" aria-hidden="true" />
                </Button>
              ) : null
            }
          >
            {canReadPools && pools.pending && !pools.data ? (
              <div className="flex flex-col gap-2.5">
                <Skeleton className="h-16 w-full rounded-lg" />
                <Skeleton className="h-16 w-full rounded-lg" />
              </div>
            ) : !canReadPools ? (
              inventory.pending && !inventory.data ? (
                <div className="flex flex-col gap-2.5">
                  <Skeleton className="h-14 w-full rounded-lg" />
                  <Skeleton className="h-14 w-full rounded-lg" />
                </div>
              ) : startableFlavors.length === 0 ? (
                <Empty
                  flat
                  title={t("empty.noData")}
                  body={
                    locale === "zh"
                      ? "当前工作空间暂未探测到可启动实例规格。"
                      : "No schedulable instance types available for this workspace yet."
                  }
                />
              ) : (
                <div className="flex flex-col gap-2.5">
                  {startableFlavors.slice(0, 8).map((it) => (
                    <div
                      key={it.flavor}
                      className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-muted/25 px-3 py-2.5 text-xs"
                    >
                      <div className="min-w-0">
                        <div className="font-semibold text-foreground">{it.displayName || it.flavor}</div>
                        <div className="font-mono text-[11px] text-muted-foreground">
                          {(it.gpus ?? 0) > 0 ? `${it.gpus}× ${it.gpuType || "GPU"} · ` : ""}
                          {it.cpu ?? "—"} CPU · {it.memory ?? "—"}
                          {it.rdma ? " · RDMA" : ""}
                        </div>
                      </div>
                      <Badge variant="secondary" className="font-mono text-[11px] tabular-nums">
                        {locale === "zh" ? `可启动 ${it.startable}` : `${it.startable} schedulable`}
                      </Badge>
                    </div>
                  ))}
                </div>
              )
            ) : poolEntries.length === 0 ? (
              <Empty flat title={t("empty.noData")} body={t("overview.noPoolsBody")} />
            ) : (
              <div className="flex flex-col gap-3">
                {poolEntries.map((entry) => {
                  const p = entry.object;
                  const m = metaOf(p);
                  const pm = poolMetrics(p);
                  const disp = String(getPath(p, "spec.displayName") ?? m.name);
                  const gpuModel = String(getPath(p, "spec.gpuModel") ?? "");
                  const rdma = Boolean(getPath(p, "spec.rdma"));
                  const freeBuckets = getPath(p, "status.freeGPUBuckets") as Record<string, unknown> | undefined;
                  const invSlots = (
                    (entry.cluster ? flavorByPool.get(`${entry.cluster}/${m.name}`) : undefined) ??
                    flavorByPool.get(m.name) ??
                    []
                  ).filter((f) => f.startable > 0);
                  const slotChips =
                    invSlots.length > 0
                      ? invSlots.map((f) => ({ flavor: f.flavor, count: f.startable }))
                      : freeBuckets && typeof freeBuckets === "object"
                        ? Object.entries(freeBuckets)
                            .map(([k, v]) => ({ flavor: `${k}-GPU`, count: Number(v ?? 0) }))
                            .filter((x) => x.count > 0)
                        : [];

                  return (
                    <div
                      key={`${entry.cluster}/${m.name}`}
                      className="rounded-lg border border-border/70 bg-muted/25 p-3.5 transition-colors hover:border-border"
                    >
                      <div className="flex flex-wrap items-start justify-between gap-2">
                        <div className="min-w-0">
                          <a
                            href={href({
                              view: "resource",
                              tab: "resourcepools",
                              workspace: scopedWs,
                              cluster: entry.cluster || undefined,
                              inspect: m.name,
                            })}
                            className="text-[13.5px] font-semibold text-foreground hover:text-primary"
                          >
                            {disp}
                          </a>
                          <div className="font-mono text-[11.5px] text-muted-foreground tabular-nums">
                            {m.name} · {pm.totalNodes} {locale === "zh" ? "节点" : "nodes"}
                            {pm.unhealthyNodes > 0
                              ? locale === "zh"
                                ? ` · ${pm.unhealthyNodes} 异常`
                                : ` · ${pm.unhealthyNodes} unhealthy`
                              : ""}
                          </div>
                        </div>
                        <div className="flex flex-wrap items-center gap-1.5">
                          {entry.cluster ? (
                            <Pill
                              label={entry.region ? `${entry.region} · ${entry.cluster}` : entry.cluster}
                              tone="live"
                            />
                          ) : null}
                          {gpuModel ? <Pill label={gpuModel} /> : null}
                          {rdma ? <Badge variant="outline">RDMA</Badge> : null}
                        </div>
                      </div>
                      {pm.totalGPU > 0 ? (
                        <Meter
                          label={
                            locale === "zh"
                              ? `GPU 已分配（空闲 ${pm.freeGPU} 卡${pm.hotSpareGPU > 0 ? ` · 热备 ${pm.hotSpareGPU}` : ""}）`
                              : `GPUs allocated (${pm.freeGPU} free${pm.hotSpareGPU > 0 ? ` · ${pm.hotSpareGPU} spare` : ""})`
                          }
                          used={pm.allocatedGPU}
                          total={pm.totalGPU}
                        />
                      ) : null}
                      {slotChips.length > 0 ? (
                        <div className="mt-2.5 flex flex-wrap items-center gap-1.5">
                          <span className="text-[11.5px] text-muted-foreground">
                            {t("overview.startableSlots")}:
                          </span>
                          {slotChips.slice(0, 6).map((s) => (
                            <Badge key={s.flavor} variant="secondary" className="font-mono text-[11px]">
                              {s.flavor} × {s.count}
                            </Badge>
                          ))}
                        </div>
                      ) : null}
                    </div>
                  );
                })}
              </div>
            )}
          </PageSection>

          <PageSection
            title={t("overview.sectionWorkloads")}
            actions={
              <div className="flex items-center gap-1.5">
                {!needsWorkspace && workloadRows.length > 0 ? (
                  <button
                    type="button"
                    className={`rounded-md border px-2 py-0.5 text-[11.5px] transition-colors ${
                      activeOnly
                        ? "border-primary bg-primary/10 font-medium text-primary"
                        : "border-border bg-background text-muted-foreground hover:border-foreground/30 hover:text-foreground"
                    }`}
                    onClick={() => setActiveOnly((v) => !v)}
                  >
                    {locale === "zh" ? `仅看活跃 (${activeWorkloads})` : `Active only (${activeWorkloads})`}
                  </button>
                ) : null}
                <Badge variant="secondary" className="font-mono tabular-nums">
                  {needsWorkspace ? "—" : displayedWorkloads.length}
                </Badge>
              </div>
            }
            noPadding={!needsWorkspace && !(workloads.pending && !workloads.data) && displayedWorkloads.length > 0}
          >
            {needsWorkspace ? (
              <Empty flat title={t("cluster.wsRequiredTitle")} body={t("overview.selectWsHint")} />
            ) : workloads.pending && !workloads.data ? (
              <div className="flex flex-col gap-2.5">
                <Skeleton className="h-9 w-full" />
                <Skeleton className="h-9 w-full" />
                <Skeleton className="h-9 w-full" />
              </div>
            ) : displayedWorkloads.length === 0 ? (
              <Empty
                flat
                title={t("empty.noData")}
                body={
                  activeOnly && workloadRows.length > 0
                    ? locale === "zh"
                      ? "当前没有处于活跃状态的工作负载，点击右上角切换查看全部。"
                      : "No active workloads right now. Toggle off Active only to view stopped or completed ones."
                    : t("overview.noWorkloadsBody")
                }
              />
            ) : (
              <DataTable className="border-0 rounded-none shadow-none">
                <Table>
                  <TableHeader>
                    <TableRow className="hover:bg-transparent">
                      <TableHead>{t("common.name")}</TableHead>
                      <TableHead>{locale === "zh" ? "类型" : "Type"}</TableHead>
                      {showClusterCol ? (
                        <TableHead>{locale === "zh" ? "所属集群" : "Cluster"}</TableHead>
                      ) : null}
                      <TableHead>{locale === "zh" ? "规格" : "Spec"}</TableHead>
                      <TableHead>{t("common.status")}</TableHead>
                      <TableHead>{t("common.age")}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {displayedWorkloads.slice(0, 8).map((w) => {
                      const ssh =
                        w.tab === "devboxes"
                          ? parseSshEndpoint(w.sshRaw, w.name, w.namespace || scopedWs)
                          : null;
                      return (
                      <TableRow key={`${w.tab}:${w.cluster}:${w.namespace ?? ""}/${w.name}`}>
                        <TableCell>
                          <div className="flex items-center gap-1.5">
                            <a
                              className="ve-table-link font-medium"
                              href={href({
                                view: "resource",
                                tab: w.tab,
                                workspace: w.namespace || scopedWs,
                                cluster: w.cluster || undefined,
                                inspect: w.name,
                              })}
                            >
                              {w.name}
                            </a>
                            {ssh ? (
                              <button
                                type="button"
                                className="inline-flex items-center gap-0.5 rounded border border-border/80 bg-muted/40 px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground transition-colors hover:border-primary/50 hover:text-primary"
                                title={ssh.sshCommand}
                                onClick={() =>
                                  void copyText(
                                    ssh.sshCommand,
                                    locale === "zh"
                                      ? `已复制 SSH 命令：${ssh.sshCommand}`
                                      : `Copied: ${ssh.sshCommand}`,
                                  )
                                }
                              >
                                <CopyIcon className="h-2.5 w-2.5" aria-hidden="true" />
                                <span>SSH</span>
                              </button>
                            ) : null}
                          </div>
                          {w.namespace ? (
                            <div className="font-mono text-[11.5px] text-muted-foreground">
                              {w.namespace}
                            </div>
                          ) : null}
                        </TableCell>
                        <TableCell className="text-muted-foreground">{w.kindLabel}</TableCell>
                        {showClusterCol ? (
                          <TableCell className="font-mono text-xs">{w.cluster || "—"}</TableCell>
                        ) : null}
                        <TableCell className="font-mono text-xs text-muted-foreground">
                          {w.detail || "—"}
                        </TableCell>
                        <TableCell>
                          <StatusBadge phase={w.phase} />
                        </TableCell>
                        <TableCell className="font-mono text-xs text-muted-foreground">
                          {timeAgo(w.createdAt)}
                        </TableCell>
                      </TableRow>
                      );
                    })}
                  </TableBody>
                </Table>
              </DataTable>
            )}
          </PageSection>
        </div>
      </PageBody>
    </Page>
  );
}
