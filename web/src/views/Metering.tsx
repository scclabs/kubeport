/**
 * Volcengine Machine Learning Platform (MLP) Metering & Spec Pricing View (`用量统计与规格定价`):
 *   - Sub-tab 1 (`usage`): Cross-cluster usage statistics & estimated cost
 *     broken down by InstanceType / ResourcePool / Metric (`byInstanceType`)
 *     plus per-cluster summaries.
 *   - Sub-tab 2 (`pricing`): Hub per-spec pricing table (`/api/v1/pricing`)
 *     managed by Super Admins for usage statistics; raw physical metering
 *     outbox (`/v1/metering/records`) remains pricing-free for Layer 3 public-cloud
 *     billing integration.
 */

import { useEffect, useMemo, useState } from "react";
import {
  deleteSpecPrice,
  listFull,
  listSpecPrices,
  upsertSpecPrice,
  usageTotals,
  type SpecPrice,
} from "../api";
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
  timeAgo,
} from "../ui";
import { CloseIcon, PlusIcon } from "../icons";
import { useI18n } from "../i18n";
import { notify } from "../toast";

type RangePreset = "today" | "7d" | "30d" | "mtd" | "custom";
type MeteringSubTab = "usage" | "pricing";

const METRIC_OPTIONS = [
  "gpu-hour",
  "cpu-hour",
  "memory-gb-hour",
  "storage-gb-hour",
  "token-1k",
];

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

export function MeteringView({ route, fleet, workspace }: ViewProps) {
  const { t } = useI18n();
  const caps = fleet.capabilities;
  const subTab: MeteringSubTab = route.tab === "pricing" ? "pricing" : "usage";
  const activeCluster =
    fleet.version?.mode === "standalone"
      ? (fleet.clusters[0]?.name ?? fleet.version.cluster)
      : (fleet.clusters.find((c) => c.ready) ?? fleet.clusters[0])?.name;

  const switchSubTab = (next: MeteringSubTab) => {
    navigate({
      view: "metering",
      tab: next === "pricing" ? "pricing" : undefined,
      workspace: workspace || undefined,
    });
  };

  return (
    <div className="pane-scroll">
      <PageHeader
        title={t("metering.title")}
        badges={<Pill label={workspace ? `${t("shell.workspaceFull")}: ${workspace}` : t("cluster.allWsTag")} />}
        extra={
          activeCluster ? (
            <a
              className="ve-doc-link"
              href={href({
                view: "cluster",
                cluster: activeCluster,
                tab: "usagerecords",
                workspace: workspace || undefined,
              })}
            >
              <span>{t("metering.records")} ↗</span>
            </a>
          ) : null
        }
      />

      <div className="ve-subtabs" role="tablist" aria-label={t("metering.title")}>
        <button
          type="button"
          role="tab"
          aria-selected={subTab === "usage"}
          className={`ve-subtab ${subTab === "usage" ? "active" : ""}`.trim()}
          onClick={() => switchSubTab("usage")}
        >
          {t("metering.tabUsage")}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={subTab === "pricing"}
          className={`ve-subtab ${subTab === "pricing" ? "active" : ""}`.trim()}
          onClick={() => switchSubTab("pricing")}
        >
          {t("metering.tabPricing")}
        </button>
      </div>

      {subTab === "pricing" ? (
        <SpecPricingTab
          fleet={fleet}
          activeCluster={activeCluster}
          canManage={caps.canManagePricing}
        />
      ) : (
        <UsageStatsTab fleet={fleet} workspace={workspace} />
      )}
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
  const { t } = useI18n();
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

  useEffect(() => {
    const metricsCount = window.data?.totals.length ?? 0;
    fleet.shell.setStatusText(
      `${t("metering.title")} ${from} → ${to} · ${metricsCount} · ${workspace || t("cluster.allWsTag")}`,
    );
  }, [from, to, workspace, window.data?.totals.length, fleet.shell, t]);

  const maxRecords = Math.max(
    1,
    ...(window.data?.clusters ?? []).map((c) => c.recordCount),
  );

  const specRows = window.data?.byInstanceType ?? [];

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
              message="Some clusters could not be read, so these totals are incomplete."
              hint={window.data.errors.join(" · ")}
            />
          ) : null}

          {window.data.totals.length > 0 ? (
            <div className="grid metrics">
              {window.data.totals.map((m) => (
                <Metric
                  key={m.metric}
                  accent="blue"
                  label={m.metric}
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
                    <th>{t("pricing.colSpec")}</th>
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
                        <td className="mono">{row.metric}</td>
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

          {/* Per-Cluster Summary */}
          <div className="ve-table-box">
            <table className="mac-table">
              <thead>
                <tr>
                  <th>{t("metering.colCluster")}</th>
                  <th style={{ width: 180 }}>{t("metering.colRecords")}</th>
                  <th>{t("metering.colUsage")}</th>
                </tr>
              </thead>
              <tbody>
                {window.data.clusters.length === 0 || window.data.totals.length === 0 ? (
                  <tr className="ve-empty-row">
                    <td colSpan={3} className="ve-empty-cell">
                      <Empty
                        flat
                        title={t("metering.noRecordsTitle")}
                        tips={[t("metering.noRecordsBody")]}
                      />
                    </td>
                  </tr>
                ) : (
                  window.data.clusters.map((c) => {
                    const pct =
                      c.recordCount > 0 ? Math.max(6, Math.round((c.recordCount / maxRecords) * 100)) : 0;
                    return (
                      <tr key={c.cluster}>
                        <td className="mono">{c.cluster}</td>
                        <td>
                          <div className="usage-bar-cell">
                            <span className={`mono ${c.recordCount === 0 ? "cell-zero" : ""}`.trim()}>
                              {c.recordCount}
                            </span>
                            <span className="usage-bar-track">
                              <span className="usage-bar-fill" style={{ width: `${pct}%` }} />
                            </span>
                          </div>
                        </td>
                        <td>
                          {c.error ? (
                            <span className="mono" style={{ color: "var(--warning-deep)" }}>
                              {c.error}
                            </span>
                          ) : (
                            <span className="mono muted">
                              {(c.totals ?? [])
                                .map((tot) =>
                                  tot.amount
                                    ? `${tot.metric} ${tot.quantity} (${tot.amount} ${tot.currency || "CNY"})`
                                    : `${tot.metric} ${tot.quantity}`,
                                )
                                .join(" · ") || "-"}
                            </span>
                          )}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        </>
      )}
    </div>
  );
}

function SpecPricingTab({
  fleet,
  activeCluster,
  canManage,
}: {
  fleet: ViewProps["fleet"];
  activeCluster?: string;
  canManage: boolean;
}) {
  const { t } = useI18n();
  const list = useAsync(() => listSpecPrices(), []);
  const specs = useAsync(
    () => (activeCluster ? listFull(activeCluster, "instancetypes") : Promise.resolve([])),
    [activeCluster],
  );
  const pools = useAsync(
    () => (activeCluster ? listFull(activeCluster, "resourcepools") : Promise.resolve([])),
    [activeCluster],
  );

  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<SpecPrice | null>(null);

  const removeMut = useMutation(
    async (id: string) => {
      await deleteSpecPrice(id);
      return id;
    },
    (id) => {
      notify(t("pricing.deletedToast", { id }), "info");
      list.reload();
    },
  );

  const items = list.data?.items ?? [];

  const knownSpecs = useMemo(
    () =>
      (specs.data ?? [])
        .map((o) => String((o.metadata as { name?: string } | undefined)?.name ?? ""))
        .filter(Boolean)
        .sort(),
    [specs.data],
  );
  const knownPools = useMemo(
    () =>
      (pools.data ?? [])
        .map((o) => String((o.metadata as { name?: string } | undefined)?.name ?? ""))
        .filter(Boolean)
        .sort(),
    [pools.data],
  );

  useEffect(() => {
    fleet.shell.setStatusText(`${t("metering.tabPricing")} · ${items.length}`);
  }, [items.length, fleet.shell, t]);

  return (
    <div className="ve-page-body stack">
      <Notice kind="info" message={t("pricing.hint")} />

      {removeMut.error ? <Notice kind="error" message={errorLine(removeMut.error)} /> : null}
      {list.error ? (
        <Notice
          kind="warning"
          message={list.error.message}
          hint={list.error.hint ?? list.error.code}
        />
      ) : null}

      <ActionFilterBar
        left={
          canManage ? (
            <button
              type="button"
              className="btn primary"
              onClick={() => {
                setEditing(null);
                setCreating(true);
              }}
            >
              <PlusIcon />
              <span>{t("pricing.newBtn")}</span>
            </button>
          ) : (
            <Pill label={t("common.readOnly")} />
          )
        }
        onRefresh={() => list.reload()}
        refreshing={list.pending}
      />

      <div className="ve-table-box">
        <table className="mac-table">
          <thead>
            <tr>
              <th>{t("pricing.colSpec")}</th>
              <th>{t("pricing.colPool")}</th>
              <th>{t("pricing.colMetric")}</th>
              <th>{t("pricing.colUnitPrice")}</th>
              <th>{t("pricing.colDesc")}</th>
              <th>{t("common.age")}</th>
              {canManage ? <th className="ve-col-actions">{t("common.actions")}</th> : null}
            </tr>
          </thead>
          <tbody>
            {list.pending && !list.data ? (
              <tr>
                <td colSpan={canManage ? 7 : 6} style={{ padding: "28px 24px" }}>
                  <div className="skeleton" style={{ width: "55%" }} />
                </td>
              </tr>
            ) : items.length === 0 ? (
              <tr className="ve-empty-row">
                <td colSpan={canManage ? 7 : 6} className="ve-empty-cell">
                  <Empty
                    flat
                    title={t("empty.noData")}
                    tips={[t("pricing.emptyBody")]}
                  />
                </td>
              </tr>
            ) : (
              items.map((p) => (
                <tr key={p.id}>
                  <td className="mono" style={{ fontWeight: 500 }}>
                    {p.instanceType === "*" ? `* (${t("pricing.wildcardLabel")})` : p.instanceType}
                  </td>
                  <td className={`mono ${!p.resourcePool ? "cell-zero" : ""}`.trim()}>
                    {p.resourcePool || t("common.all")}
                  </td>
                  <td className="mono">{p.metric}</td>
                  <td className="mono" style={{ fontWeight: 600 }}>
                    {p.unitPrice} {p.currency}
                  </td>
                  <td className="muted">{p.description || "-"}</td>
                  <td className="mono muted">{timeAgo(p.updatedAt || p.createdAt)}</td>
                  {canManage ? (
                    <td className="ve-col-actions">
                      <div className="ve-op-links">
                        <button
                          type="button"
                          className="ve-link-action"
                          onClick={() => {
                            setEditing(p);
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
                            if (window.confirm(t("pricing.confirmDelete", { id: p.id }))) {
                              removeMut.run(p.id, p.id);
                            }
                          }}
                        >
                          {t("common.delete")}
                        </button>
                      </div>
                    </td>
                  ) : null}
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>

      {creating && canManage ? (
        <SpecPriceDrawer
          initial={editing}
          knownSpecs={knownSpecs}
          knownPools={knownPools}
          onClose={() => {
            setCreating(false);
            setEditing(null);
          }}
          onSaved={() => list.reload()}
        />
      ) : null}
    </div>
  );
}

function SpecPriceDrawer({
  initial,
  knownSpecs,
  knownPools,
  onClose,
  onSaved,
}: {
  initial: SpecPrice | null;
  knownSpecs: string[];
  knownPools: string[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const [instanceType, setInstanceType] = useState(initial?.instanceType ?? "*");
  const [resourcePool, setResourcePool] = useState(initial?.resourcePool ?? "");
  const [metric, setMetric] = useState(initial?.metric ?? "gpu-hour");
  const [unitPrice, setUnitPrice] = useState(initial?.unitPrice ?? "");
  const [currency, setCurrency] = useState(initial?.currency ?? "CNY");
  const [description, setDescription] = useState(initial?.description ?? "");

  const saveMut = useMutation(
    async () => {
      if (!unitPrice.trim()) {
        throw new Error(t("pricing.errPriceRequired"));
      }
      return upsertSpecPrice({
        instanceType: instanceType.trim() || "*",
        resourcePool: resourcePool.trim() || undefined,
        metric: metric.trim(),
        unitPrice: unitPrice.trim(),
        currency: currency.trim() || "CNY",
        description: description.trim() || undefined,
      });
    },
    (saved) => {
      notify(t("pricing.savedToast", { id: saved.id }), "success");
      onSaved();
      onClose();
    },
  );

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <div className="drawer" role="dialog" aria-modal="true" onClick={(ev) => ev.stopPropagation()}>
        <div className="drawer-head">
          <div>
            <div className="eyebrow">{t("metering.tabPricing")}</div>
            <h2>{initial ? t("pricing.editTitle") : t("pricing.createTitle")}</h2>
            <div className="card-meta">{t("pricing.createSub")}</div>
          </div>
          <button type="button" className="icon-btn ghost" onClick={onClose} aria-label={t("common.close")}>
            <CloseIcon />
          </button>
        </div>

        <div className="drawer-body">
          {saveMut.error ? <Notice kind="error" message={errorLine(saveMut.error)} /> : null}

          <div className="field">
            <label>{t("pricing.colSpec")}</label>
            <input
              type="text"
              list="spec-price-instancetypes"
              placeholder="gpu.h800.8x (* for default)"
              value={instanceType}
              disabled={Boolean(initial)}
              onChange={(ev) => setInstanceType(ev.target.value)}
            />
            <datalist id="spec-price-instancetypes">
              <option value="*" />
              {knownSpecs.map((s) => (
                <option key={s} value={s} />
              ))}
            </datalist>
          </div>

          <div className="field">
            <label>{t("pricing.poolOptionalLabel")}</label>
            <input
              type="text"
              list="spec-price-pools"
              placeholder={t("pricing.poolPlaceholder")}
              value={resourcePool}
              disabled={Boolean(initial)}
              onChange={(ev) => setResourcePool(ev.target.value)}
            />
            <datalist id="spec-price-pools">
              {knownPools.map((p) => (
                <option key={p} value={p} />
              ))}
            </datalist>
          </div>

          <div className="field">
            <label>{t("pricing.colMetric")}</label>
            <select
              value={metric}
              disabled={Boolean(initial)}
              onChange={(ev) => setMetric(ev.target.value)}
            >
              {METRIC_OPTIONS.map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
            </select>
          </div>

          <div className="form-grid">
            <div className="field">
              <label>{t("pricing.colUnitPrice")}</label>
              <input
                type="text"
                placeholder="18.50"
                value={unitPrice}
                onChange={(ev) => setUnitPrice(ev.target.value)}
              />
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
