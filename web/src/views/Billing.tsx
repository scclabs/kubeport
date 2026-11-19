/**
 * Billing: what every cluster says this tenant consumed in a window.
 *
 * The hub fans out to each spoke's UsageRecord list and sums the decimal
 * quantities. The console adds no arithmetic of its own — a total the page
 * computed would disagree with the invoice the moment either changed.
 *
 * Two things are shown that a plain total hides, on purpose: the per-cluster
 * split (so a dispute can be traced to the cluster that produced a record) and
 * the clusters that could not be read. A total that quietly omitted an
 * unreachable cluster under-bills, and an operator would find out at
 * reconciliation.
 */

import { useState } from "react";
import { usageTotals } from "../api";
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

export function BillingView({ workspace }: ViewProps) {
  const [from, setFrom] = useState(startOfMonth);
  const [to, setTo] = useState(() => isoDate(new Date()));

  // Dates become the RFC3339 window the hub expects; the end is exclusive, so
  // "through today" means midnight tomorrow.
  const window = useAsync(() => usageTotals(workspace, `${from}T00:00:00Z`, endOfDay(to)), [workspace, from, to]);

  return (
    <main className="main">
      <PageHead
        title="Billing"
        lede={
          workspace
            ? `What ${workspace} consumed across every cluster the hub can reach.`
            : "Pick a workspace in the top bar: usage is billed per tenant, not per fleet."
        }
      />

      <div className="card" style={{ marginBottom: 16 }}>
        <div className="row" style={{ alignItems: "flex-end", flexWrap: "wrap" }}>
          <div className="field" style={{ margin: 0 }}>
            <label htmlFor="billing-from">From</label>
            <input
              id="billing-from"
              type="date"
              value={from}
              style={{ width: 160 }}
              onChange={(ev) => setFrom(ev.target.value)}
            />
          </div>
          <div className="field" style={{ margin: 0 }}>
            <label htmlFor="billing-to">Through</label>
            <input
              id="billing-to"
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
              body="Either nothing ran, or the metering module is not installed on these clusters."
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
                  {t.amount ? (
                    <div className="mono muted" style={{ marginTop: 4 }}>
                      {t.amount} {t.currency ?? ""}
                    </div>
                  ) : null}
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
                    <th>Metrics</th>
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
