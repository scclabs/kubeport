/**
 * Metering: physical resource consumption totals metered across clusters.
 *
 * The gateway aggregates UsageRecord objects and sums decimal quantities by
 * metric. Only pure physical usage metering is shown (no pricing, currency,
 * or invoicing).
 */

import { useEffect, useState } from "react";
import { usageTotals } from "../api";
import { href } from "../router";
import { useAsync } from "../useAsync";
import type { ViewProps } from "../viewprops";
import { Empty, Notice, Pill, SegmentedControl, ViewToolbar } from "../ui";
import { RefreshIcon } from "../icons";
import { useI18n } from "../i18n";

type RangePreset = "today" | "7d" | "30d" | "mtd" | "custom";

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
  const [preset, setPreset] = useState<RangePreset>("mtd");
  const [from, setFrom] = useState(startOfMonth);
  const [to, setTo] = useState(() => isoDate(new Date()));
  const activeCluster =
    fleet.version?.mode === "standalone"
      ? (fleet.clusters[0]?.name ?? fleet.version.cluster)
      : (fleet.clusters.find((c) => c.ready) ?? fleet.clusters[0])?.name;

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

  return (
    <>
      <ViewToolbar
        title={t("metering.title")}
        subtitle={`${from} → ${to} · ${workspace ? `${t("shell.workspaceFull")}: ${workspace}` : t("cluster.allWsTag")}`}
        fleet={fleet}
        controls={
          <>
            <SegmentedControl<Exclude<RangePreset, "custom">>
              value={preset === "custom" ? "mtd" : preset}
              onChange={(p) => applyPreset(p)}
              ariaLabel={t("metering.title")}
              options={[
                { id: "today", label: t("metering.today") },
                { id: "7d", label: t("metering.7d") },
                { id: "30d", label: t("metering.30d") },
                { id: "mtd", label: t("metering.mtd") },
              ]}
            />
            <input
              id="metering-from"
              aria-label="From date"
              type="date"
              value={from}
              style={{ height: 28, width: 132, fontSize: 12 }}
              onChange={(ev) => {
                setPreset("custom");
                setFrom(ev.target.value);
              }}
            />
            <span className="muted" style={{ fontSize: 11.5 }}>
              →
            </span>
            <input
              id="metering-to"
              aria-label="Through date"
              type="date"
              value={to}
              style={{ height: 28, width: 132, fontSize: 12 }}
              onChange={(ev) => {
                setPreset("custom");
                setTo(ev.target.value);
              }}
            />
            <button
              type="button"
              className="icon-btn"
              disabled={window.pending}
              onClick={window.reload}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshIcon spin={window.pending} />
            </button>
            {activeCluster ? (
              <a
                className="btn pill-btn"
                href={href({
                  view: "cluster",
                  cluster: activeCluster,
                  tab: "usagerecords",
                  workspace: workspace || undefined,
                })}
              >
                {t("metering.records")}
              </a>
            ) : null}
          </>
        }
      />

      <div className="pane-scroll">
        <div className="pane-pad stack">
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

              {window.data.totals.length === 0 ? (
                <Empty
                  title={t("metering.noRecordsTitle")}
                  body={t("metering.noRecordsBody")}
                />
              ) : (
                <div className="grid clusters">
                  {window.data.totals.map((m) => (
                    <div key={m.metric} className="card">
                      <div className="card-head">
                        <span className="card-title mono">{m.metric}</span>
                        <Pill label={`${m.records}`} />
                      </div>
                      <div className="metric-value mono" style={{ marginTop: 4 }}>
                        {m.quantity}
                      </div>
                    </div>
                  ))}
                </div>
              )}

              <div className="table-wrap">
                <table className="mac-table">
                  <thead>
                    <tr>
                      <th>{t("metering.colCluster")}</th>
                      <th style={{ width: 140 }}>{t("metering.colRecords")}</th>
                      <th>{t("metering.colUsage")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {window.data.clusters.map((c) => {
                      const pct = c.recordCount > 0 ? Math.max(6, Math.round((c.recordCount / maxRecords) * 100)) : 0;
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
                                {(c.totals ?? []).map((t) => `${t.metric} ${t.quantity}`).join(" · ") || "—"}
                              </span>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </>
          )}
        </div>
      </div>
    </>
  );
}
