/**
 * Metering: resource consumption totals metered across clusters in a time window.
 *
 * The gateway aggregates UsageRecord objects and sums decimal quantities by
 * metric. Only pure usage metering is shown (no pricing, currency, or invoicing).
 */

import { useState } from "react";
import { usageTotals } from "../api";
import { href } from "../router";
import { useAsync } from "../useAsync";
import type { ViewProps } from "../viewprops";
import { Empty, Notice, PageHead, Pill } from "../ui";

/** ISO date helpers: a window is a date, not a timestamp, to a human. */
function isoDate(d: Date): string {
  return d.toISOString().slice(0, 10);
}

function startOfMonth(): string {
  const d = new Date();
  return isoDate(new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1)));
}

/** endOfDay is the exclusive upper bound: midnight after the chosen day. */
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

  // Dates become the RFC3339 window the gateway expects; the end is exclusive,
  // so "through today" means midnight tomorrow.
  const window = useAsync(() => usageTotals(workspace, `${from}T00:00:00Z`, endOfDay(to)), [workspace, from, to]);

  return (
    <main className="main">
      <PageHead
        title="Metering"
        lede={
          workspace
            ? `Metered resource consumption for workspace ${workspace} in the selected window.`
            : "Aggregated resource usage metrics across workloads. Select a workspace in the top bar to filter by tenant."
        }
        actions={
          activeCluster ? (
            <a
              className="btn"
              href={href({
                view: "cluster",
                cluster: activeCluster,
                tab: "usagerecords",
                workspace: workspace || undefined,
              })}
            >
              View Usage Records
            </a>
          ) : undefined
        }
      />

      <div className="card" style={{ marginBottom: 16 }}>
        <div className="row" style={{ alignItems: "flex-end", flexWrap: "wrap" }}>
          <div className="field" style={{ margin: 0 }}>
            <label htmlFor="metering-from">From</label>
            <input
              id="metering-from"
              type="date"
              value={from}
              style={{ width: 160 }}
              onChange={(ev) => setFrom(ev.target.value)}
            />
          </div>
          <div className="field" style={{ margin: 0 }}>
            <label htmlFor="metering-to">Through</label>
            <input
              id="metering-to"
              type="date"
              value={to}
              style={{ width: 160 }}
              onChange={(ev) => setTo(ev.target.value)}
            />
          </div>
          <button className="btn" onClick={window.reload}>
            Refresh
          </button>
        </div>
      </div>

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
            <div className="grid clusters" style={{ marginBottom: 16 }}>
              {window.data.totals.map((t) => (
                <div key={t.metric} className="card">
                  <div className="card-head">
                    <span className="card-title mono">{t.metric}</span>
                    <Pill label={`${t.records} records`} />
                  </div>
                  <div className="mono" style={{ fontSize: 22, marginTop: 8 }}>
                    {t.quantity}
                  </div>
                </div>
              ))}
            </div>
          )}

          <div className="card">
            <div className="eyebrow" style={{ marginBottom: 10 }}>
              per cluster
            </div>
            <div className="table-wrap">
              <table>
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
                      <td className="mono">{c.recordCount}</td>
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
          </div>
        </>
      )}
    </main>
  );
}
