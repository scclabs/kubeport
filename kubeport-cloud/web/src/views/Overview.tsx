/**
 * Minimal Single-Cluster Dashboard (`概览`):
 *   - Clean PageHeader with cluster status pill and refresh/pause controls
 *   - Neutral 4-column operational KPI strip (GPUs/Nodes, Workloads, Pods, Workspaces)
 *   - Compact monochrome quick-entry cards for core workloads (DevBox, TrainJob, InferService)
 *   - Dual-column live operational panels: Resource Groups & Active Workloads
 */

import { useEffect, useMemo } from "react";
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
  Meter,
  Metric,
  Notice,
  PageHeader,
  Pill,
  StatusBadge,
  timeAgo,
} from "../ui";
import { PauseIcon, PlayIcon, RefreshIcon } from "../icons";
import { useI18n } from "../i18n";
import { getPath, metaOf, phaseOf, poolMetrics } from "../resources/definitions";

interface WorkloadRow {
  tab: "devboxes" | "trainjobs" | "inferservices";
  kindLabel: string;
  cluster: string;
  name: string;
  namespace?: string;
  phase: string;
  createdAt?: string;
  detail: string;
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
  const scopedWs = workspace || undefined;
  const needsWorkspace = !workspace && !fleet.capabilities.canViewAllScopes;

  const pools = useAsync(
    () => (clusterName ? listFleetResourcePools({ workspace: scopedWs }) : Promise.resolve(null)),
    [clusterName, scopedWs],
  );
  const inventory = useAsync(
    () => (clusterName ? getInventory() : Promise.resolve(undefined)),
    [clusterName],
  );
  const workloads = useAsync(async () => {
    if (!clusterName || needsWorkspace) {
      return { devboxes: [], trainjobs: [], inferservices: [] };
    }
    const [devRes, trainRes, inferRes] = await Promise.allSettled([
      listFleetKind("devboxes", { workspace: scopedWs }),
      listFleetKind("trainjobs", { workspace: scopedWs }),
      listFleetKind("inferservices", { workspace: scopedWs }),
    ]);
    return {
      devboxes: devRes.status === "fulfilled" ? devRes.value.items ?? [] : [],
      trainjobs: trainRes.status === "fulfilled" ? trainRes.value.items ?? [] : [],
      inferservices: inferRes.status === "fulfilled" ? inferRes.value.items ?? [] : [],
    };
  }, [clusterName, scopedWs, needsWorkspace]);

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
        detail: [getPath(o, "spec.resourcePool"), getPath(o, "spec.instanceType")]
          .filter(Boolean)
          .join(" · "),
      });
    }
    for (const entry of data.trainjobs) {
      const o = entry.object;
      const m = metaOf(o);
      rows.push({
        tab: "trainjobs",
        kindLabel: tRes("trainjobs", "TrainJob"),
        cluster: entry.cluster,
        name: m.name,
        namespace: m.namespace,
        phase: phaseOf(o) || "Pending",
        createdAt: m.creationTimestamp,
        detail: [getPath(o, "spec.framework"), getPath(o, "spec.resourcePool")]
          .filter(Boolean)
          .join(" · "),
      });
    }
    for (const entry of data.inferservices) {
      const o = entry.object;
      const m = metaOf(o);
      const ready = Number(getPath(o, "status.readyReplicas") ?? 0);
      const desired = Number(getPath(o, "spec.replicas") ?? 0);
      rows.push({
        tab: "inferservices",
        kindLabel: tRes("inferservices", "InferService"),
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
  const trainCount = workloads.data?.trainjobs.length ?? 0;
  const inferCount = workloads.data?.inferservices.length ?? 0;
  const totalWorkloads = devCount + trainCount + inferCount;
  const activeWorkloads = useMemo(
    () => workloadRows.filter((w) => isWorkloadActive(w.phase)).length,
    [workloadRows],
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

  const quickEntries = [
    {
      key: "devboxes",
      title: tRes("devboxes", "DevBoxes"),
      desc: t("overview.qaDevBoxSub"),
      href: tabLink("devboxes"),
      count: needsWorkspace ? undefined : devCount,
    },
    {
      key: "trainjobs",
      title: tRes("trainjobs", "Training Jobs"),
      desc: t("overview.qaTrainSub"),
      href: tabLink("trainjobs"),
      count: needsWorkspace ? undefined : trainCount,
    },
    {
      key: "inferservices",
      title: tRes("inferservices", "Inference Services"),
      desc: t("overview.qaInferSub"),
      href: tabLink("inferservices"),
      count: needsWorkspace ? undefined : inferCount,
    },
  ];

  const { telemetry } = fleet;

  const clusterCount = fleet.clusters?.length ?? 0;
  const onlineClusters = (fleet.overviewClusters ?? []).filter((c) => c.reachable).length;
  const showClusterCol = clusterCount > 0 || workloadRows.some((w) => Boolean(w.cluster));

  return (
    <div className="pane-scroll">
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
          <div className="row" style={{ gap: 6 }}>
            <button
              type="button"
              className="ve-refresh-btn"
              disabled={pools.pending || workloads.pending}
              onClick={refreshAll}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshIcon spin={pools.pending || workloads.pending} />
            </button>
            <button
              type="button"
              className={`ve-refresh-btn ${fleet.telemetry.paused ? "is-paused" : ""}`.trim()}
              onClick={fleet.telemetry.togglePause}
              title={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
              aria-label={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
            >
              {fleet.telemetry.paused ? <PlayIcon /> : <PauseIcon />}
            </button>
          </div>
        }
      />

      <div className="ve-page-body stack" style={{ gap: 20 }}>
        {fleet.error ? <Notice kind="error" message={fleet.error} /> : null}

        {/* Neutral KPI Strip */}
        <div className="grid metrics">
          {poolStats.gpusTotal > 0 ? (
            <Metric
              label={t("overview.kpiGpu")}
              value={`${poolStats.gpusUsed}/${poolStats.gpusTotal}`}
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
              foot={`${poolList.length} ${t("nav.resourcepools")}`}
            />
          )}
          <Metric
            label={t("overview.kpiWorkloads")}
            value={needsWorkspace ? "—" : String(activeWorkloads)}
            foot={
              needsWorkspace
                ? t("cluster.wsRequiredTitle")
                : `${tRes("devboxes")} ${devCount} · ${tRes("trainjobs")} ${trainCount} · ${tRes("inferservices")} ${inferCount} (${locale === "zh" ? `共 ${totalWorkloads}` : `${totalWorkloads} total`})`
            }
          />
          <Metric
            label={t("overview.kpiPods")}
            value={
              telemetry.podsTotal !== undefined
                ? `${telemetry.podsRunning ?? 0}/${telemetry.podsTotal}`
                : "—"
            }
            foot={cluster?.kubernetesVersion || cluster?.phase || "—"}
          />
          <Metric
            label={t("nav.workspaces")}
            value={String(fleet.workspaces.length)}
            foot={workspace || t("shell.allWorkspacesPlaceholder")}
          />
        </div>

        {/* Compact Monochrome Workload Entry Cards */}
        <div className="ov-quick-grid">
          {quickEntries.map((item) => (
            <a key={item.key} href={item.href} className="ov-quick-card">
              <div className="spread">
                <span className="ov-quick-title">{item.title}</span>
                <span className="ov-quick-meta">
                  {item.count !== undefined ? <span className="mono">{item.count}</span> : null}
                  <span className="ov-quick-arrow" aria-hidden="true">→</span>
                </span>
              </div>
              <div className="ov-quick-desc">{item.desc}</div>
            </a>
          ))}
        </div>

        {/* Operational Panels */}
        <div className="ov-columns">
          <section className="stack" style={{ gap: 10 }}>
            <div className="spread">
              <h2 className="ov-section-title">{t("overview.sectionPools")}</h2>
              {clusterName && !fleet.capabilities.isRegularUser ? (
                <a href={tabLink("resourcepools")} className="link-inline">
                  {t("overview.viewAll")} →
                </a>
              ) : null}
            </div>

            <div className="card" style={{ padding: 16 }}>
              {pools.pending && !pools.data ? (
                <div className="stack">
                  <div className="skeleton" style={{ width: "45%" }} />
                  <div className="skeleton" style={{ width: "70%" }} />
                </div>
              ) : poolEntries.length === 0 ? (
                <div className="mlp-soft-empty">{t("overview.noPoolsBody")}</div>
              ) : (
                <div className="mlp-pool-list">
                  {poolEntries.map((entry) => {
                    const p = entry.object;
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
                    const invSlots = (
                      (entry.cluster ? flavorByPool.get(`${entry.cluster}/${m.name}`) : undefined) ??
                      flavorByPool.get(m.name) ??
                      []
                    ).filter((f) => f.startable > 0);
                    const slotChips =
                      crdSlots.length > 0
                        ? crdSlots.map(([flavor, count]) => ({ flavor, count }))
                        : invSlots.map((f) => ({ flavor: f.flavor, count: f.startable }));

                    return (
                      <div key={`${entry.cluster}/${m.name}`} className="mlp-pool-item">
                        <div className="spread">
                          <div>
                            <span className="mlp-pool-name">{disp}</span>
                            <span className="mlp-pool-meta mono">
                              {m.name} · {pm.totalNodes} {locale === "zh" ? "节点" : "nodes"}
                            </span>
                          </div>
                          <div className="row" style={{ gap: 4 }}>
                            {entry.cluster ? (
                              <Pill
                                label={entry.region ? `${entry.region} · ${entry.cluster}` : entry.cluster}
                                tone="live"
                              />
                            ) : null}
                            {mode ? <Pill label={mode} /> : null}
                            {rdma ? <Pill label="RDMA" /> : null}
                          </div>
                        </div>
                        {pm.totalGPU > 0 ? (
                          <Meter
                            label={
                              locale === "zh"
                                ? `GPU 已分配（空闲 ${pm.freeGPU} 卡）`
                                : `GPUs allocated (${pm.freeGPU} free)`
                            }
                            used={pm.allocatedGPU}
                            total={pm.totalGPU}
                          />
                        ) : null}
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
            </div>
          </section>

          <section className="stack" style={{ gap: 10 }}>
            <div className="spread">
              <h2 className="ov-section-title">{t("overview.sectionWorkloads")}</h2>
              <span className="muted" style={{ fontSize: 12 }}>
                {needsWorkspace ? "—" : `${workloadRows.length}`}
              </span>
            </div>

            {needsWorkspace ? (
              <div className="card" style={{ padding: 16 }}>
                <div className="mlp-soft-empty">{t("overview.selectWsHint")}</div>
              </div>
            ) : workloads.pending && !workloads.data ? (
              <div className="card stack" style={{ padding: 16 }}>
                <div className="skeleton" style={{ width: "50%" }} />
                <div className="skeleton" style={{ width: "75%" }} />
              </div>
            ) : workloadRows.length === 0 ? (
              <div className="card" style={{ padding: 16 }}>
                <div className="mlp-soft-empty">{t("overview.noWorkloadsBody")}</div>
              </div>
            ) : (
              <div className="ve-table-box">
                <table className="mac-table">
                  <thead>
                    <tr>
                      <th>{t("common.name")}</th>
                      <th>{locale === "zh" ? "类型" : "Type"}</th>
                      {showClusterCol ? <th>{locale === "zh" ? "所属集群" : "Cluster"}</th> : null}
                      <th>{locale === "zh" ? "规格" : "Spec"}</th>
                      <th>{t("common.status")}</th>
                      <th>{t("common.age")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {workloadRows.slice(0, 8).map((w) => (
                      <tr key={`${w.tab}:${w.cluster}:${w.namespace ?? ""}/${w.name}`}>
                        <td>
                          <a
                            className="ve-table-link"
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
                          {w.namespace ? <div className="ve-cell-sub mono">{w.namespace}</div> : null}
                        </td>
                        <td className="muted">{w.kindLabel}</td>
                        {showClusterCol ? (
                          <td className="mono">{w.cluster || "—"}</td>
                        ) : null}
                        <td className={`mono ${!w.detail ? "cell-zero" : ""}`.trim()}>
                          {w.detail || "-"}
                        </td>
                        <td>
                          <StatusBadge phase={w.phase} />
                        </td>
                        <td className="mono muted">{timeAgo(w.createdAt)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        </div>
      </div>
    </div>
  );
}
