/**
 * Metering: resource consumption totals metered across clusters in a time window.
 *
 * The gateway aggregates UsageRecord objects and sums decimal quantities by
 * metric. Only pure usage metering is shown (no pricing, currency, or invoicing).
 */

import { useEffect, useState } from "react";
import { usageTotals } from "../api";
import { href } from "../router";
import { useAsync } from "../useAsync";
import type { ViewProps } from "../viewprops";
import { Empty, Notice, Pill, ViewToolbar } from "../ui";
import { RefreshIcon } from "../icons";

function isoDate(d: Date): string {
  return d.toISOString().slice(0, 10);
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
  const [from, setFrom] = useState(startOfMonth);
  const [to, setTo] = useState(() => isoDate(new Date()));
  const activeCluster =
    fleet.version?.mode === "standalone"
      ? (fleet.clusters[0]?.name ?? fleet.version.cluster)
      : (fleet.clusters.find((c) => c.ready) ?? fleet.clusters[0])?.name;

  const window = useAsync(
    () => usageTotals(workspace, `${from}T00:00:00Z`, endOfDay(to)),
    [workspace, from, to],
  );

  useEffect(() => {
    const metricsCount = window.data?.totals.length ?? 0;
    fleet.shell.setStatusText(
      `Metering ${from} → ${to} · ${metricsCount} metered metrics · ${workspace ? `workspace: ${workspace}` : "all workspaces"}`,
    );
  }, [from, to, workspace, window.data?.totals.length, fleet.shell]);

  return (
    <>
      <ViewToolbar
        title="Metering"
        subtitle={
          workspace
            ? `Metered resource consumption for workspace ${workspace} (${from} to ${to})`
            : `Aggregated physical resource usage across workloads (${from} to ${to})`
        }
        fleet={fleet}
        controls={
          <>
            <input
              id="metering-from"
              aria-label="From date"
              type="date"
              value={from}
              style={{ height: 28, width: 136, fontSize: 12 }}
              onChange={(ev) => setFrom(ev.target.value)}
            />
            <span className="muted" style={{ fontSize: 11.5 }}>
              to
            </span>
            <input
              id="metering-to"
              aria-label="Through date"
              type="date"
              value={to}
              style={{ height: 28, width: 136, fontSize: 12 }}
              onChange={(ev) => setTo(ev.target.value)}
            />
            <button
              type="button"
              className="icon-btn"
              disabled={window.pending}
              onClick={window.reload}
              title="Refresh metering"
              aria-label="Refresh metering"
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
                Usage Records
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
                  title="No usage records in this window"
                  body="No metered workload consumption was recorded during this period."
                />
              ) : (
                <div className="grid clusters">
                  {window.data.totals.map((t) => (
                    <div key={t.metric} className="card">
                      <div className="card-head">
                        <span className="card-title mono">{t.metric}</span>
                        <Pill label={`${t.records} records`} />
                      </div>
                      <div className="metric-value mono" style={{ marginTop: 4 }}>
                        {t.quantity}
                      </div>
                    </div>
                  ))}
                </div>
              )}

              <div className="table-wrap">
                <table className="mac-table">
                  <thead>
                    <tr>
                      <th>Cluster</th>
                      <th>Records</th>
                      <th>Metered Usage</th>
                    </tr>
                  </thead>
                  <tbody>
                    {window.data.clusters.map((c) => (
                      <tr key={c.cluster}>
                        <td className="mono">{c.cluster}</td>
                        <td className={`mono ${c.recordCount === 0 ? "cell-zero" : ""}`.trim()}>
                          {c.recordCount}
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
                    ))}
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
