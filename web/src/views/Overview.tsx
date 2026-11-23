/**
 * Unified Console Overview (Layer 1 Standalone) & Fleet Overview (Layer 2 Fleet).
 *
 * Aligned with Volcengine Machine Learning Platform (MLP) overview workflows:
 *   - Layer 1 (Standalone): single-cluster KPI strip, MLP-style quick action
 *     entrypoints (DevBox, TrainJob, Online Service, Image Build, AI Sandbox,
 *     Queues), Resource Group capacity + discrete startable flavor slots from
 *     `/api/v1/clusters/{c}/inventory`, and a live snapshot of active workloads.
 *   - Layer 2 (Fleet): multi-cluster KPI strip, cross-cluster `/api/v1/inventory`
 *     startable capacity board, quick actions, and searchable/filterable cluster
 *     topology cards.
 *
 * Explicitly respects Hub architectural boundaries: surfaces discrete startable
 * slots and pod/pool state rather than fabricating per-GPU Prometheus graphs.
 */

import { useEffect, useMemo, useState } from "react";
import {
  clusterInventory,
  clusterOverview,
  fleetInventory,
  listFull,
  type Cluster,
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
  Pill,
  SearchPill,
  SegmentedControl,
  ViewToolbar,
  phaseToneForObject,
  timeAgo,
} from "../ui";
import { NavBadge, PauseIcon, PlayIcon, RefreshIcon, RowGlyph, resourceVisual } from "../icons";
import { useI18n } from "../i18n";
import { getPath, metaOf, phaseOf, poolMetrics } from "../resources/definitions";
import { defaultClusterTab } from "../rbac";

const MAX_OVERVIEWS = 8;

interface ClusterLoad {
  name: string;
  podsRunning: number;
  podsTotal: number;
  error?: string;
}

type ClusterFilter = "all" | "ready" | "tunnel" | "direct";

interface WorkloadRow {
  tab: "devboxes" | "trainjobs" | "inferservices";
  kindLabel: string;
  name: string;
  namespace?: string;
  phase: string;
  createdAt?: string;
  detail: string;
}

export function OverviewView(props: ViewProps) {
  const standalone = props.fleet.version?.mode === "standalone";
  if (standalone) {
    return <StandaloneOverview {...props} />;
  }
  return <FleetOverview {...props} />;
}

/* ---- Layer 1: Standalone Console Overview -------------------------------- */

function StandaloneOverview({ fleet, workspace }: ViewProps) {
  const { t, tRes, locale } = useI18n();
  const cluster = fleet.clusters[0];
  const clusterName = cluster?.name ?? fleet.version?.cluster ?? "";
  const scopedWs = workspace || undefined;
  const needsWorkspace = !workspace && !fleet.capabilities.canViewAllScopes;

  const pools = useAsync(
    () => (clusterName ? listFull(clusterName, "resourcepools") : Promise.resolve([])),
    [clusterName],
  );
  const inventory = useAsync(
    () => (clusterName ? clusterInventory(clusterName) : Promise.resolve(undefined)),
    [clusterName],
  );
  const workloads = useAsync(async () => {
    if (!clusterName || needsWorkspace) {
      return { devboxes: [], trainjobs: [], inferservices: [] };
    }
    const [devRes, trainRes, inferRes] = await Promise.allSettled([
      listFull(clusterName, "devboxes", scopedWs),
      listFull(clusterName, "trainjobs", scopedWs),
      listFull(clusterName, "inferservices", scopedWs),
    ]);
    return {
      devboxes: devRes.status === "fulfilled" ? devRes.value : [],
      trainjobs: trainRes.status === "fulfilled" ? trainRes.value : [],
      inferservices: inferRes.status === "fulfilled" ? inferRes.value : [],
    };
  }, [clusterName, scopedWs, needsWorkspace]);

  const poolList = pools.data ?? [];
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
      const list = map.get(item.pool) ?? [];
      list.push(item);
      map.set(item.pool, list);
    }
    return map;
  }, [availability]);

  const workloadRows = useMemo<WorkloadRow[]>(() => {
    const data = workloads.data;
    if (!data) return [];
    const rows: WorkloadRow[] = [];
    for (const o of data.devboxes) {
      const m = metaOf(o);
      rows.push({
        tab: "devboxes",
        kindLabel: tRes("devboxes", "DevBox"),
        name: m.name,
        namespace: m.namespace,
        phase: phaseOf(o) || "Pending",
        createdAt: m.creationTimestamp,
        detail: [getPath(o, "spec.resourcePool"), getPath(o, "spec.instanceType")]
          .filter(Boolean)
          .join(" · "),
      });
    }
    for (const o of data.trainjobs) {
      const m = metaOf(o);
      rows.push({
        tab: "trainjobs",
        kindLabel: tRes("trainjobs", "TrainJob"),
        name: m.name,
        namespace: m.namespace,
        phase: phaseOf(o) || "Pending",
        createdAt: m.creationTimestamp,
        detail: [getPath(o, "spec.framework"), getPath(o, "spec.resourcePool")]
          .filter(Boolean)
          .join(" · "),
      });
    }
    for (const o of data.inferservices) {
      const m = metaOf(o);
      const ready = Number(getPath(o, "status.readyReplicas") ?? 0);
      const desired = Number(getPath(o, "spec.replicas") ?? 0);
      rows.push({
        tab: "inferservices",
        kindLabel: tRes("inferservices", "InferService"),
        name: m.name,
        namespace: m.namespace,
        phase: phaseOf(o) || "Pending",
        createdAt: m.creationTimestamp,
        detail: `${ready}/${desired} replicas`,
      });
    }
    return rows.sort((a, b) => {
      const ta = a.createdAt ? new Date(a.createdAt).getTime() : 0;
      const tb = b.createdAt ? new Date(b.createdAt).getTime() : 0;
      return tb - ta;
    });
  }, [workloads.data, tRes]);

  const devCount = workloads.data?.devboxes.length ?? 0;
  const trainCount = workloads.data?.trainjobs.length ?? 0;
  const inferCount = workloads.data?.inferservices.length ?? 0;
  const totalWorkloads = devCount + trainCount + inferCount;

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

  const secondaryActions = [
    {
      id: "rljobs",
      title: t("overview.qaRl"),
      sub: t("overview.qaRlSub"),
      badge: "Beta",
      hrefUrl: href({ view: "cluster", cluster: clusterName, tab: "rljobs", workspace: scopedWs }),
    },
    {
      id: "sandboxclaims",
      title: t("overview.qaSandbox"),
      sub: t("overview.qaSandboxSub"),
      badge: "Beta",
      hrefUrl: href({ view: "cluster", cluster: clusterName, tab: "sandboxclaims", workspace: scopedWs }),
    },
    {
      id: "clusterimages",
      title: t("overview.qaImage"),
      sub: t("overview.qaImageSub"),
      hrefUrl: href({ view: "cluster", cluster: clusterName, tab: "clusterimages", workspace: scopedWs }),
    },
    {
      id: "queues",
      title: t("overview.qaQueues"),
      sub: t("overview.qaQueuesSub"),
      hrefUrl: href({ view: "cluster", cluster: clusterName, tab: "queues", workspace: scopedWs }),
    },
  ];

  const { telemetry } = fleet;
  const clusterDisplay = cluster?.displayName || clusterName || "local";

  return (
    <div className="pane-scroll mlp-canvas">
      <div className="pane-pad mlp-overview stack">
        {fleet.error ? <Notice kind="error" message={fleet.error} /> : null}

        {/* Top Soft-Blue Capability Notice Banner (directly mirrors logged-in Volcengine MLP) */}
        <div className="mlp-top-banner">
          <div className="mlp-top-banner-body">
            <div className="mlp-top-banner-title">{t("overview.bannerTitleL1")}</div>
            <div className="mlp-top-banner-sub">{t("overview.bannerItems")}</div>
          </div>
          <a href={href({ view: "settings" })} className="btn outline-primary">
            {t("overview.goGlobalConfig")}
          </a>
        </div>

        {/* Welcome Hero Header with Clean Inline Cluster Controls */}
        <section className="mlp-welcome-row">
          <div className="mlp-welcome">
            <h1 className="mlp-welcome-title">{t("overview.welcomeL1")}</h1>
            <p className="mlp-welcome-desc">
              {t("overview.welcomeDescL1", { cluster: clusterDisplay })}
            </p>
          </div>
          <div className="mlp-welcome-controls">
            {cluster ? <ClusterPill cluster={cluster} /> : null}
            <button
              type="button"
              className="icon-btn"
              disabled={pools.pending || workloads.pending}
              onClick={refreshAll}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshIcon spin={pools.pending || workloads.pending} />
            </button>
            <button
              type="button"
              className={`icon-btn ${fleet.telemetry.paused ? "is-paused" : ""}`.trim()}
              onClick={fleet.telemetry.togglePause}
              title={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
              aria-label={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
            >
              {fleet.telemetry.paused ? <PlayIcon /> : <PauseIcon />}
            </button>
          </div>
        </section>

        {/* Volcengine MLP Asymmetric 3-Column Gradient Quick-Start Bento Grid */}
        <section className="stack" style={{ gap: 12 }}>
          <div className="mlp-section-head">
            <span className="mlp-section-title">{t("overview.quickStartTitle")}</span>
            <span className="mlp-section-sep">|</span>
            <span className="mlp-section-sub">{t("overview.quickStartSub")}</span>
          </div>
          <div className="mlp-hero-grid">
            <div className="mlp-hero-card tone-dev">
              <div className="mlp-hero-top">
                <span className="mlp-speed-chip">⚡ {t("overview.cardDevSpeed")}</span>
                {devCount > 0 ? <span className="mlp-count-chip">{devCount}</span> : null}
              </div>
              <div className="mlp-hero-title">{t("overview.cardDevTitle")}</div>
              <div className="mlp-hero-desc">{t("overview.cardDevDesc")}</div>
              <div className="mlp-hero-actions">
                <a
                  href={href({ view: "cluster", cluster: clusterName, tab: "devboxes", workspace: scopedWs })}
                  className="mlp-hero-btn-solid"
                >
                  {t("overview.cardDevCta")}
                </a>
                <a
                  href={href({ view: "cluster", cluster: clusterName, tab: "devboxes", workspace: scopedWs })}
                  className="mlp-hero-btn-ghost"
                >
                  {t("overview.viewDetail")} ↗
                </a>
              </div>
            </div>

            <div className="mlp-hero-card tone-train">
              <div className="mlp-hero-top">
                <span className="mlp-speed-chip">⚡ {t("overview.cardTrainSpeed")}</span>
                {trainCount > 0 ? <span className="mlp-count-chip">{trainCount}</span> : null}
              </div>
              <div className="mlp-hero-title">{t("overview.cardTrainTitle")}</div>
              <div className="mlp-hero-desc">{t("overview.cardTrainDesc")}</div>
              <div className="mlp-hero-actions">
                <a
                  href={href({ view: "cluster", cluster: clusterName, tab: "trainjobs", workspace: scopedWs })}
                  className="mlp-hero-btn-solid"
                >
                  {t("overview.cardTrainCta")}
                </a>
                <a
                  href={href({ view: "cluster", cluster: clusterName, tab: "trainjobs", workspace: scopedWs })}
                  className="mlp-hero-btn-ghost"
                >
                  {t("overview.viewDetail")} ↗
                </a>
              </div>
            </div>

            <div className="mlp-hero-card tone-infer">
              <div className="mlp-hero-top">
                <span className="mlp-speed-chip">⚡ {t("overview.cardInferSpeed")}</span>
                {inferCount > 0 ? <span className="mlp-count-chip">{inferCount}</span> : null}
              </div>
              <div className="mlp-hero-title">{t("overview.cardInferTitle")}</div>
              <div className="mlp-hero-desc">{t("overview.cardInferDesc")}</div>
              <div className="mlp-hero-actions">
                <a
                  href={href({ view: "cluster", cluster: clusterName, tab: "inferservices", workspace: scopedWs })}
                  className="mlp-hero-btn-solid"
                >
                  {t("overview.cardInferCta")}
                </a>
                <a
                  href={href({ view: "cluster", cluster: clusterName, tab: "inferservices", workspace: scopedWs })}
                  className="mlp-hero-btn-ghost"
                >
                  {t("overview.viewDetail")} ↗
                </a>
              </div>
            </div>
          </div>
        </section>

        {/* Operational KPI Strip */}
        <div className="grid metrics">
          {poolStats.gpusTotal > 0 ? (
            <Metric
              accent="blue"
              label={t("overview.kpiGpu")}
              value={`${poolStats.gpusUsed}/${poolStats.gpusTotal}`}
              foot={
                locale === "zh"
                  ? `空闲 ${poolStats.gpusFree} GPU · ${poolList.length} 资源组 · ${poolStats.nodes} 节点`
                  : `${poolStats.gpusFree} free · ${poolList.length} pools · ${poolStats.nodes} nodes`
              }
            />
          ) : (
            <Metric
              accent="blue"
              label={t("overview.kpiNodes")}
              value={String(poolStats.nodes)}
              foot={`${poolList.length} ${t("nav.resourcepools")}`}
            />
          )}
          <Metric
            accent="indigo"
            label={t("overview.kpiWorkloads")}
            value={needsWorkspace ? "—" : String(totalWorkloads)}
            foot={
              needsWorkspace
                ? t("cluster.wsRequiredTitle")
                : `DevBox ${devCount} · Train ${trainCount} · Infer ${inferCount}`
            }
          />
          <Metric
            accent="green"
            label={t("overview.kpiPods")}
            value={
              telemetry.podsTotal !== undefined
                ? `${telemetry.podsRunning ?? 0}/${telemetry.podsTotal}`
                : "—"
            }
            foot={cluster?.kubernetesVersion || cluster?.phase || "—"}
          />
          <Metric
            accent="teal"
            label={t("nav.workspaces")}
            value={String(fleet.workspaces.length)}
            foot={
              fleet.capabilities.canViewTenants
                ? `${fleet.tenants.length} ${t("shell.tenant")}`
                : workspace || t("shell.allWorkspacesPlaceholder")
            }
          />
        </div>

        {/* Experiments & High-Frequency Workbench Modules */}
        <section className="stack" style={{ gap: 10 }}>
          <div className="spread">
            <span className="mlp-section-title" style={{ fontSize: 15 }}>
              {t("overview.quickActions")}
            </span>
            {fleet.capabilities.canManageTenants ? (
              <a href={href({ view: "tenants" })} className="link-inline">
                {t("nav.tenants")} →
              </a>
            ) : null}
          </div>
          <div className="qa-grid">
            {secondaryActions.map((qa) => {
              const vis = resourceVisual(qa.id);
              return (
                <a key={qa.id} href={qa.hrefUrl} className="qa-card">
                  <NavBadge color={vis.color} variant="tile">
                    {vis.glyph}
                  </NavBadge>
                  <div className="qa-body">
                    <div className="qa-title-row">
                      <span className="qa-title">{qa.title}</span>
                      {qa.badge ? <span className="nav-beta-tag">{qa.badge}</span> : null}
                    </div>
                    <div className="qa-sub">{qa.sub}</div>
                  </div>
                </a>
              );
            })}
          </div>
        </section>

        {/* Resource Groups & Discrete Startable Flavor Inventory */}
        <section className="stack" style={{ gap: 10 }}>
          <div className="spread">
            <span className="mlp-section-title" style={{ fontSize: 15 }}>
              {t("overview.sectionPools")}
            </span>
            {clusterName && !fleet.capabilities.isRegularUser ? (
              <a
                href={href({
                  view: "cluster",
                  cluster: clusterName,
                  tab: "resourcepools",
                  workspace: scopedWs,
                })}
                className="link-inline"
              >
                {t("overview.viewAll")} →
              </a>
            ) : null}
          </div>

          {pools.pending && !pools.data ? (
            <div className="card">
              <div className="skeleton" style={{ width: "45%", marginBottom: 8 }} />
              <div className="skeleton" style={{ width: "70%" }} />
            </div>
          ) : poolList.length === 0 ? (
            <Empty title={t("overview.noPools")} body={t("overview.noPoolsBody")} />
          ) : (
            <div className="grid clusters">
              {poolList.map((p) => {
                const m = metaOf(p);
                const pm = poolMetrics(p);
                const disp = String(getPath(p, "spec.displayName") ?? m.name);
                const mode = String(getPath(p, "spec.mode") ?? "");
                const rdma = Boolean(
                  getPath(p, "spec.rdmaEnabled") ??
                    getPath(p, "spec.rdma.enabled") ??
                    getPath(p, "spec.rdma"),
                );
                const startableRaw = getPath(p, "status.startableCounts");
                const crdSlots: Array<[string, number]> =
                  startableRaw && typeof startableRaw === "object" && !Array.isArray(startableRaw)
                    ? Object.entries(startableRaw as Record<string, unknown>)
                        .map(([k, v]) => [k, Number(v ?? 0)] as [string, number])
                        .filter(([, n]) => n > 0)
                    : [];
                const invSlots = (flavorByPool.get(m.name) ?? []).filter((f) => f.startable > 0);
                const slotChips =
                  crdSlots.length > 0
                    ? crdSlots.map(([flavor, count]) => ({ flavor, count }))
                    : invSlots.map((f) => ({ flavor: f.flavor, count: f.startable }));

                return (
                  <div key={m.name} className="card">
                    <div className="card-head">
                      <div>
                        <div className="card-title">{disp}</div>
                        <div className="card-meta mono">
                          {m.name} · {pm.totalNodes} {locale === "zh" ? "节点" : "nodes"}
                        </div>
                      </div>
                      <div className="row" style={{ gap: 4 }}>
                        {mode ? <Pill label={mode} /> : null}
                        {rdma ? <Pill label="RDMA" tone="ready" /> : null}
                      </div>
                    </div>
                    {pm.totalGPU > 0 ? (
                      <Meter
                        label={
                          locale === "zh"
                            ? `GPU 已分配（空闲 ${pm.freeGPU}）`
                            : `GPUs allocated (${pm.freeGPU} free)`
                        }
                        used={pm.allocatedGPU}
                        total={pm.totalGPU}
                      />
                    ) : (
                      <div className="mono muted" style={{ fontSize: 12 }}>
                        CPU-only · {pm.totalNodes} {locale === "zh" ? "节点" : "nodes"}
                      </div>
                    )}
                    {slotChips.length > 0 ? (
                      <div className="flavor-chips">
                        <span className="flavor-chip-label">{t("overview.startableSlots")}:</span>
                        {slotChips.slice(0, 6).map((s) => (
                          <span key={s.flavor} className="flavor-chip mono">
                            {s.flavor} × {s.count}
                          </span>
                        ))}
                      </div>
                    ) : null}
                  </div>
                );
              })}
            </div>
          )}
        </section>

          {/* Active Workloads Snapshot */}
          <section className="stack" style={{ gap: 10 }}>
            <div className="spread">
              <span className="mlp-section-title" style={{ fontSize: 15 }}>
                {t("overview.sectionWorkloads")}
              </span>
              {workspace ? <Pill label={workspace} /> : <Pill label={t("shell.allWorkspacesPlaceholder")} />}
            </div>

            {needsWorkspace ? (
              <Empty title={t("cluster.wsRequiredTitle")} body={t("overview.selectWsHint")} />
            ) : workloads.pending && !workloads.data ? (
              <div className="card">
                <div className="skeleton" style={{ width: "50%", marginBottom: 8 }} />
                <div className="skeleton" style={{ width: "75%" }} />
              </div>
            ) : workloadRows.length === 0 ? (
              <Empty title={t("overview.noWorkloads")} body={t("overview.noWorkloadsBody")} />
            ) : (
              <div className="table-wrap">
                <table className="mac-table">
                  <thead>
                    <tr>
                      <th>{t("common.name")}</th>
                      <th>{locale === "zh" ? "类型" : "Type"}</th>
                      <th>{locale === "zh" ? "配置" : "Spec"}</th>
                      <th>{t("common.status")}</th>
                      <th>{t("common.age")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {workloadRows.slice(0, 8).map((w) => (
                      <tr key={`${w.tab}:${w.namespace ?? ""}/${w.name}`}>
                        <td>
                          <div className="name-cell">
                            <RowGlyph id={w.tab} />
                            <a
                              className="link-btn name"
                              href={href({
                                view: "cluster",
                                cluster: clusterName,
                                tab: w.tab,
                                workspace: scopedWs,
                              })}
                            >
                              {w.name}
                            </a>
                          </div>
                        </td>
                        <td className="mono muted">{w.kindLabel}</td>
                        <td className={`mono ${!w.detail ? "cell-zero" : ""}`.trim()}>
                          {w.detail || "—"}
                        </td>
                        <td>
                          <Pill label={w.phase} tone={phaseToneForObject(w.phase)} />
                        </td>
                        <td className="mono muted">{timeAgo(w.createdAt)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>

          {/* Bottom Volcengine-style Quick Guides Strip */}
          <section className="stack" style={{ gap: 10 }}>
            <span className="mlp-section-title" style={{ fontSize: 15 }}>
              {t("overview.quickGuide")}
            </span>
            <div className="mlp-guide-strip">
              <a href={href({ view: "settings" })} className="mlp-guide-item">
                <span>{t("nav.globalConfig")}</span>
                <span className="mlp-guide-arrow">↗</span>
              </a>
              <a href={href({ view: "workspace" })} className="mlp-guide-item">
                <span>{t("nav.workspaces")}</span>
                <span className="mlp-guide-arrow">↗</span>
              </a>
              {fleet.capabilities.canViewTenants ? (
                <a href={href({ view: "tenants" })} className="mlp-guide-item">
                  <span>{fleet.capabilities.canManageTenants ? t("nav.tenants") : t("nav.myTenant")}</span>
                  <span className="mlp-guide-arrow">↗</span>
                </a>
              ) : null}
              <button
                type="button"
                className="mlp-guide-item"
                onClick={fleet.shell.openTerminal}
              >
                <span>{t("shell.openTerminal")}</span>
                <span className="mlp-guide-arrow">↗</span>
              </button>
            </div>
          </section>

          {/* Transparent Architecture Boundary Footer */}
          <div className="boundary-banner">
            <Pill label={t("layer.l1Short")} />
            <span>{t("overview.boundaryNote")}</span>
            <a href={href({ view: "settings" })} className="link-inline" style={{ marginLeft: "auto", whiteSpace: "nowrap" }}>
              {t("overview.viewCapabilities")} →
            </a>
          </div>
        </div>
      </div>
  );
}

/* ---- Layer 2: Multi-Cluster Fleet Overview ------------------------------- */

function FleetOverview({ fleet, workspace }: ViewProps) {
  const { t, locale } = useI18n();
  const { clusters, error } = fleet;
  const ready = clusters.filter((c) => c.ready);
  const tunneled = clusters.filter((c) => c.connectMode === "Tunnel" && c.agentConnected);
  const [loads, setLoads] = useState<Record<string, ClusterLoad>>({});
  const [search, setSearch] = useState("");
  const [modeFilter, setModeFilter] = useState<ClusterFilter>("all");
  const scopedWs = workspace || undefined;
  const primaryCluster = (ready[0] ?? clusters[0])?.name;

  const inv = useAsync(() => fleetInventory(), [clusters.length]);

  const fingerprint = clusters.map((c) => `${c.name}:${c.ready}`).join(",");
  useEffect(() => {
    let alive = true;
    const candidates = clusters.filter((c) => c.ready).slice(0, MAX_OVERVIEWS);
    void Promise.all(
      candidates.map(async (c): Promise<ClusterLoad> => {
        try {
          const o = await clusterOverview(c.name);
          return { name: c.name, podsRunning: o.pods?.running ?? 0, podsTotal: o.pods?.total ?? 0 };
        } catch (err) {
          return {
            name: c.name,
            podsRunning: 0,
            podsTotal: 0,
            error: err instanceof Error ? err.message : String(err),
          };
        }
      }),
    ).then((results) => {
      if (!alive) {
        return;
      }
      const next: Record<string, ClusterLoad> = {};
      for (const load of results) {
        next[load.name] = load;
      }
      setLoads(next);
    });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fingerprint]);

  const fleetSlots = useMemo(() => {
    const byCluster = new Map<string, FlavorAvailability[]>();
    let totalStartable = 0;
    const flavorTotals = new Map<string, number>();
    for (const c of inv.data?.clusters ?? []) {
      const avail = (c.availability ?? []).filter((f) => f.startable > 0);
      byCluster.set(c.cluster, avail);
      for (const f of avail) {
        totalStartable += f.startable;
        flavorTotals.set(f.flavor, (flavorTotals.get(f.flavor) ?? 0) + f.startable);
      }
    }
    const topFlavors = Array.from(flavorTotals.entries()).sort((a, b) => b[1] - a[1]);
    return { byCluster, totalStartable, topFlavors };
  }, [inv.data]);

  const filteredClusters = useMemo(() => {
    const q = search.trim().toLowerCase();
    return [...clusters]
      .sort((a, b) => a.name.localeCompare(b.name))
      .filter((c) => {
        if (modeFilter === "ready" && !c.ready) return false;
        if (modeFilter === "tunnel" && c.connectMode !== "Tunnel") return false;
        if (modeFilter === "direct" && c.connectMode === "Tunnel") return false;
        if (!q) return true;
        return (
          c.name.toLowerCase().includes(q) ||
          (c.displayName ?? "").toLowerCase().includes(q) ||
          (c.region ?? "").toLowerCase().includes(q)
        );
      });
  }, [clusters, search, modeFilter]);

  useEffect(() => {
    fleet.shell.setStatusText(
      `${t("nav.overview")} · ${filteredClusters.length}/${clusters.length} · ${ready.length} ${t("common.ready")}`,
    );
  }, [filteredClusters.length, clusters.length, ready.length, fleet.shell, t]);

  return (
    <>
      <ViewToolbar
        title={t("nav.overview")}
        subtitle={t("overview.l2Subtitle", {
          total: clusters.length,
          ready: ready.length,
          agents: tunneled.length,
          tenants: fleet.tenants.length,
        })}
        fleet={fleet}
        controls={
          <>
            <Pill label={t("layer.l2Short")} tone="live" />
            <SearchPill
              value={search}
              onChange={setSearch}
              placeholder={t("common.search")}
              ariaLabel={t("common.search")}
            />
            <SegmentedControl<ClusterFilter>
              value={modeFilter}
              onChange={setModeFilter}
              ariaLabel={t("shell.clusters")}
              options={[
                { id: "all", label: t("common.all") },
                { id: "ready", label: t("common.ready"), count: ready.length },
                { id: "tunnel", label: "Tunnel" },
                { id: "direct", label: "Direct" },
              ]}
            />
            <button
              type="button"
              className="icon-btn"
              onClick={() => {
                fleet.reload();
                inv.reload();
              }}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshIcon spin={inv.pending} />
            </button>
          </>
        }
      />

      <div className="pane-scroll mlp-canvas">
        <div className="pane-pad mlp-overview stack">
          {error ? (
            <Notice
              kind="error"
              message={`Fleet unavailable: ${error}`}
              hint="The hub may be starting, or your API key may have been rotated."
            />
          ) : null}

          {/* Top Soft-Blue Fleet Capability Banner */}
          <div className="mlp-top-banner">
            <div className="mlp-top-banner-body">
              <div className="mlp-top-banner-title">
                {t("overview.bannerTitleL2", { total: clusters.length, ready: ready.length })}
              </div>
              <div className="mlp-top-banner-sub">{t("overview.bannerItems")}</div>
            </div>
            <a href={href({ view: "settings" })} className="btn outline-primary">
              {t("overview.goGlobalConfig")}
            </a>
          </div>

          <section className="mlp-welcome">
            <h1 className="mlp-welcome-title">{t("overview.welcomeL2")}</h1>
            <p className="mlp-welcome-desc">{t("overview.welcomeDescL2")}</p>
          </section>

          <div className="grid metrics">
            <Metric
              accent="blue"
              label={t("shell.clusters")}
              value={`${ready.length}/${clusters.length}`}
              foot={
                ready.length === clusters.length
                  ? locale === "zh"
                    ? "全部集群可达"
                    : "all reachable"
                  : `${clusters.length - ready.length} ${locale === "zh" ? "未就绪" : "not answering"}`
              }
            />
            <Metric
              accent="indigo"
              label={t("overview.kpiStartable")}
              value={String(fleetSlots.totalStartable)}
              foot={
                fleetSlots.topFlavors.length > 0
                  ? fleetSlots.topFlavors
                      .slice(0, 2)
                      .map(([k, v]) => `${k} ×${v}`)
                      .join(" · ")
                  : "via /v1/inventory"
              }
            />
            <Metric
              accent="green"
              label={locale === "zh" ? "反向隧道 Agent" : "Live agents"}
              value={String(tunneled.length)}
              foot="outbound mTLS tunnels"
            />
            <Metric
              accent="teal"
              label={t("nav.workspaces")}
              value={String(fleet.workspaces.length)}
              foot={
                fleet.capabilities.canViewTenants
                  ? `${fleet.tenants.length} ${t("shell.tenant")}`
                  : "isolated namespaces"
              }
            />
          </div>

          {/* Fleet Startable Inventory Bar */}
          {fleetSlots.topFlavors.length > 0 ? (
            <div className="card" style={{ padding: "12px 16px" }}>
              <div className="spread" style={{ marginBottom: 8 }}>
                <span className="mlp-section-title" style={{ fontSize: 14 }}>
                  {t("overview.sectionInventory")}
                </span>
                {primaryCluster ? (
                  <a
                    href={href({
                      view: "cluster",
                      cluster: primaryCluster,
                      tab: "queues",
                      workspace: scopedWs,
                    })}
                    className="link-inline"
                  >
                    {t("rq.title")} →
                  </a>
                ) : null}
              </div>
              <div className="flavor-chips" style={{ marginTop: 0 }}>
                {fleetSlots.topFlavors.map(([flavor, count]) => (
                  <span key={flavor} className="flavor-chip mono">
                    {flavor} × {count}
                  </span>
                ))}
              </div>
            </div>
          ) : null}

          <section className="stack" style={{ gap: 10 }}>
            <div className="spread">
              <span className="mlp-section-title" style={{ fontSize: 15 }}>
                {t("overview.sectionClusters")}
              </span>
              {fleet.capabilities.canViewTenants ? (
                <a href={href({ view: "tenants" })} className="link-inline">
                  {t("nav.tenants")} →
                </a>
              ) : null}
            </div>
            {filteredClusters.length === 0 ? (
              <Empty
                title={clusters.length > 0 ? "No matching clusters" : "No clusters registered"}
                body={
                  clusters.length > 0
                    ? "Adjust your search or filter to see other clusters."
                    : "Register one with `kpctl cluster join --name <cluster>` and commit the printed Helm values."
                }
              />
            ) : (
              <div className="grid clusters">
                {filteredClusters.map((c) => (
                  <ClusterCard
                    key={c.name}
                    cluster={c}
                    load={loads[c.name]}
                    availability={fleetSlots.byCluster.get(c.name)}
                    defaultTab={defaultClusterTab(fleet.capabilities)}
                    workspace={scopedWs}
                  />
                ))}
              </div>
            )}
          </section>

          <div className="boundary-banner">
            <Pill label={t("layer.l2Short")} tone="live" />
            <span>{t("overview.boundaryNote")}</span>
            <a href={href({ view: "settings" })} className="link-inline" style={{ marginLeft: "auto", whiteSpace: "nowrap" }}>
              {t("overview.viewCapabilities")} →
            </a>
          </div>
        </div>
      </div>
    </>
  );
}

function ClusterCard({
  cluster,
  load,
  availability,
  defaultTab,
  workspace,
}: {
  cluster: Cluster;
  load?: ClusterLoad;
  availability?: FlavorAvailability[];
  defaultTab: string;
  workspace?: string;
}) {
  const caps = cluster.enabledCapabilities ?? [];
  const slots = (availability ?? []).filter((f) => f.startable > 0);
  return (
    <a
      className="card interactive"
      href={href({ view: "cluster", cluster: cluster.name, tab: defaultTab, workspace })}
      style={{ display: "block", color: "inherit" }}
    >
      <div className="card-head">
        <div>
          <span className="card-title">{cluster.displayName || cluster.name}</span>
          <div className="card-meta">
            {[cluster.name, cluster.region, cluster.kubernetesVersion].filter(Boolean).join(" · ")}
          </div>
        </div>
        <ClusterPill cluster={cluster} />
      </div>
      <div className="row" style={{ marginBottom: 4, gap: 5 }}>
        <Pill
          label={
            cluster.connectMode === "Tunnel"
              ? "Tunnel"
              : cluster.connectMode === "Local"
                ? "Local"
                : "Direct"
          }
        />
        {caps.slice(0, 3).map((cap) => (
          <Pill key={cap} label={cap} />
        ))}
        {caps.length > 3 ? <Pill label={`+${caps.length - 3}`} /> : null}
      </div>
      {slots.length > 0 ? (
        <div className="flavor-chips">
          {slots.slice(0, 4).map((s) => (
            <span key={`${s.pool}:${s.flavor}`} className="flavor-chip mono">
              {s.flavor} × {s.startable}
            </span>
          ))}
        </div>
      ) : null}
      {load ? (
        <Capacity load={load} />
      ) : (
        <div className="capacity">
          <div className="skeleton" style={{ marginTop: 12, width: "70%" }} />
        </div>
      )}
    </a>
  );
}

function Capacity({ load }: { load: ClusterLoad }) {
  if (load.error) {
    return (
      <div className="capacity mono" style={{ marginTop: 12, color: "var(--warning-deep)" }}>
        pods unavailable
      </div>
    );
  }
  const pct = load.podsTotal ? Math.round((load.podsRunning / load.podsTotal) * 100) : 0;
  return (
    <div className="capacity">
      <div className="meter-row">
        <span className="label">Running pods</span>
        <span className="value">
          {load.podsRunning}/{load.podsTotal}
        </span>
      </div>
      <div className="meter">
        <span style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}
