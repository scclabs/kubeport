/**
 * Shared view pieces: macOS unified toolbar, segmented controls, pill search,
 * status pills, notices and small formatting helpers.
 */

import type { ReactNode } from "react";
import type { Cluster } from "./api";
import type { Fleet } from "./viewprops";
import { EmptyDocIcon, PauseIcon, PlayIcon, SearchIcon, SidebarToggleIcon } from "./icons";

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
    case "active":
    case "healthy":
      return "ready";
    case "pending":
    case "queued":
    case "starting":
    case "suspended":
    case "building":
    case "provisioning":
      return "degraded";
    case "failed":
    case "error":
    case "unhealthy":
    case "terminated":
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
  kind?: "info" | "warning" | "error";
}) {
  return (
    <div className={`notice ${kind}`.trim()}>
      <div className="notice-row">
        <span className="notice-dot" aria-hidden="true">
          {kind === "info" ? "i" : "!"}
        </span>
        <div className="notice-content">
          <div className="notice-msg">{message}</div>
          {hint ? <div className="mono muted notice-hint">{hint}</div> : null}
        </div>
      </div>
    </div>
  );
}

export function Empty({
  title,
  body,
  action,
}: {
  title: string;
  body?: string;
  action?: ReactNode;
}) {
  return (
    <div className="empty">
      <div className="empty-icon">
        <EmptyDocIcon />
      </div>
      <div className="empty-title">{title}</div>
      {body ? <div className="empty-tip">{body}</div> : null}
      {action ? <div className="empty-action">{action}</div> : null}
    </div>
  );
}

export function Metric({
  label,
  value,
  foot,
  accent,
}: {
  label: string;
  value: string;
  foot?: string;
  accent?: "blue" | "indigo" | "green" | "teal";
}) {
  return (
    <div className={`card metric-card ${accent ? `accent-${accent}` : ""}`.trim()}>
      <div className="metric-label eyebrow">{label}</div>
      <div className="metric-value">{value}</div>
      {foot ? <div className="mono faint metric-foot">{foot}</div> : null}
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
    return `${seconds}s`;
  }
  if (seconds < 3600) {
    return `${Math.round(seconds / 60)}m`;
  }
  if (seconds < 86400) {
    return `${Math.round(seconds / 3600)}h`;
  }
  return `${Math.round(seconds / 86400)}d`;
}

/**
 * ViewToolbar is the unified macOS-style top chrome for every main view:
 * left shows compact bold title + live subtitle, right hosts search pill,
 * segmented filters, primary action, and the auto-refresh pause/resume button.
 */
import { useI18n } from "./i18n";

export function ViewToolbar({
  title,
  subtitle,
  fleet,
  controls,
}: {
  title: string;
  subtitle?: string;
  fleet?: Fleet;
  controls?: ReactNode;
}) {
  const { t } = useI18n();
  return (
    <header className="view-toolbar">
      <div className="toolbar-left">
        {fleet && !fleet.shell.sidebarOpen ? (
          <button
            type="button"
            className="icon-btn"
            onClick={fleet.shell.toggleSidebar}
            title={t("shell.showSidebar")}
            aria-label={t("shell.showSidebar")}
          >
            <SidebarToggleIcon />
          </button>
        ) : null}
        <div className="toolbar-title-group">
          <h1 className="toolbar-title">{title}</h1>
          {subtitle ? <div className="toolbar-sub">{subtitle}</div> : null}
        </div>
      </div>

      <div className="toolbar-right">
        {controls}
        {fleet ? (
          <button
            type="button"
            className={`icon-btn ${fleet.telemetry.paused ? "is-paused" : ""}`.trim()}
            onClick={fleet.telemetry.togglePause}
            title={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
            aria-label={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
          >
            {fleet.telemetry.paused ? <PlayIcon /> : <PauseIcon />}
          </button>
        ) : null}
      </div>
    </header>
  );
}

/** SearchPill is the rounded macOS toolbar search box (`🔍 Search…`). */
export function SearchPill({
  value,
  onChange,
  placeholder = "Search…",
  ariaLabel = "Search",
}: {
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  ariaLabel?: string;
}) {
  return (
    <div className="search-pill">
      <span className="search-pill-icon">
        <SearchIcon />
      </span>
      <input
        type="text"
        value={value}
        placeholder={placeholder}
        aria-label={ariaLabel}
        spellCheck={false}
        autoComplete="off"
        onChange={(ev) => onChange(ev.target.value)}
      />
      {value ? (
        <button
          type="button"
          className="search-pill-clear"
          onClick={() => onChange("")}
          aria-label="Clear search"
        >
          ×
        </button>
      ) : null}
    </div>
  );
}

/** SegmentedControl renders a macOS pill segmented filter group. */
export function SegmentedControl<T extends string>({
  value,
  options,
  onChange,
  ariaLabel = "Filter",
}: {
  value: T;
  options: Array<{ id: T; label: string; count?: number }>;
  onChange: (next: T) => void;
  ariaLabel?: string;
}) {
  return (
    <div className="segmented" role="tablist" aria-label={ariaLabel}>
      {options.map((opt) => {
        const active = opt.id === value;
        return (
          <button
            key={opt.id}
            type="button"
            role="tab"
            aria-selected={active}
            className={active ? "active" : undefined}
            onClick={() => onChange(opt.id)}
          >
            <span>{opt.label}</span>
            {opt.count !== undefined && opt.count > 0 ? <span className="seg-count">{opt.count}</span> : null}
          </button>
        );
      })}
    </div>
  );
}

/** PageHead remains exported for embedded / sign-in screens. */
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
