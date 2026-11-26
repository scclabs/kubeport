/**
 * Volcengine Machine Learning Platform (MLP) Metering & Unified Instance Specs / Pricing View (`用量与定价`):
 *   - Sub-tab 1 (`usage`): Cluster usage statistics & estimated cost
 *     broken down by InstanceType / ResourcePool / Metric (`byInstanceType`).
 *   - Sub-tab 2 (`pricing`, Platform Admin only): Unified `InstanceType` +
 *     `spec.isResourceSpec` + `spec.referencePrice` management backed directly
 *     by Kubernetes `InstanceType` CRDs, with one-click hardware probing &
 *     Volcengine reference rate seeding (`POST /api/v1/pricing?action=sync`).
 *     Raw physical metering outbox (`/v1/metering/records`) remains pricing-free.
 */

import { useEffect, useMemo, useState } from "react";
import {
  applyManifest,
  deleteKind,
  deleteSpecPrice,
  listFleetKind,
  listSpecPrices,
  syncSpecPrices,
  upsertSpecPrice,
  type ManagedCluster,
  type SpecPrice,
  type SpecPriceInput,
  type SyncSpecPricesResult,
  usageTotals,
} from "../api";
import { getPath, stripServerFields } from "../resources/definitions";
import { href, navigate } from "../router";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { ViewProps } from "../viewprops";
import {
  ActionFilterBar,
  Empty,
  InlineFilterTabs,
  Metric,
  Notice,
  PageHeader,
  Pill,
  type Tone,
} from "../ui";
import { CloseIcon, PlusIcon, RefreshIcon } from "../icons";
import { useI18n, type Locale } from "../i18n";
import { notify } from "../toast";

type RangePreset = "today" | "7d" | "30d" | "mtd" | "custom";

const SPEC_METRIC_OPTIONS = ["gpu-hour", "cpu-hour"];
const PRICING_RULE_METRICS = [
  "gateway-hour",
  "gpu-hour",
  "cpu-hour",
  "storage-gib-hour",
  "sandbox-second",
  "registry-gib",
  "object-gib",
  "ai-input-token-1m",
  "ai-cached-input-token-1m",
  "ai-output-token-1m",
  "ai-reasoning-token-1m",
] as const;

function metricDisplayLabel(locale: Locale, metric: string): string {
  const zh = locale === "zh";
  switch (metric) {
    case "gpu-hour":
      return zh ? "GPU 卡·时 (gpu-hour)" : "GPU Hours (gpu-hour)";
    case "cpu-hour":
      return zh ? "CPU 核·时 (cpu-hour)" : "CPU Core-Hours (cpu-hour)";
    case "storage-gib-hour":
      return zh ? "存储容量·时 (storage-gib-hour)" : "Storage GiB·h (storage-gib-hour)";
    case "gateway-hour":
      return zh ? "独占网关·时 (gateway-hour)" : "Dedicated Gateway Hours (gateway-hour)";
    case "sandbox-second":
      return zh ? "沙箱·秒 (sandbox-second)" : "Sandbox Seconds (sandbox-second)";
    case "registry-gib":
      return zh ? "镜像仓库空间 (registry-gib)" : "Registry GiB (registry-gib)";
    case "object-gib":
      return zh ? "对象存储空间 (object-gib)" : "Object Storage GiB (object-gib)";
    case "ai-input-token-1m":
      return zh ? "AI 输入 Token / 百万 (ai-input-token-1m)" : "AI Input / 1M Tokens (ai-input-token-1m)";
    case "ai-cached-input-token-1m":
      return zh
        ? "AI 缓存命中输入 / 百万 (ai-cached-input-token-1m)"
        : "AI Cached Input / 1M Tokens (ai-cached-input-token-1m)";
    case "ai-output-token-1m":
      return zh ? "AI 输出 Token / 百万 (ai-output-token-1m)" : "AI Output / 1M Tokens (ai-output-token-1m)";
    case "ai-reasoning-token-1m":
      return zh ? "AI 推理 Token / 百万 (ai-reasoning-token-1m)" : "AI Reasoning / 1M Tokens (ai-reasoning-token-1m)";
    default:
      return metric;
  }
}

interface ParsedInstanceSpec {
  cluster?: string;
  region?: string;
  raw: Record<string, unknown>;
  name: string;
  displayName: string;
  cpu: number;
  memory: string;
  gpu: number;
  gpuType: string;
  isResourceSpec: boolean;
  autoManaged: boolean;
  refMetric: string;
  refUnitPrice: string;
  refCurrency: string;
  refSource: string;
  refDescription: string;
}

function parseInstanceSpec(
  obj: Record<string, unknown>,
  priceBySpec?: Map<string, SpecPrice>,
  clusterMeta?: { cluster?: string; region?: string },
): ParsedInstanceSpec {
  const name = String(getPath(obj, "metadata.name") ?? "");
  const displayName = String(getPath(obj, "spec.displayName") ?? "");
  const cpuRaw = getPath(obj, "spec.cpu");
  const cpu = typeof cpuRaw === "number" ? cpuRaw : Number(cpuRaw ?? 0) || 0;
  const memory = String(getPath(obj, "spec.memory") ?? "");
  const gpuRaw = getPath(obj, "spec.gpu");
  const gpu = typeof gpuRaw === "number" ? gpuRaw : Number(gpuRaw ?? 0) || 0;
  const gpuType = String(getPath(obj, "spec.gpuType") ?? "");
  const isResourceSpec = getPath(obj, "spec.isResourceSpec") === true;
  const autoManaged =
    getPath(obj, "metadata.annotations.kubeport.scclabs.dev/auto-managed") === "true" ||
    String(
      ((obj.metadata as { annotations?: Record<string, string> } | undefined)?.annotations ?? {})[
        "kubeport.scclabs.dev/auto-managed"
      ] ?? "",
    ) === "true";
  const cl = clusterMeta?.cluster;
  const rule = (cl ? priceBySpec?.get(`${cl}:${name}`) : undefined) ?? priceBySpec?.get(name);
  const refMetric = rule?.metric || (gpu > 0 ? "gpu-hour" : "cpu-hour");
  const refUnitPrice = (rule?.unitPrice ?? "").trim();
  const refCurrency = (rule?.currency ?? "CNY").trim() || "CNY";
  const refSource = rule ? "manual" : "";
  const refDescription = (rule?.description ?? "").trim();
  return {
    cluster: cl,
    region: clusterMeta?.region,
    raw: obj,
    name,
    displayName,
    cpu,
    memory,
    gpu,
    gpuType,
    isResourceSpec,
    autoManaged,
    refMetric,
    refUnitPrice,
    refCurrency,
    refSource,
    refDescription,
  };
}

function estimateHourlyCost(spec: ParsedInstanceSpec): string {
  if (!spec.refUnitPrice) return "";
  const unit = Number(spec.refUnitPrice);
  if (!Number.isFinite(unit) || unit < 0) return "";
  const mult = spec.refMetric === "gpu-hour" ? Math.max(spec.gpu, 1) : Math.max(spec.cpu, 1);
  return `${(unit * mult).toFixed(2)} ${spec.refCurrency}/h`;
}

function isoDate(d: Date): string {
  return d.toISOString().slice(0, 10);
}

function daysAgo(n: number): string {
  const d = new Date();
  d.setUTCDate(d.getUTCDate() - n);
  return isoDate(d);
}

function startOfMonth(): string {
  const d = new Date();
  return isoDate(new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1)));
}

function endOfDay(day: string): string | undefined {
  const t = new Date(`${day}T00:00:00Z`).getTime();
  if (Number.isNaN(t)) {
    return undefined;
  }
  return new Date(t + 24 * 3600 * 1000).toISOString();
}

export function MeteringView({ fleet, workspace }: ViewProps) {
  const { t } = useI18n();
  const clusterReady = Boolean(fleet.cluster ?? fleet.version?.cluster);

  return (
    <div className="pane-scroll">
      <PageHeader
        title={t("metering.title")}
        badges={<Pill label={workspace ? `${t("shell.workspaceFull")}: ${workspace}` : t("cluster.allWsTag")} />}
        extra={
          clusterReady ? (
            <a
              className="ve-doc-link"
              href={href({
                view: "resource",
                tab: "usagerecords",
                workspace: workspace || undefined,
              })}
            >
              <span>{t("metering.records")} ↗</span>
            </a>
          ) : null
        }
      />

      <UsageStatsTab fleet={fleet} workspace={workspace} />
    </div>
  );
}

export function PricingView({ fleet }: ViewProps) {
  const { t, tRole } = useI18n();
  const caps = fleet.capabilities;
  const clusterReady = Boolean(fleet.cluster ?? fleet.version?.cluster);

  if (!caps.canManagePricing) {
    return (
      <div className="pane-scroll">
        <PageHeader title={t("nav.pricing")} subtitle={t("pricing.noPermissionTitle")} />
        <div className="ve-page-body stack">
          <Notice
            kind="warning"
            message={t("pricing.noPermissionTitle")}
            hint={t("pricing.noPermissionBody", { role: tRole(caps.role) })}
          />
          <div>
            <button
              type="button"
              className="btn primary"
              onClick={() =>
                navigate(
                  fleet.cluster
                    ? { view: "resource", tab: "devboxes" }
                    : { view: "overview" },
                )
              }
            >
              {t("users.backToWorkloads")}
            </button>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="pane-scroll">
      <PageHeader
        title={t("nav.pricing")}
        badges={<Pill label={t("common.clusterScope")} />}
      />

      <InstanceSpecsPricingTab fleet={fleet} clusterReady={clusterReady} />
    </div>
  );
}

function UsageStatsTab({
  fleet,
  workspace,
}: {
  fleet: ViewProps["fleet"];
  workspace: string;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const [preset, setPreset] = useState<RangePreset>("mtd");
  const [from, setFrom] = useState(startOfMonth);
  const [to, setTo] = useState(() => isoDate(new Date()));

  const applyPreset = (next: RangePreset) => {
    setPreset(next);
    const today = isoDate(new Date());
    if (next === "today") {
      setFrom(today);
      setTo(today);
    } else if (next === "7d") {
      setFrom(daysAgo(6));
      setTo(today);
    } else if (next === "30d") {
      setFrom(daysAgo(29));
      setTo(today);
    } else if (next === "mtd") {
      setFrom(startOfMonth());
      setTo(today);
    }
  };

  const window = useAsync(
    () => usageTotals(workspace, `${from}T00:00:00Z`, endOfDay(to)),
    [workspace, from, to],
  );

  const totals = window.data?.totals ?? [];
  const specRows = window.data?.byInstanceType ?? [];

  useEffect(() => {
    const metricsCount = totals.length;
    fleet.shell.setStatusText(
      `${t("metering.title")} ${from} → ${to} · ${metricsCount} · ${workspace || t("cluster.allWsTag")}`,
    );
  }, [from, to, workspace, totals.length, fleet.shell, t]);

  return (
    <div className="ve-page-body stack">
      <ActionFilterBar
        left={
          <InlineFilterTabs<Exclude<RangePreset, "custom">>
            value={preset === "custom" ? "mtd" : preset}
            onChange={(p) => applyPreset(p)}
            ariaLabel={t("metering.title")}
            options={[
              { id: "mtd", label: t("metering.mtd") },
              { id: "today", label: t("metering.today") },
              { id: "7d", label: t("metering.7d") },
              { id: "30d", label: t("metering.30d") },
            ]}
          />
        }
        right={
          <div className="row" style={{ gap: 6 }}>
            <input
              id="metering-from"
              aria-label="From date"
              type="date"
              value={from}
              style={{ width: 138 }}
              onChange={(ev) => {
                setPreset("custom");
                setFrom(ev.target.value);
              }}
            />
            <span className="muted" style={{ fontSize: 12 }}>
              ~
            </span>
            <input
              id="metering-to"
              aria-label="Through date"
              type="date"
              value={to}
              style={{ width: 138 }}
              onChange={(ev) => {
                setPreset("custom");
                setTo(ev.target.value);
              }}
            />
          </div>
        }
        onRefresh={window.reload}
        refreshing={window.pending}
      />

      {window.pending && !window.data ? (
        <div className="skeleton" style={{ height: 80 }} />
      ) : window.error ? (
        <Notice kind="error" message={window.error.message} hint={window.error.hint ?? window.error.code} />
      ) : !window.data ? null : (
        <>
          {window.data.errors?.length ? (
            <Notice
              kind="error"
              message={zh ? "部分计量数据加载失败" : "Failed to load some metering data"}
              hint={window.data.errors.join(" · ")}
            />
          ) : null}

          {totals.length > 0 ? (
            <div className="grid metrics">
              {totals.map((m) => (
                <Metric
                  key={m.metric}
                  accent="blue"
                  label={metricDisplayLabel(locale, m.metric)}
                  value={m.quantity}
                  foot={
                    m.amount
                      ? `${m.amount} ${m.currency || "CNY"} · ${m.records} ${t("metering.colRecords")}`
                      : `${m.records} ${t("metering.colRecords")}`
                  }
                />
              ))}
            </div>
          ) : null}

          {/* Per-Spec Usage & Cost Breakdown */}
          <div className="stack" style={{ gap: 8 }}>
            <div className="row" style={{ justifyContent: "space-between", alignItems: "center" }}>
              <h3 style={{ margin: 0, fontSize: 14, fontWeight: 600 }}>{t("metering.bySpecTitle")}</h3>
              <span className="muted" style={{ fontSize: 12 }}>{t("metering.bySpecHint")}</span>
            </div>
            <div className="ve-table-box">
              <table className="mac-table">
                <thead>
                  <tr>
                    <th>{zh ? "实例规格 / 网关档位" : "Spec / Tier"}</th>
                    <th>{t("pricing.colPool")}</th>
                    <th>{t("pricing.colMetric")}</th>
                    <th>{t("metering.colQuantity")}</th>
                    <th>{t("pricing.colUnitPrice")}</th>
                    <th>{t("metering.colEstCost")}</th>
                    <th>{t("metering.colRecords")}</th>
                  </tr>
                </thead>
                <tbody>
                  {specRows.length === 0 ? (
                    <tr className="ve-empty-row">
                      <td colSpan={7} className="ve-empty-cell">
                        <Empty
                          flat
                          title={t("metering.noRecordsTitle")}
                          tips={[t("metering.noRecordsBody")]}
                        />
                      </td>
                    </tr>
                  ) : (
                    specRows.map((row) => (
                      <tr key={`${row.instanceType}|${row.resourcePool ?? ""}|${row.metric}`}>
                        <td className="mono" style={{ fontWeight: 500 }}>{row.instanceType}</td>
                        <td className={`mono ${!row.resourcePool ? "cell-zero" : ""}`.trim()}>
                          {row.resourcePool || "-"}
                        </td>
                        <td className="mono">{metricDisplayLabel(locale, row.metric)}</td>
                        <td className="mono">{row.quantity}</td>
                        <td className={`mono ${!row.unitPrice ? "cell-zero" : ""}`.trim()}>
                          {row.unitPrice ? `${row.unitPrice} ${row.currency || "CNY"}` : "-"}
                        </td>
                        <td className={`mono ${!row.amount ? "cell-zero" : ""}`.trim()} style={{ fontWeight: row.amount ? 600 : undefined }}>
                          {row.amount ? `${row.amount} ${row.currency || "CNY"}` : "-"}
                        </td>
                        <td className="mono muted">{row.records}</td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}
    </div>
  );
}

function InstanceSpecsPricingTab({
  fleet,
  clusterReady,
}: {
  fleet: ViewProps["fleet"];
  clusterReady: boolean;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const [specClusterFilter, setSpecClusterFilter] = useState("");
  const list = useAsync(
    () =>
      clusterReady
        ? listFleetKind("instancetypes", { cluster: specClusterFilter || undefined })
        : Promise.resolve(null),
    [clusterReady, specClusterFilter],
  );
  const priceList = useAsync(
    () => (clusterReady ? listSpecPrices() : Promise.resolve({ items: [], total: 0 })),
    [clusterReady],
  );

  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<ParsedInstanceSpec | null>(null);
  const [overwrite, setOverwrite] = useState(false);
  const [syncResult, setSyncResult] = useState<SyncSpecPricesResult | null>(null);
  const [ruleMetric, setRuleMetric] = useState<string>("gateway-hour");
  const [ruleSpec, setRuleSpec] = useState("dedicated-http");
  const [rulePool, setRulePool] = useState("");
  const [rulePrice, setRulePrice] = useState("2.50");
  const [ruleCurrency, setRuleCurrency] = useState("CNY");
  const [ruleDesc, setRuleDesc] = useState("");

  const upsertRuleMut = useMutation(
    async (input: SpecPriceInput) => {
      const unit = Number(input.unitPrice);
      if (!Number.isFinite(unit) || unit < 0) {
        throw new Error(t("pricing.errPriceRequired"));
      }
      return upsertSpecPrice(input);
    },
    (saved) => {
      notify(zh ? `已保存定价规则 ${saved.id}` : `Saved pricing rule ${saved.id}`, "success");
      setRuleDesc("");
      priceList.reload();
    },
  );

  const removeRuleMut = useMutation(
    (id: string) => deleteSpecPrice(id),
    (res) => {
      notify(zh ? `已删除定价规则 ${res.id}` : `Deleted pricing rule ${res.id}`, "info");
      priceList.reload();
    },
  );

  const removeMut = useMutation(
    async (req: { name: string; cluster?: string }) => {
      if (!clusterReady) throw new Error("cluster is not ready");
      await deleteKind("instancetypes", req.name, undefined, req.cluster || undefined);
      return req.name;
    },
    (name) => {
      notify(t("pricing.deletedToast", { id: name }), "info");
      list.reload();
    },
  );

  const syncMut = useMutation(
    async (ow: boolean) => syncSpecPrices({ overwrite: ow, currency: "CNY", refresh: true }),
    (res) => {
      setSyncResult(res);
      const errCount = res.errors ?? (res.synced ?? []).filter((it) => it.action === "error").length;
      if (errCount > 0) {
        notify(
          t("pricing.syncErrorToast", {
            updated: res.updated ?? res.created ?? 0,
            errors: errCount,
          }),
          "error",
        );
      } else {
        notify(
          t("pricing.syncedToast", {
            source: res.source || "market",
            updated: res.updated ?? res.created ?? 0,
            skipped: res.skipped ?? 0,
          }),
          "success",
        );
      }
      list.reload();
      priceList.reload();
    },
  );

  const items = useMemo(() => {
    const priceBySpec = new Map<string, SpecPrice>();
    for (const r of priceList.data?.items ?? []) {
      if (!r.instanceType || r.resourcePool) continue;
      if (r.cluster) {
        priceBySpec.set(`${r.cluster}:${r.instanceType}`, r);
      } else {
        priceBySpec.set(r.instanceType, r);
      }
    }
    const parsed = (list.data?.items ?? [])
      .map((entry) =>
        parseInstanceSpec(entry.object, priceBySpec, {
          cluster: entry.cluster,
          region: entry.region,
        }),
      )
      .filter((s) => s.name);
    parsed.sort((a, b) => {
      if (a.gpu !== b.gpu) return b.gpu - a.gpu;
      if (a.cpu !== b.cpu) return b.cpu - a.cpu;
      const cmpName = a.name.localeCompare(b.name);
      return cmpName !== 0 ? cmpName : (a.cluster ?? "").localeCompare(b.cluster ?? "");
    });
    return parsed;
  }, [list.data, priceList.data]);

  const showClusterCol =
    (fleet.clusters?.length ?? 0) > 0 || items.some((s) => Boolean(s.cluster));
  const fleetErrors = list.data?.errors;

  useEffect(() => {
    fleet.shell.setStatusText(`${t("nav.pricing")} · ${items.length}`);
  }, [items.length, fleet.shell, t]);

  return (
    <div className="ve-page-body stack">
      <Notice kind="info" message={t("pricing.hint")} />

      {fleetErrors && Object.keys(fleetErrors).length > 0 ? (
        <Notice
          kind="warning"
          message={
            zh
              ? `部分集群暂不可达：${Object.keys(fleetErrors).join(", ")}`
              : `Some clusters failed to respond: ${Object.keys(fleetErrors).join(", ")}`
          }
          hint={Object.entries(fleetErrors)
            .map(([k, v]) => `${k}: ${v}`)
            .join(" · ")}
        />
      ) : null}
      {removeMut.error ? <Notice kind="error" message={errorLine(removeMut.error)} /> : null}
      {syncMut.error ? <Notice kind="error" message={errorLine(syncMut.error)} /> : null}
      {list.error ? (
        <Notice
          kind="warning"
          message={list.error.message}
          hint={list.error.hint ?? list.error.code}
        />
      ) : null}

      <ActionFilterBar
        left={
          <div className="row" style={{ gap: 10, flexWrap: "wrap", alignItems: "center" }}>
            <button
              type="button"
              className="btn primary"
              disabled={!clusterReady}
              onClick={() => {
                setEditing(null);
                setCreating(true);
              }}
            >
              <PlusIcon />
              <span>{t("pricing.newBtn")}</span>
            </button>
            <button
              type="button"
              className="btn outline-primary"
              disabled={syncMut.pending || !clusterReady}
              onClick={() => syncMut.run("sync", overwrite)}
            >
              <RefreshIcon spin={syncMut.pending} />
              <span>{syncMut.pending ? t("pricing.syncing") : t("pricing.syncBtn")}</span>
            </button>
            <label className="row" style={{ gap: 6, fontSize: 12.5, cursor: "pointer", userSelect: "none" }}>
              <input
                type="checkbox"
                checked={overwrite}
                disabled={syncMut.pending || !clusterReady}
                onChange={(ev) => setOverwrite(ev.target.checked)}
              />
              <span>{t("pricing.overwriteLabel")}</span>
            </label>
          </div>
        }
        right={
          (fleet.clusters?.length ?? 0) > 1 || Boolean(specClusterFilter) ? (
            <select
              aria-label={zh ? "筛选集群" : "Filter cluster"}
              value={specClusterFilter}
              onChange={(ev) => setSpecClusterFilter(ev.target.value)}
            >
              <option value="">
                {zh
                  ? `全部集群 (${fleet.clusters?.length ?? 0})`
                  : `All Clusters (${fleet.clusters?.length ?? 0})`}
              </option>
              {(fleet.clusters ?? []).map((c) => (
                <option key={c.name} value={c.name}>
                  {c.region ? `[${c.region}] ` : ""}
                  {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                </option>
              ))}
            </select>
          ) : undefined
        }
        onRefresh={() => list.reload()}
        refreshing={list.pending}
      />

      {syncResult
        ? (() => {
            const errItems = (syncResult.synced ?? []).filter((it) => it.action === "error");
            const errCount = syncResult.errors ?? errItems.length;
            const errReasons = [
              ...new Set(errItems.map((it) => it.error).filter((v): v is string => Boolean(v))),
            ];
            const channelHints = [
              syncResult.fxRate
                ? `1 USD = ${syncResult.fxRate.toFixed(2)} CNY (${syncResult.fxSource || "fx"})`
                : "",
              ...(syncResult.channels ?? []).map((ch) =>
                `${ch.name}: ${ch.status === "ok" ? `${ch.quotes} quotes` : ch.error || ch.status}`,
              ),
            ].filter(Boolean);
            return (
              <div className="stack" style={{ gap: 6 }}>
                <Notice
                  kind={errCount > 0 ? "error" : "info"}
                  message={
                    errCount > 0
                      ? t("pricing.syncReportErrorTitle", {
                          source: syncResult.source || "market",
                          updated: syncResult.updated ?? syncResult.created ?? 0,
                          skipped: syncResult.skipped ?? 0,
                          errors: errCount,
                        })
                      : t("pricing.syncReportTitle", {
                          source: syncResult.source || "market",
                          updated: syncResult.updated ?? syncResult.created ?? 0,
                          skipped: syncResult.skipped ?? 0,
                        })
                  }
                  hint={[...errReasons, ...channelHints].join(" · ")}
                  onDismiss={() => setSyncResult(null)}
                />
              </div>
            );
          })()
        : null}

      <div className="ve-table-box">
        <table className="mac-table">
          <thead>
            <tr>
              <th>{t("pricing.colSpec")}</th>
              {showClusterCol ? <th>{zh ? "所属集群" : "Cluster"}</th> : null}
              <th>{t("pricing.colHardware")}</th>
              <th>{t("pricing.colMetric")}</th>
              <th>{t("pricing.colUnitPrice")}</th>
              <th>{t("pricing.colHourlyEst")}</th>
              <th>{t("pricing.colDesc")}</th>
              <th className="ve-col-actions">{t("common.actions")}</th>
            </tr>
          </thead>
          <tbody>
            {list.pending && !list.data ? (
              <tr>
                <td colSpan={showClusterCol ? 8 : 7} style={{ padding: "28px 24px" }}>
                  <div className="skeleton" style={{ width: "55%" }} />
                </td>
              </tr>
            ) : items.length === 0 ? (
              <tr className="ve-empty-row">
                <td colSpan={showClusterCol ? 8 : 7} className="ve-empty-cell">
                  <Empty
                    flat
                    title={t("empty.noData")}
                    tips={[t("pricing.emptyBody")]}
                  />
                </td>
              </tr>
            ) : (
              items.map((spec) => {
                const hourly = estimateHourlyCost(spec);
                const hwLabel =
                  spec.gpu > 0
                    ? `${spec.gpu}× ${spec.gpuType || "GPU"} · ${spec.cpu}C ${spec.memory || "-"}`
                    : `CPU ${spec.cpu}C ${spec.memory || "-"}`;
                return (
                  <tr key={`${spec.cluster ?? ""}/${spec.name}`}>
                    <td>
                      <div className="row" style={{ gap: 6, flexWrap: "wrap", alignItems: "center" }}>
                        <span className="mono" style={{ fontWeight: 600 }}>
                          {spec.name}
                        </span>
                        {spec.isResourceSpec ? (
                          <Pill label={t("pricing.resourceSpecBadge")} tone="live" />
                        ) : null}
                        {spec.autoManaged ? (
                          <Pill label={t("pricing.autoProbedBadge")} />
                        ) : null}
                      </div>
                      {spec.displayName ? (
                        <div className="muted" style={{ fontSize: 12, marginTop: 2 }}>
                          {spec.displayName}
                        </div>
                      ) : null}
                    </td>
                    {showClusterCol ? (
                      <td className="mono">{spec.cluster || "-"}</td>
                    ) : null}
                    <td className="mono">{hwLabel}</td>
                    <td className="mono">{spec.refMetric}</td>
                    <td className={`mono ${!spec.refUnitPrice ? "cell-zero" : ""}`.trim()} style={{ fontWeight: spec.refUnitPrice ? 600 : undefined }}>
                      {spec.refUnitPrice
                        ? `${spec.refUnitPrice} ${spec.refCurrency}`
                        : t("pricing.unpriced")}
                    </td>
                    <td className={`mono ${!hourly ? "cell-zero" : ""}`.trim()}>
                      {hourly || "-"}
                    </td>
                    <td
                      className="muted"
                      style={{
                        minWidth: 240,
                        maxWidth: 360,
                        whiteSpace: "normal",
                        overflowWrap: "anywhere",
                        lineHeight: 1.45,
                      }}
                    >
                      <div
                        className="row"
                        style={{ gap: 6, flexWrap: "wrap", alignItems: "center", minWidth: 0 }}
                      >
                        <SourcePill source={spec.refSource} />
                        <span style={{ minWidth: 0 }}>
                          {spec.refDescription || spec.refSource || "-"}
                        </span>
                      </div>
                    </td>
                    <td className="ve-col-actions">
                      <div className="ve-op-links">
                        <button
                          type="button"
                          className="ve-link-action"
                          onClick={() => {
                            setEditing(spec);
                            setCreating(true);
                          }}
                        >
                          {t("common.edit")}
                        </button>
                        <button
                          type="button"
                          className="ve-link-action danger"
                          disabled={removeMut.pending}
                          onClick={() => {
                            if (window.confirm(t("pricing.confirmDelete", { id: spec.name }))) {
                              removeMut.run(spec.name, { name: spec.name, cluster: spec.cluster });
                            }
                          }}
                        >
                          {t("common.delete")}
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>

      {/* Service & Dimension Reference Pricing (/v1/pricing): gateway-hour, storage-gib-hour, sandbox-second, fallback rules */}
      <div className="stack" style={{ gap: 10, marginTop: 8 }}>
        <div className="row" style={{ justifyContent: "space-between", alignItems: "center", flexWrap: "wrap", gap: 8 }}>
          <div>
            <h3 style={{ margin: 0, fontSize: 14, fontWeight: 600 }}>
              {zh ? "服务与维度参考定价规则 (/v1/pricing)" : "Service & Dimension Pricing Rules (/v1/pricing)"}
            </h3>
            <span className="muted" style={{ fontSize: 12 }}>
              {zh
                ? "覆盖独占网关（gateway-hour: dedicated-http / dedicated-ssh）、共享存储（storage-gib-hour）、沙箱（sandbox-second）及通配 * 规则。"
                : "Configure non-compute pricing rules for dedicated gateways (gateway-hour), storage (storage-gib-hour), sandboxes (sandbox-second), or * fallbacks."}
            </span>
          </div>
          <div className="row" style={{ gap: 6 }}>
            <button
              type="button"
              className="ve-chip-btn"
              onClick={() => {
                setRuleMetric("gateway-hour");
                setRuleSpec("dedicated-http");
                setRulePrice("2.50");
              }}
            >
              + dedicated-http
            </button>
            <button
              type="button"
              className="ve-chip-btn"
              onClick={() => {
                setRuleMetric("gateway-hour");
                setRuleSpec("dedicated-ssh");
                setRulePrice("1.50");
              }}
            >
              + dedicated-ssh
            </button>
          </div>
        </div>

        {upsertRuleMut.error ? <Notice kind="error" message={errorLine(upsertRuleMut.error)} /> : null}
        {removeRuleMut.error ? <Notice kind="error" message={errorLine(removeRuleMut.error)} /> : null}

        <div className="card" style={{ padding: "12px 14px" }}>
          <div className="row" style={{ gap: 8, flexWrap: "wrap", alignItems: "flex-end" }}>
            <div className="field" style={{ minWidth: 180 }}>
              <label>{t("pricing.colMetric")}</label>
              <select value={ruleMetric} onChange={(ev) => setRuleMetric(ev.target.value)}>
                {PRICING_RULE_METRICS.map((m) => (
                  <option key={m} value={m}>
                    {metricDisplayLabel(locale, m)}
                  </option>
                ))}
              </select>
            </div>
            <div className="field" style={{ minWidth: 160 }}>
              <label>{zh ? "规格 / 档位 (Tier)" : "Spec / Tier"}</label>
              <input
                type="text"
                className="mono"
                value={ruleSpec}
                placeholder="dedicated-http or *"
                onChange={(ev) => setRuleSpec(ev.target.value)}
              />
            </div>
            <div className="field" style={{ minWidth: 140 }}>
              <label>{t("pricing.colPool")}</label>
              <input
                type="text"
                className="mono"
                value={rulePool}
                placeholder={zh ? "留空 = *" : "empty = *"}
                onChange={(ev) => setRulePool(ev.target.value)}
              />
            </div>
            <div className="field" style={{ width: 110 }}>
              <label>{t("pricing.colUnitPrice")}</label>
              <input
                type="text"
                className="mono"
                value={rulePrice}
                placeholder="2.50"
                onChange={(ev) => setRulePrice(ev.target.value)}
              />
            </div>
            <div className="field" style={{ width: 90 }}>
              <label>{t("pricing.currencyLabel")}</label>
              <select value={ruleCurrency} onChange={(ev) => setRuleCurrency(ev.target.value)}>
                <option value="CNY">CNY</option>
                <option value="USD">USD</option>
              </select>
            </div>
            <div className="field" style={{ flex: "1 1 180px" }}>
              <label>{t("pricing.colDesc")}</label>
              <input
                type="text"
                value={ruleDesc}
                placeholder={zh ? "可选说明" : "Optional note"}
                onChange={(ev) => setRuleDesc(ev.target.value)}
              />
            </div>
            <button
              type="button"
              className="btn primary"
              disabled={!clusterReady || upsertRuleMut.pending}
              onClick={() =>
                upsertRuleMut.run("save pricing rule", {
                  instanceType: ruleSpec.trim() || "*",
                  ...(rulePool.trim() ? { resourcePool: rulePool.trim() } : {}),
                  metric: ruleMetric,
                  unitPrice: rulePrice.trim(),
                  currency: ruleCurrency,
                  ...(ruleDesc.trim() ? { description: ruleDesc.trim() } : {}),
                })
              }
            >
              {upsertRuleMut.pending ? t("drawer.submitting") : t("common.save")}
            </button>
          </div>
        </div>

        <div className="ve-table-box">
          <table className="mac-table">
            <thead>
              <tr>
                <th>{zh ? "规格 / 档位" : "Spec / Tier"}</th>
                <th>{t("pricing.colPool")}</th>
                <th>{t("pricing.colMetric")}</th>
                <th>{t("pricing.colUnitPrice")}</th>
                <th>{t("pricing.colDesc")}</th>
                <th className="ve-col-actions">{t("common.actions")}</th>
              </tr>
            </thead>
            <tbody>
              {(priceList.data?.items ?? []).length === 0 ? (
                <tr className="ve-empty-row">
                  <td colSpan={6} className="ve-empty-cell">
                    <Empty
                      flat
                      title={t("empty.noData")}
                      tips={[
                        zh
                          ? "可在上方添加 gateway-hour（dedicated-http / dedicated-ssh）、storage-gib-hour 等服务维度单价。"
                          : "Add gateway-hour, storage-gib-hour, or sandbox-second pricing rules above.",
                      ]}
                    />
                  </td>
                </tr>
              ) : (
                (priceList.data?.items ?? []).map((rule: SpecPrice) => (
                  <tr key={rule.id}>
                    <td className="mono" style={{ fontWeight: 500 }}>{rule.instanceType}</td>
                    <td className={`mono ${!rule.resourcePool ? "cell-zero" : ""}`.trim()}>
                      {rule.resourcePool || "*"}
                    </td>
                    <td className="mono">{metricDisplayLabel(locale, rule.metric)}</td>
                    <td className="mono" style={{ fontWeight: 600 }}>
                      {rule.unitPrice} {rule.currency || "CNY"}
                    </td>
                    <td className="muted">{rule.description || "-"}</td>
                    <td className="ve-col-actions">
                      <div className="ve-op-links">
                        <button
                          type="button"
                          className="ve-link-action danger"
                          disabled={removeRuleMut.pending}
                          onClick={() => removeRuleMut.run(rule.id, rule.id)}
                        >
                          {t("common.delete")}
                        </button>
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      {creating && clusterReady ? (
        <InstanceSpecDrawer
          initial={editing}
          clusters={fleet.clusters ?? []}
          initialCluster={
            editing?.cluster || specClusterFilter || fleet.clusters?.[0]?.name || ""
          }
          onClose={() => {
            setCreating(false);
            setEditing(null);
          }}
          onSaved={() => {
            list.reload();
            priceList.reload();
          }}
        />
      ) : null}
    </div>
  );
}

function SourcePill({ source }: { source: string }) {
  const { t } = useI18n();
  if (!source) return null;
  let key: "pricing.sourceBaseline" | "pricing.sourceMarket" | "pricing.sourceCustom" | "pricing.sourceManual" =
    "pricing.sourceBaseline";
  let tone: Tone = "";
  if (source.startsWith("public-market:")) {
    key = "pricing.sourceMarket";
    tone = "ready";
  } else if (source.startsWith("custom-feed:")) {
    key = "pricing.sourceCustom";
    tone = "live";
  } else if (source === "manual") {
    key = "pricing.sourceManual";
    tone = "live";
  }
  return <Pill label={t(key)} tone={tone} />;
}

function InstanceSpecDrawer({
  initial,
  clusters,
  initialCluster,
  onClose,
  onSaved,
}: {
  initial: ParsedInstanceSpec | null;
  clusters?: ManagedCluster[];
  initialCluster?: string;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const clusterOptions = clusters ?? [];
  const [targetCluster, setTargetCluster] = useState(
    () => initial?.cluster || initialCluster || clusterOptions[0]?.name || "",
  );
  const [name, setName] = useState(initial?.name ?? "");
  const [displayName, setDisplayName] = useState(initial?.displayName ?? "");
  const [cpu, setCpu] = useState(String(initial?.cpu ?? 8));
  const [memory, setMemory] = useState(initial?.memory ?? "32Gi");
  const [gpu, setGpu] = useState(String(initial?.gpu ?? 0));
  const [gpuType, setGpuType] = useState(initial?.gpuType ?? "");
  const [isResourceSpec, setIsResourceSpec] = useState(initial?.isResourceSpec ?? false);

  const [metric, setMetric] = useState(
    initial?.refMetric ?? ((initial?.gpu ?? 0) > 0 ? "gpu-hour" : "cpu-hour"),
  );
  const [unitPrice, setUnitPrice] = useState(initial?.refUnitPrice ?? "");
  const [currency, setCurrency] = useState(initial?.refCurrency ?? "CNY");
  const [description, setDescription] = useState(initial?.refDescription ?? "");

  const saveMut = useMutation(
    async () => {
      const trimmedName = name.trim();
      if (!trimmedName) {
        throw new Error(t("pricing.errNameRequired"));
      }
      const cpuNum = Math.max(1, Number.parseInt(cpu, 10) || 1);
      const gpuNum = Math.max(0, Number.parseInt(gpu, 10) || 0);
      const trimmedPrice = unitPrice.trim();
      if (trimmedPrice !== "") {
        const parsedPrice = Number(trimmedPrice);
        if (!Number.isFinite(parsedPrice) || parsedPrice < 0) {
          throw new Error(t("pricing.errPriceRequired"));
        }
      }

      const baseSpec: Record<string, unknown> =
        initial && initial.raw.spec && typeof initial.raw.spec === "object"
          ? { ...(initial.raw.spec as Record<string, unknown>) }
          : {};

      baseSpec.displayName = displayName.trim() || undefined;
      baseSpec.cpu = cpuNum;
      baseSpec.memory = memory.trim() || "16Gi";
      if (gpuNum > 0) {
        baseSpec.gpu = gpuNum;
      } else {
        delete baseSpec.gpu;
      }
      if (gpuType.trim()) {
        baseSpec.gpuType = gpuType.trim();
      } else {
        delete baseSpec.gpuType;
      }
      baseSpec.isResourceSpec = isResourceSpec;
      delete baseSpec.referencePrice;

      const manifest: Record<string, unknown> = initial
        ? (() => {
            const clean = stripServerFields(initial.raw);
            return {
              ...clean,
              apiVersion: "workspace.scclabs.dev/v1alpha1",
              kind: "InstanceType",
              metadata: {
                ...((clean.metadata as Record<string, unknown> | undefined) ?? {}),
                name: trimmedName,
              },
              spec: baseSpec,
            };
          })()
        : {
            apiVersion: "workspace.scclabs.dev/v1alpha1",
            kind: "InstanceType",
            metadata: { name: trimmedName },
            spec: baseSpec,
          };

      await applyManifest(manifest, undefined, targetCluster.trim() || undefined);
      if (trimmedPrice !== "") {
        await upsertSpecPrice({
          instanceType: trimmedName,
          metric: metric.trim() || (gpuNum > 0 ? "gpu-hour" : "cpu-hour"),
          unitPrice: trimmedPrice,
          currency: currency.trim() || "CNY",
          description: description.trim() || undefined,
        });
      }
      return trimmedName;
    },
    (savedName) => {
      notify(t("pricing.savedToast", { id: savedName }), "success");
      onSaved();
      onClose();
    },
  );

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <div className="drawer" role="dialog" aria-modal="true" onClick={(ev) => ev.stopPropagation()}>
        <div className="drawer-head">
          <div>
            <div className="eyebrow">{t("nav.pricing")}</div>
            <h2>{initial ? t("pricing.editTitle") : t("pricing.createTitle")}</h2>
            <div className="card-meta">{t("pricing.createSub")}</div>
          </div>
          <button type="button" className="icon-btn ghost" onClick={onClose} aria-label={t("common.close")}>
            <CloseIcon />
          </button>
        </div>

        <div className="drawer-body">
          {saveMut.error ? <Notice kind="error" message={errorLine(saveMut.error)} /> : null}

          {clusterOptions.length > 0 ? (
            <div className="field">
              <label>{zh ? "目标集群" : "Target cluster"}</label>
              {initial || clusterOptions.length <= 1 ? (
                <div>
                  <Pill label={targetCluster || clusterOptions[0].name} tone="live" />
                </div>
              ) : (
                <select
                  value={targetCluster}
                  onChange={(ev) => setTargetCluster(ev.target.value)}
                >
                  {clusterOptions.map((c) => (
                    <option key={c.name} value={c.name}>
                      {c.region ? `[${c.region}] ` : ""}
                      {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                    </option>
                  ))}
                </select>
              )}
            </div>
          ) : null}

          <div className="form-grid">
            <div className="field">
              <label>{t("pricing.specNameLabel")}</label>
              <input
                type="text"
                placeholder="gpu-h20-8x"
                value={name}
                disabled={Boolean(initial)}
                onChange={(ev) => setName(ev.target.value)}
              />
            </div>
            <div className="field">
              <label>{t("pricing.displayNameLabel")}</label>
              <input
                type="text"
                placeholder="8x NVIDIA-H20 · 64C 512Gi"
                value={displayName}
                onChange={(ev) => setDisplayName(ev.target.value)}
              />
            </div>
          </div>

          <div className="form-grid">
            <div className="field">
              <label>{t("pricing.cpuLabel")}</label>
              <input
                type="number"
                min={1}
                value={cpu}
                onChange={(ev) => setCpu(ev.target.value)}
              />
            </div>
            <div className="field">
              <label>{t("pricing.memoryLabel")}</label>
              <input
                type="text"
                placeholder="64Gi"
                value={memory}
                onChange={(ev) => setMemory(ev.target.value)}
              />
            </div>
          </div>

          <div className="form-grid">
            <div className="field">
              <label>{t("pricing.gpuLabel")}</label>
              <input
                type="number"
                min={0}
                value={gpu}
                onChange={(ev) => {
                  const next = ev.target.value;
                  setGpu(next);
                  const n = Number.parseInt(next, 10) || 0;
                  setMetric(n > 0 ? "gpu-hour" : "cpu-hour");
                }}
              />
            </div>
            <div className="field">
              <label>{t("pricing.gpuTypeLabel")}</label>
              <input
                type="text"
                placeholder="NVIDIA-H20-96GB"
                value={gpuType}
                onChange={(ev) => setGpuType(ev.target.value)}
              />
            </div>
          </div>

          <div className="field">
            <label style={{ display: "flex", alignItems: "center", gap: 8, cursor: "pointer" }}>
              <input
                type="checkbox"
                checked={isResourceSpec}
                onChange={(ev) => setIsResourceSpec(ev.target.checked)}
              />
              <span>{t("pricing.isResourceSpecLabel")}</span>
            </label>
            <div className="field-hint">
              {t("pricing.isResourceSpecHelp")}
            </div>
          </div>

          <hr style={{ border: "none", borderTop: "1px solid var(--border)", margin: "12px 0" }} />
          <div style={{ fontWeight: 600, fontSize: 13, marginBottom: 8 }}>
            {t("pricing.priceSection")}
          </div>

          <div className="form-grid">
            <div className="field">
              <label>{t("pricing.colMetric")}</label>
              <select value={metric} onChange={(ev) => setMetric(ev.target.value)}>
                {SPEC_METRIC_OPTIONS.map((m) => (
                  <option key={m} value={m}>
                    {m}
                  </option>
                ))}
              </select>
            </div>
            <div className="field">
              <label>{t("pricing.currencyLabel")}</label>
              <select value={currency} onChange={(ev) => setCurrency(ev.target.value)}>
                <option value="CNY">CNY</option>
                <option value="USD">USD</option>
              </select>
            </div>
          </div>

          <div className="field">
            <label>{t("pricing.colUnitPrice")}</label>
            <input
              type="text"
              placeholder="32.00"
              value={unitPrice}
              onChange={(ev) => setUnitPrice(ev.target.value)}
            />
          </div>

          <div className="field">
            <label>{t("pricing.colDesc")}</label>
            <input
              type="text"
              placeholder={t("pricing.descPlaceholder")}
              value={description}
              onChange={(ev) => setDescription(ev.target.value)}
            />
          </div>
        </div>

        <footer className="drawer-foot">
          <button type="button" className="btn" onClick={onClose}>
            {t("common.cancel")}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={saveMut.pending}
            onClick={() => saveMut.run("save", undefined)}
          >
            {saveMut.pending ? t("drawer.submitting") : t("common.save")}
          </button>
        </footer>
      </div>
    </div>
  );
}
