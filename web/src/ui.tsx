/**
 * Shared view pieces: status pills, notices and small formatting helpers.
 *
 * They live here rather than inline so every page spells a phase the same way.
 * A cluster that says "Ready" on one page and "ready" on another is a bug an
 * operator notices before they notice anything else.
 */

import type { ReactNode } from "react";
import type { Cluster } from "./api";

export type Tone = "ready" | "degraded" | "failed" | "live" | "";

/** phaseTone maps a ManagedCluster phase onto a visual tone. */
export function phaseTone(phase: string): Tone {
  switch (phase) {
    case "Ready":
      return "ready";
    case "Degraded":
    case "Pending":
      return "degraded";
    case "Unhealthy":
    case "Failed":
      return "failed";
    default:
      return "";
  }
}

/** phaseToneForObject is the same ladder for a CRD's `status.phase`. */
export function phaseToneForObject(phase: string): Tone {
  switch (phase.toLowerCase()) {
    case "running":
    case "ready":
    case "succeeded":
    case "bound":
      return "ready";
    case "pending":
    case "queued":
    case "starting":
      return "degraded";
    case "failed":
    case "error":
      return "failed";
    default:
      return "";
  }
}

export function Pill({ label, tone = "" }: { label: string; tone?: Tone }) {
  return (
    <span className={`pill ${tone}`.trim()}>
      <span className="dot" />
      {label}
    </span>
  );
}

/** ClusterPill prefers live agent state over the last probed phase. */
export function ClusterPill({ cluster }: { cluster: Cluster }) {
  if (cluster.connectMode === "Tunnel" && !cluster.agentConnected) {
    return <Pill label="agent offline" tone="degraded" />;
  }
  if (cluster.connectMode === "Tunnel" && cluster.agentConnected) {
    return <Pill label="agent live" tone="live" />;
  }
  return <Pill label={cluster.phase || "Unknown"} tone={phaseTone(cluster.phase)} />;
}

export function Notice({
  message,
  hint,
  kind = "warning",
}: {
  message: string;
  hint?: string;
  kind?: "warning" | "error";
}) {
  return (
    <div className={`notice ${kind === "error" ? "error" : ""}`.trim()}>
      <div>{message}</div>
      {hint ? (
        <div className="mono muted" style={{ marginTop: 6 }}>
          {hint}
        </div>
      ) : null}
    </div>
  );
}

export function Empty({ title, body }: { title: string; body?: string }) {
  return (
    <div className="empty">
      <div style={{ fontWeight: 500, color: "var(--ink)" }}>{title}</div>
      {body ? <div style={{ marginTop: 6 }}>{body}</div> : null}
    </div>
  );
}

export function Metric({ label, value, foot }: { label: string; value: string; foot?: string }) {
  return (
    <div className="card">
      <div className="metric-value">{value}</div>
      <div className="metric-label eyebrow">{label}</div>
      {foot ? (
        <div className="mono faint" style={{ marginTop: 8 }}>
          {foot}
        </div>
      ) : null}
    </div>
  );
}

export function Meter({ label, used, total }: { label: string; used: number; total: number }) {
  const pct = total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0;
  return (
    <div>
      <div className="meter-row">
        <span className="label">{label}</span>
        <span className="value">
          {used}/{total}
        </span>
      </div>
      <div className="meter">
        <span style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}

export function timeAgo(iso?: string): string {
  if (!iso) {
    return "—";
  }
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) {
    return "—";
  }
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 60) {
    return `${seconds}s ago`;
  }
  if (seconds < 3600) {
    return `${Math.round(seconds / 60)}m ago`;
  }
  if (seconds < 86400) {
    return `${Math.round(seconds / 3600)}h ago`;
  }
  return `${Math.round(seconds / 86400)}d ago`;
}

/** PageHead is the standard title block so every page starts identically. */
export function PageHead({
  title,
  lede,
  actions,
}: {
  title: string;
  lede: string;
  actions?: ReactNode;
}) {
  return (
    <header className="page-head">
      <div>
        <h1>{title}</h1>
        <p className="lede">{lede}</p>
      </div>
      {actions ? <div className="row">{actions}</div> : null}
    </header>
  );
}
