/**
 * Unified Volcengine Machine Learning Platform (MLP) Dashboard (`概览页`)
 * across both Layer 1 (`standalone`) and Layer 2 (`fleet`) runtime modes:
 *
 *   - Top full-bleed soft-blue Global Config capability strip (`如需更丰富能力可前往全局配置`)
 *   - Soft periwinkle-to-white atmospheric welcome hero (`24px` greeting + live cluster controls)
 *   - Interactive `快速入门 | 深度使用` tab switcher with Volcengine's signature
 *     hover-accordion 3-column diagonal gradient cards (`256deg` blue / indigo / cyan)
 *   - Operational KPI cards + Volcengine soft-grey (`#f6f8fa`) dual-column panels
 *     surfacing real ResourcePool GPU capacity, `/v1/inventory` discrete startable
 *     flavor slots, active workloads / federated cluster cards, and honest Layer 1/2/3
 *     architecture status notes.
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
  CompositeSearch,
  Empty,
  InlineFilterTabs,
  Meter,
  Metric,
  Notice,
  Pill,
  StatusBadge,
  timeAgo,
} from "../ui";
import { PauseIcon, PlayIcon, RefreshIcon } from "../icons";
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
type HeroMode = "quick" | "deep";

interface HeroCardSpec {
  key: string;
  tone: "dev" | "train" | "infer";
  speed: string;
  shortTitle: string;
  shortSub: string;
  fullTitle: string;
  fullDesc: string;
  ctaLabel: string;
  ctaHref: string;
  detailHref: string;
  count?: number;
}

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

/* ---- Shared Volcengine MLP Top Capability Banner ------------------------ */

function MlpTopConfigBanner({
  standalone,
  clusterCount,
  readyCount,
}: {
  standalone: boolean;
  clusterCount: number;
  readyCount: number;
}) {
  const { t } = useI18n();
  const caps = [
    { k: t("overview.bannerCap1K"), v: t("overview.bannerCap1V") },
    { k: t("overview.bannerCap2K"), v: t("overview.bannerCap2V") },
    { k: t("overview.bannerCap3K"), v: t("overview.bannerCap3V") },
    { k: t("overview.bannerCap4K"), v: t("overview.bannerCap4V") },
    { k: t("overview.bannerCap5K"), v: t("overview.bannerCap5V") },
  ];
  return (
    <div className="mlp-config-strip">
      <div className="mlp-config-strip-main">
        <div className="mlp-config-strip-title">
          <span>{t("overview.bannerPrefix")}</span>
          <a href={href({ view: "settings" })} className="mlp-config-highlight">
            {t("overview.bannerHighlight")}
          </a>
          <span>
            {standalone
              ? t("overview.bannerSuffixL1")
              : t("overview.bannerSuffixL2", { ready: readyCount, total: clusterCount })}
          </span>
        </div>
        <div className="mlp-config-caps">
          <span className="mlp-config-lead">{t("overview.bannerSubLead")}</span>
          {caps.map((item, idx) => (
            <span key={item.k} className="mlp-config-cap-item">
              {idx > 0 ? <span className="mlp-config-cap-div" aria-hidden="true" /> : null}
              <strong>{item.k}</strong>
              <span>{item.v}</span>
            </span>
          ))}
        </div>
      </div>
      <a href={href({ view: "settings" })} className="btn outline-primary btn-sm">
        {t("overview.goGlobalConfig")}
      </a>
    </div>
  );
}

/* ---- Shared Volcengine MLP Interactive 3-Card Hero Accordion ------------ */

function MlpHeroSection({
  mode,
  onModeChange,
  quickCards,
  deepCards,
}: {
  mode: HeroMode;
  onModeChange: (next: HeroMode) => void;
  quickCards: HeroCardSpec[];
  deepCards: HeroCardSpec[];
}) {
  const { t } = useI18n();
  const [activeIdx, setActiveIdx] = useState<number>(0);
  const cards = mode === "quick" ? quickCards : deepCards;

  return (
    <section className="stack" style={{ gap: 14 }}>
      <div className="mlp-hero-tabs" role="tablist" aria-label={t("overview.quickStartTitle")}>
        <button
          type="button"
          role="tab"
          aria-selected={mode === "quick"}
          className={`mlp-hero-tab ${mode === "quick" ? "active" : ""}`.trim()}
          onClick={() => {
            onModeChange("quick");
            setActiveIdx(0);
          }}
        >
          {t("overview.quickStartTitle")}
        </button>
        <span className="mlp-hero-tab-sep" aria-hidden="true" />
        <button
          type="button"
          role="tab"
          aria-selected={mode === "deep"}
          className={`mlp-hero-tab ${mode === "deep" ? "active" : ""}`.trim()}
          onClick={() => {
            onModeChange("deep");
            setActiveIdx(0);
          }}
        >
          {t("overview.deepUseTitle")}
        </button>
      </div>

      <div className={`mlp-hero-grid active-${activeIdx}`}>
        {cards.map((card, idx) => {
          const isExpanded = idx === activeIdx;
          return (
            <div
              key={card.key}
              className={`mlp-hero-card tone-${card.tone} ${isExpanded ? "is-expanded" : "is-compact"}`.trim()}
              onMouseEnter={() => setActiveIdx(idx)}
              onFocus={() => setActiveIdx(idx)}
            >
              <div className="mlp-hero-top">
                <span className="mlp-speed-label">
                  <span>{card.speed}</span>
                  <span className="mlp-bolt" aria-hidden="true">
                    ⚡
                  </span>
                </span>
                {card.count !== undefined && card.count > 0 ? (
                  <span className="mlp-count-chip">{card.count}</span>
                ) : null}
              </div>

              {isExpanded ? (
                <>
                  <div className="mlp-hero-title">{card.fullTitle}</div>
                  <div className="mlp-hero-desc">{card.fullDesc}</div>
                  <div className="mlp-hero-actions">
                    <a href={card.ctaHref} className="mlp-hero-btn-solid">
                      {card.ctaLabel}
                    </a>
                    <a href={card.detailHref} className="mlp-hero-btn-ghost">
                      <span>{t("overview.viewDetail")}</span>
                      <span aria-hidden="true">↗</span>
                    </a>
                  </div>
                </>
              ) : (
                <>
                  <div className="mlp-hero-short-title">{card.shortTitle}</div>
                  <div className="mlp-hero-short-sub">{card.shortSub}</div>
                  <div className="mlp-hero-actions is-compact-cta">
                    <a href={card.ctaHref} className="mlp-hero-btn-ghost">
                      <span>{card.ctaLabel}</span>
                      <span aria-hidden="true">→</span>
                    </a>
                  </div>
                </>
              )}
            </div>
          );
        })}
      </div>
    </section>
  );
}

/* ---- Layer 1: Standalone Console Overview -------------------------------- */

function StandaloneOverview({ fleet, workspace }: ViewProps) {
  const { t, tRes, locale } = useI18n();
  const [heroMode, setHeroMode] = useState<HeroMode>("quick");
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

  const tabLink = (tab: string) =>
    href({ view: "cluster", cluster: clusterName, tab, workspace: scopedWs });

  const quickCards: HeroCardSpec[] = [
    {
      key: "dev",
      tone: "dev",
      speed: t("overview.cardDevSpeed"),
      shortTitle: t("overview.cardDevShortTitle"),
      shortSub: t("overview.cardDevShortSub"),
      fullTitle: t("overview.cardDevTitle"),
      fullDesc: t("overview.cardDevDesc"),
      ctaLabel: t("overview.cardDevCta"),
      ctaHref: tabLink("devboxes"),
      detailHref: tabLink("devboxes"),
      count: devCount,
    },
    {
      key: "train",
      tone: "train",
      speed: t("overview.cardTrainSpeed"),
      shortTitle: t("overview.cardTrainShortTitle"),
      shortSub: t("overview.cardTrainShortSub"),
      fullTitle: t("overview.cardTrainTitle"),
      fullDesc: t("overview.cardTrainDesc"),
      ctaLabel: t("overview.cardTrainCta"),
      ctaHref: tabLink("trainjobs"),
      detailHref: tabLink("trainjobs"),
      count: trainCount,
    },
    {
      key: "infer",
      tone: "infer",
      speed: t("overview.cardInferSpeed"),
      shortTitle: t("overview.cardInferShortTitle"),
      shortSub: t("overview.cardInferShortSub"),
      fullTitle: t("overview.cardInferTitle"),
      fullDesc: t("overview.cardInferDesc"),
      ctaLabel: t("overview.cardInferCta"),
      ctaHref: tabLink("inferservices"),
      detailHref: tabLink("inferservices"),
      count: inferCount,
    },
  ];

  const deepCards: HeroCardSpec[] = [
    {
      key: "rl",
      tone: "dev",
      speed: t("overview.deepRlSpeed"),
      shortTitle: t("overview.deepRlShortTitle"),
      shortSub: t("overview.deepRlShortSub"),
      fullTitle: t("overview.deepRlTitle"),
      fullDesc: t("overview.deepRlDesc"),
      ctaLabel: t("overview.deepRlCta"),
      ctaHref: tabLink("rljobs"),
      detailHref: tabLink("rljobs"),
    },
    {
      key: "sbx",
      tone: "train",
      speed: t("overview.deepSbxSpeed"),
      shortTitle: t("overview.deepSbxShortTitle"),
      shortSub: t("overview.deepSbxShortSub"),
      fullTitle: t("overview.deepSbxTitle"),
      fullDesc: t("overview.deepSbxDesc"),
      ctaLabel: t("overview.deepSbxCta"),
      ctaHref: tabLink("sandboxclaims"),
      detailHref: tabLink("sandboxpools"),
    },
    {
      key: "asset",
      tone: "infer",
      speed: t("overview.deepAssetSpeed"),
      shortTitle: t("overview.deepAssetShortTitle"),
      shortSub: t("overview.deepAssetShortSub"),
      fullTitle: t("overview.deepAssetTitle"),
      fullDesc: t("overview.deepAssetDesc"),
      ctaLabel: t("overview.deepAssetCta"),
      ctaHref: tabLink("clusterimages"),
      detailHref: tabLink("benchmarksuites"),
    },
  ];

  const { telemetry } = fleet;
  const clusterDisplay = cluster?.displayName || clusterName || "local";

  return (
    <div className="pane-scroll mlp-dashboard-scroll">
      <MlpTopConfigBanner standalone clusterCount={1} readyCount={cluster?.ready ? 1 : 0} />

      <div className="mlp-hero-wash">
        <div className="mlp-container stack" style={{ gap: 22 }}>
          {fleet.error ? <Notice kind="error" message={fleet.error} /> : null}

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
          </section>

          <MlpHeroSection
            mode={heroMode}
            onModeChange={setHeroMode}
            quickCards={quickCards}
            deepCards={deepCards}
          />
        </div>
      </div>

      <div className="mlp-container stack" style={{ gap: 22, paddingTop: 4, paddingBottom: 36 }}>
        {/* Operational KPI Strip */}
        <div className="grid metrics">
          {poolStats.gpusTotal > 0 ? (
            <Metric
              accent="blue"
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
                : `${tRes("devboxes")} ${devCount} · ${tRes("trainjobs")} ${trainCount} · ${tRes("inferservices")} ${inferCount}`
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

        {/* Volcengine MLP Dual-Column Grey Surface Section (`最佳实践` + `产品动态` aesthetic) */}
        <div className="mlp-bento-columns">
          {/* Left Column: Resource Groups & Active Workloads */}
          <div className="stack" style={{ gap: 18 }}>
            <section className="stack" style={{ gap: 10 }}>
              <div className="spread">
                <h2 className="mlp-panel-heading">{t("overview.sectionPools")}</h2>
                {clusterName && !fleet.capabilities.isRegularUser ? (
                  <a href={tabLink("resourcepools")} className="link-inline">
                    {t("overview.viewAll")} →
                  </a>
                ) : null}
              </div>

              <div className="mlp-soft-panel">
                {pools.pending && !pools.data ? (
                  <div className="stack">
                    <div className="skeleton" style={{ width: "45%" }} />
                    <div className="skeleton" style={{ width: "70%" }} />
                  </div>
                ) : poolList.length === 0 ? (
                  <div className="mlp-soft-empty">{t("overview.noPoolsBody")}</div>
                ) : (
                  <div className="mlp-pool-list">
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
                        <div key={m.name} className="mlp-pool-item">
                          <div className="spread">
                            <div>
                              <span className="mlp-pool-name">{disp}</span>
                              <span className="mlp-pool-meta mono">
                                {m.name} · {pm.totalNodes} {locale === "zh" ? "节点" : "nodes"}
                              </span>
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
                <h2 className="mlp-panel-heading">{t("overview.sectionWorkloads")}</h2>
                <Pill label={workspace || t("shell.allWorkspacesPlaceholder")} />
              </div>

              {needsWorkspace ? (
                <div className="mlp-soft-panel">
                  <div className="mlp-soft-empty">{t("overview.selectWsHint")}</div>
                </div>
              ) : workloads.pending && !workloads.data ? (
                <div className="mlp-soft-panel stack">
                  <div className="skeleton" style={{ width: "50%" }} />
                  <div className="skeleton" style={{ width: "75%" }} />
                </div>
              ) : workloadRows.length === 0 ? (
                <div className="mlp-soft-panel">
                  <div className="mlp-soft-empty">{t("overview.noWorkloadsBody")}</div>
                </div>
              ) : (
                <div className="ve-table-box">
                  <table className="mac-table">
                    <thead>
                      <tr>
                        <th>{t("common.name")}</th>
                        <th>{locale === "zh" ? "负载类型" : "Type"}</th>
                        <th>{locale === "zh" ? "计算规格" : "Spec"}</th>
                        <th>{t("common.status")}</th>
                        <th>{t("common.age")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {workloadRows.slice(0, 6).map((w) => (
                        <tr key={`${w.tab}:${w.namespace ?? ""}/${w.name}`}>
                          <td>
                            <a className="ve-table-link" href={tabLink(w.tab)}>
                              {w.name}
                            </a>
                            {w.namespace ? <div className="ve-cell-sub mono">{w.namespace}</div> : null}
                          </td>
                          <td className="muted">{w.kindLabel}</td>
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

          {/* Right Column: Volcengine Timeline (`产品动态` aesthetic) & Quick Guides */}
          <div className="stack" style={{ gap: 18 }}>
            <section className="stack" style={{ gap: 10 }}>
              <div className="spread">
                <h2 className="mlp-panel-heading">{t("overview.platformNotes")}</h2>
                <a href={href({ view: "settings" })} className="link-inline">
                  {t("overview.viewCapabilities")} →
                </a>
              </div>
              <div className="mlp-soft-panel">
                <div className="mlp-timeline">
                  <div className="mlp-timeline-item">
                    <div className="mlp-timeline-head">
                      <span className="mlp-timeline-date mono">Layer 1</span>
                      <span className="mlp-timeline-tag">{t("settings.capActive")}</span>
                    </div>
                    <div className="mlp-timeline-title">{t("settings.capRow1")}</div>
                    <div className="mlp-timeline-sub">{t("settings.capRow4")}</div>
                  </div>
                  <div className="mlp-timeline-item">
                    <div className="mlp-timeline-head">
                      <span className="mlp-timeline-date mono">Edge STS</span>
                      <span className="mlp-timeline-tag">{t("settings.capEdge")}</span>
                    </div>
                    <div className="mlp-timeline-title">{t("settings.capRow5")}</div>
                    <div className="mlp-timeline-sub">15m Ed25519 STS JWT · JWKS</div>
                  </div>
                  <div className="mlp-timeline-item">
                    <div className="mlp-timeline-head">
                      <span className="mlp-timeline-date mono">Layer 2</span>
                      <span className="mlp-timeline-tag is-muted">{t("settings.capL2Only")}</span>
                    </div>
                    <div className="mlp-timeline-title">{t("settings.capRow3")}</div>
                  </div>
                  <div className="mlp-timeline-item">
                    <div className="mlp-timeline-head">
                      <span className="mlp-timeline-date mono">Layer 3</span>
                      <span className="mlp-timeline-tag is-muted">{t("settings.capL3")}</span>
                    </div>
                    <div className="mlp-timeline-title">{t("settings.capRow6")}</div>
                  </div>
                </div>
              </div>
            </section>

            <section className="stack" style={{ gap: 10 }}>
              <h2 className="mlp-panel-heading">{t("overview.quickGuide")}</h2>
              <div className="mlp-guide-strip">
                <a href={href({ view: "settings" })} className="mlp-guide-item">
                  <span>{t("nav.globalConfig")}</span>
                  <span className="mlp-guide-arrow">↗</span>
                </a>
                <a href={tabLink("queues")} className="mlp-guide-item">
                  <span>{tRes("queues")}</span>
                  <span className="mlp-guide-arrow">↗</span>
                </a>
                <a href={href({ view: "workspace" })} className="mlp-guide-item">
                  <span>{t("nav.workspaces")}</span>
                  <span className="mlp-guide-arrow">↗</span>
                </a>
                <a href={href({ view: "metering", workspace: scopedWs })} className="mlp-guide-item">
                  <span>{t("nav.metering")}</span>
                  <span className="mlp-guide-arrow">↗</span>
                </a>
                {fleet.capabilities.canViewTenants ? (
                  <a href={href({ view: "tenants" })} className="mlp-guide-item">
                    <span>
                      {fleet.capabilities.canManageTenants ? t("nav.tenants") : t("nav.myTenant")}
                    </span>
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
          </div>
        </div>
      </div>
    </div>
  );
}

/* ---- Layer 2: Multi-Cluster Fleet Overview ------------------------------- */

function FleetOverview({ fleet, workspace }: ViewProps) {
  const { t, locale } = useI18n();
  const [heroMode, setHeroMode] = useState<HeroMode>("quick");
  const { clusters, error } = fleet;
  const ready = clusters.filter((c) => c.ready);
  const tunneled = clusters.filter((c) => c.connectMode === "Tunnel" && c.agentConnected);
  const [loads, setLoads] = useState<Record<string, ClusterLoad>>({});
  const [search, setSearch] = useState("");
  const [modeFilter, setModeFilter] = useState<ClusterFilter>("all");
  const scopedWs = workspace || undefined;
  const primaryCluster = (ready[0] ?? clusters[0])?.name ?? "";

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

  const tabLink = (tab: string) =>
    primaryCluster
      ? href({ view: "cluster", cluster: primaryCluster, tab, workspace: scopedWs })
      : href({ view: "workspace" });

  const quickCards: HeroCardSpec[] = [
    {
      key: "dev",
      tone: "dev",
      speed: t("overview.cardDevSpeed"),
      shortTitle: t("overview.cardDevShortTitle"),
      shortSub: t("overview.cardDevShortSub"),
      fullTitle: t("overview.cardDevTitle"),
      fullDesc: t("overview.cardDevDesc"),
      ctaLabel: t("overview.cardDevCta"),
      ctaHref: tabLink("devboxes"),
      detailHref: tabLink("devboxes"),
    },
    {
      key: "train",
      tone: "train",
      speed: t("overview.cardTrainSpeed"),
      shortTitle: t("overview.cardTrainShortTitle"),
      shortSub: t("overview.cardTrainShortSub"),
      fullTitle: t("overview.cardTrainTitle"),
      fullDesc: t("overview.cardTrainDesc"),
      ctaLabel: t("overview.cardTrainCta"),
      ctaHref: tabLink("trainjobs"),
      detailHref: tabLink("trainjobs"),
    },
    {
      key: "infer",
      tone: "infer",
      speed: t("overview.cardInferSpeed"),
      shortTitle: t("overview.cardInferShortTitle"),
      shortSub: t("overview.cardInferShortSub"),
      fullTitle: t("overview.cardInferTitle"),
      fullDesc: t("overview.cardInferDesc"),
      ctaLabel: t("overview.cardInferCta"),
      ctaHref: tabLink("inferservices"),
      detailHref: tabLink("inferservices"),
    },
  ];

  const deepCards: HeroCardSpec[] = [
    {
      key: "fleet-rq",
      tone: "dev",
      speed: t("overview.deepFleetSpeed"),
      shortTitle: t("overview.deepFleetShortTitle"),
      shortSub: t("overview.deepFleetShortSub"),
      fullTitle: t("overview.deepFleetTitle"),
      fullDesc: t("overview.deepFleetDesc"),
      ctaLabel: t("overview.deepFleetCta"),
      ctaHref: tabLink("queues"),
      detailHref: href({ view: "workspace" }),
    },
    {
      key: "rl",
      tone: "train",
      speed: t("overview.deepRlSpeed"),
      shortTitle: t("overview.deepRlShortTitle"),
      shortSub: t("overview.deepRlShortSub"),
      fullTitle: t("overview.deepRlTitle"),
      fullDesc: t("overview.deepRlDesc"),
      ctaLabel: t("overview.deepRlCta"),
      ctaHref: tabLink("rljobs"),
      detailHref: tabLink("rljobs"),
    },
    {
      key: "sbx",
      tone: "infer",
      speed: t("overview.deepSbxSpeed"),
      shortTitle: t("overview.deepSbxShortTitle"),
      shortSub: t("overview.deepSbxShortSub"),
      fullTitle: t("overview.deepSbxTitle"),
      fullDesc: t("overview.deepSbxDesc"),
      ctaLabel: t("overview.deepSbxCta"),
      ctaHref: tabLink("sandboxclaims"),
      detailHref: tabLink("sandboxpools"),
    },
  ];

  return (
    <div className="pane-scroll mlp-dashboard-scroll">
      <MlpTopConfigBanner
        standalone={false}
        clusterCount={clusters.length}
        readyCount={ready.length}
      />

      <div className="mlp-hero-wash">
        <div className="mlp-container stack" style={{ gap: 22 }}>
          {error ? (
            <Notice
              kind="error"
              message={`Fleet unavailable: ${error}`}
              hint="The hub may be starting, or your API key may have been rotated."
            />
          ) : null}

          <section className="mlp-welcome-row">
            <div className="mlp-welcome">
              <h1 className="mlp-welcome-title">{t("overview.welcomeL2")}</h1>
              <p className="mlp-welcome-desc">{t("overview.welcomeDescL2")}</p>
            </div>
            <div className="mlp-welcome-controls">
              <Pill label={t("layer.l2Short")} tone="live" />
              <button
                type="button"
                className="ve-refresh-btn"
                disabled={inv.pending}
                onClick={() => {
                  fleet.reload();
                  inv.reload();
                }}
                title={t("common.refresh")}
                aria-label={t("common.refresh")}
              >
                <RefreshIcon spin={inv.pending} />
              </button>
            </div>
          </section>

          <MlpHeroSection
            mode={heroMode}
            onModeChange={setHeroMode}
            quickCards={quickCards}
            deepCards={deepCards}
          />
        </div>
      </div>

      <div className="mlp-container stack" style={{ gap: 22, paddingTop: 4, paddingBottom: 36 }}>
        <div className="grid metrics">
          <Metric
            accent="blue"
            label={t("shell.clusters")}
            value={`${ready.length}/${clusters.length}`}
            foot={
              ready.length === clusters.length
                ? locale === "zh"
                  ? "全部集群连接正常"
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
            label={locale === "zh" ? "反向隧道 Agent" : "Live tunnel agents"}
            value={String(tunneled.length)}
            foot="outbound mTLS :9443"
          />
          <Metric
            accent="teal"
            label={t("nav.workspaces")}
            value={String(fleet.workspaces.length)}
            foot={
              fleet.capabilities.canViewTenants
                ? `${fleet.tenants.length} ${t("shell.tenant")}`
                : "global namespaces"
            }
          />
        </div>

        {/* Fleet Startable Inventory Bar */}
        {fleetSlots.topFlavors.length > 0 ? (
          <div className="mlp-soft-panel" style={{ padding: "14px 18px" }}>
            <div className="spread" style={{ marginBottom: 8 }}>
              <span className="mlp-panel-heading" style={{ fontSize: 14 }}>
                {t("overview.sectionInventory")}
              </span>
              {primaryCluster ? (
                <a href={tabLink("queues")} className="link-inline">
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

        {/* Searchable & Filterable Federated Clusters Section */}
        <section className="stack" style={{ gap: 12 }}>
          <div className="spread" style={{ flexWrap: "wrap", gap: 10 }}>
            <div className="row" style={{ gap: 14 }}>
              <h2 className="mlp-panel-heading">{t("overview.sectionClusters")}</h2>
              <InlineFilterTabs<ClusterFilter>
                value={modeFilter}
                onChange={setModeFilter}
                ariaLabel={t("shell.clusters")}
                options={[
                  { id: "all", label: t("common.all"), count: clusters.length },
                  { id: "ready", label: t("common.ready"), count: ready.length },
                  { id: "tunnel", label: "Tunnel" },
                  { id: "direct", label: "Direct" },
                ]}
              />
            </div>
            <div className="row" style={{ gap: 8 }}>
              <CompositeSearch
                value={search}
                onChange={setSearch}
                placeholder={locale === "zh" ? "输入集群名或地域以搜索" : "Search cluster or region"}
              />
            </div>
          </div>

          {filteredClusters.length === 0 ? (
            <Empty
              title={t("empty.noData")}
              tips={[
                clusters.length > 0
                  ? t("empty.tipSwitchAll")
                  : locale === "zh"
                    ? "执行 kpctl cluster join --name <cluster> 注册并接入算力集群"
                    : "Register a cluster with `kpctl cluster join --name <cluster>`",
              ]}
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

        {/* Bottom Quick Guides */}
        <section className="stack" style={{ gap: 10 }}>
          <h2 className="mlp-panel-heading">{t("overview.quickGuide")}</h2>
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
                <span>
                  {fleet.capabilities.canManageTenants ? t("nav.tenants") : t("nav.myTenant")}
                </span>
                <span className="mlp-guide-arrow">↗</span>
              </a>
            ) : null}
            <a href={href({ view: "metering", workspace: scopedWs })} className="mlp-guide-item">
              <span>{t("nav.metering")}</span>
              <span className="mlp-guide-arrow">↗</span>
            </a>
          </div>
        </section>
      </div>
    </div>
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
          <span className="card-title" style={{ color: "var(--ve-blue)" }}>
            {cluster.displayName || cluster.name}
          </span>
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
